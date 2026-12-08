package platform

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

const selectTasks = `
	SELECT id, name, gpu_count, status, node_id, created_at, started_at, finished_at
	FROM tasks`

type mysqlTaskStore struct {
	db *sql.DB
}

func NewMySQLService(db *sql.DB) *Service {
	return newService(&mysqlTaskStore{db: db})
}

func (s *mysqlTaskStore) read(ctx context.Context) ([]Task, error) {
	return readTasks(ctx, s.db.QueryContext, selectTasks+" ORDER BY queue_seq")
}

func (s *mysqlTaskStore) mutate(ctx context.Context, targetID string, change taskChange) (Task, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Task{}, fmt.Errorf("begin scheduling transaction: %w", err)
	}
	defer tx.Rollback()

	// Every replica takes the same lock before reading the state it schedules.
	var lockID int
	if err := tx.QueryRowContext(ctx, "SELECT id FROM scheduler_lock WHERE id = 1 FOR UPDATE").Scan(&lockID); err != nil {
		return Task{}, fmt.Errorf("lock scheduler: %w", err)
	}

	before, err := readTasks(ctx, tx.QueryContext, selectTasks+" WHERE status IN ('QUEUED', 'RUNNING') ORDER BY queue_seq")
	if err != nil {
		return Task{}, err
	}
	if targetID != "" && !slices.ContainsFunc(before, func(task Task) bool { return task.ID == targetID }) {
		target, err := readTasks(ctx, tx.QueryContext, selectTasks+" WHERE id = ?", targetID)
		if err != nil {
			return Task{}, err
		}
		// Include a terminal target in the original slice so replay can return it unchanged.
		before = append(before, target...)
	}
	after, result, err := change(slices.Clone(before))
	if err != nil {
		return Task{}, err
	}

	for i, task := range after {
		insert := i >= len(before)
		if !insert && task == before[i] {
			continue
		}
		nodeID := sql.NullString{String: task.NodeID, Valid: task.NodeID != ""}
		startedAt := sql.NullTime{Time: task.StartedAt, Valid: !task.StartedAt.IsZero()}
		finishedAt := sql.NullTime{Time: task.FinishedAt, Valid: !task.FinishedAt.IsZero()}

		if insert {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO tasks (id, name, gpu_count, status, node_id, created_at, started_at, finished_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				task.ID, task.Name, task.GPUCount, task.Status, nodeID, task.CreatedAt, startedAt, finishedAt)
		} else {
			_, err = tx.ExecContext(ctx, `
				UPDATE tasks
				SET status = ?, node_id = ?, started_at = ?, finished_at = ?
				WHERE id = ?`,
				task.Status, nodeID, startedAt, finishedAt, task.ID)
		}
		if err != nil {
			return Task{}, fmt.Errorf("save task %s: %w", task.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return Task{}, fmt.Errorf("commit scheduling changes: %w", err)
	}
	return result, nil
}

func readTasks(ctx context.Context, query func(context.Context, string, ...any) (*sql.Rows, error), statement string, args ...any) ([]Task, error) {
	rows, err := query(ctx, statement, args...)
	if err != nil {
		return nil, fmt.Errorf("query tasks: %w", err)
	}
	defer rows.Close()

	var tasks []Task
	for rows.Next() {
		var task Task
		var nodeID sql.NullString
		var startedAt, finishedAt sql.NullTime
		if err := rows.Scan(&task.ID, &task.Name, &task.GPUCount, &task.Status, &nodeID, &task.CreatedAt, &startedAt, &finishedAt); err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		task.NodeID = nodeID.String
		task.StartedAt = startedAt.Time
		task.FinishedAt = finishedAt.Time
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read tasks: %w", err)
	}
	return tasks, nil
}
