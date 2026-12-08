package platform

import (
	"context"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"mini_ai_platform/internal/testdb"
)

func TestMySQLTransactionsAndRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg := testdb.NewSchema(t, ctx, "../../db/init.sql")
	db := testdb.Open(t, cfg)
	service := NewMySQLService(db)
	submit := func(name string, gpuCount int) Task {
		t.Helper()
		task, err := service.Submit(ctx, name, gpuCount)
		if err != nil {
			t.Fatalf("submit %q: %v", name, err)
		}
		return task
	}
	snapshot := func() Snapshot {
		t.Helper()
		snapshot, err := service.Snapshot(ctx)
		if err != nil {
			t.Fatalf("load MySQL snapshot: %v", err)
		}
		checkSnapshotUsage(t, snapshot)
		return snapshot
	}

	a := submit("first on node-a", 4)
	b := submit("first on node-b", 2)
	head := submit("waiting for one GPU", 1)
	tail := submit("waiting for four GPUs", 4)
	if a.Status != StatusRunning || a.NodeID != "node-a" ||
		b.Status != StatusRunning || b.NodeID != "node-b" ||
		head.Status != StatusQueued || tail.Status != StatusQueued {
		t.Fatalf("unexpected initial placement: %+v", snapshot())
	}
	before := snapshot()
	if !reflect.DeepEqual(before.Tasks, []Task{a, b, head, tail}) {
		t.Fatalf("database did not return tasks in submission order: %+v", before.Tasks)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("close MySQL before restart: %v", err)
	}
	db = testdb.Open(t, cfg)
	service = NewMySQLService(db)
	if after := snapshot(); !reflect.DeepEqual(after, before) {
		t.Fatalf("reopening changed MySQL snapshot: before=%+v, after=%+v", before, after)
	}
	logNodeUsage(t, "重新连接 MySQL 后，任务状态、队列顺序和占用均已恢复", before.Nodes)

	_, err := db.ExecContext(ctx, `CREATE TRIGGER reject_queued_start
		BEFORE UPDATE ON tasks FOR EACH ROW
		BEGIN
			IF OLD.status = 'QUEUED' AND NEW.status = 'RUNNING' THEN
				SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'test rejects queued start';
			END IF;
		END`)
	if err != nil {
		t.Fatalf("install MySQL failure trigger: %v", err)
	}
	var dbErr *mysql.MySQLError
	if _, err := service.Complete(ctx, a.ID); !errors.As(err, &dbErr) || dbErr.Number != 1644 || dbErr.Message != "test rejects queued start" {
		t.Fatalf("complete should surface the injected database error, got %v", err)
	}
	if after := snapshot(); !reflect.DeepEqual(after, before) {
		t.Fatalf("failed transaction changed task or GPU state: before=%+v, after=%+v", before, after)
	}
	t.Log("补位写入失败，原运行任务和队首状态一同回滚")
	if _, err := db.ExecContext(ctx, "DROP TRIGGER reject_queued_start"); err != nil {
		t.Fatalf("remove MySQL failure trigger: %v", err)
	}

	completed, err := service.Complete(ctx, a.ID)
	if err != nil || completed.Status != StatusCompleted || completed.FinishedAt.IsZero() {
		t.Fatalf("retry completion after rollback = %+v, %v", completed, err)
	}
	after := snapshot()
	started := after.Tasks[2]
	if started.ID != head.ID || started.Status != StatusRunning || started.NodeID != "node-a" ||
		after.Tasks[3].Status != StatusQueued {
		t.Fatalf("completion did not schedule the head of the persisted queue: %+v", after)
	}
	if replayed, err := service.Complete(ctx, a.ID); err != nil || replayed != completed {
		t.Fatalf("completion replay = %+v, %v, want %+v", replayed, err, completed)
	}

	if canceled, err := service.Cancel(ctx, head.ID); err != nil || canceled.Status != StatusCanceled {
		t.Fatalf("cancel running task = %+v, %v", canceled, err)
	}
	final := snapshot()
	if started := final.Tasks[3]; started.ID != tail.ID || started.Status != StatusRunning || started.NodeID != "node-a" {
		t.Fatalf("cancellation did not start the next task: %+v", final)
	}
	logNodeUsage(t, "完成和取消均在提交后为等待任务补位", final.Nodes)
}

func TestMySQLSchedulingReadsActiveTasks(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg := testdb.NewSchema(t, ctx, "../../db/init.sql")
	store := &mysqlTaskStore{db: testdb.Open(t, cfg)}
	service := newService(store)

	a := submitTask(t, service, "running on node-a", 4)
	finished := submitTask(t, service, "previously completed", 1)
	completed, err := service.Complete(ctx, finished.ID)
	if err != nil {
		t.Fatal(err)
	}
	head := submitTask(t, service, "waiting for four GPUs", 4)
	b := submitTask(t, service, "running on node-b", 2)
	abandoned := submitTask(t, service, "previously canceled", 2)
	canceled, err := service.Cancel(ctx, abandoned.ID)
	if err != nil {
		t.Fatal(err)
	}
	tail := submitTask(t, service, "waiting for one GPU", 1)

	active := []Task{a, head, b, tail}
	const missingID = "missing-task"
	for _, test := range []struct {
		name     string
		targetID string
		want     []Task
	}{
		{"submit", "", active},
		{"active target", head.ID, active},
		{"completed target", completed.ID, append(slices.Clone(active), completed)},
		{"canceled target", canceled.ID, append(slices.Clone(active), canceled)},
		{"missing target", missingID, active},
	} {
		_, err := store.mutate(ctx, test.targetID, func(tasks []Task) ([]Task, Task, error) {
			if !slices.Equal(tasks, test.want) {
				t.Fatalf("%s loaded %+v, want %+v", test.name, tasks, test.want)
			}
			return tasks, Task{}, nil
		})
		if err != nil {
			t.Fatalf("read mutation input for %s: %v", test.name, err)
		}
	}
	t.Log("调度读取按入队顺序排列的活跃任务，操作历史任务时仅补读目标记录")

	if replayed, err := service.Complete(ctx, completed.ID); err != nil || replayed != completed {
		t.Fatalf("completed task replay = %+v, %v, want %+v", replayed, err, completed)
	}
	if replayed, err := service.Cancel(ctx, canceled.ID); err != nil || replayed != canceled {
		t.Fatalf("canceled task replay = %+v, %v, want %+v", replayed, err, canceled)
	}
	if _, err := service.Cancel(ctx, completed.ID); !errors.Is(err, ErrInvalidTaskState) {
		t.Fatalf("canceling completed task = %v, want %v", err, ErrInvalidTaskState)
	}
	if _, err := service.Complete(ctx, canceled.ID); !errors.Is(err, ErrInvalidTaskState) {
		t.Fatalf("completing canceled task = %v, want %v", err, ErrInvalidTaskState)
	}
	if _, err := service.Cancel(ctx, missingID); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("canceling missing task = %v, want %v", err, ErrTaskNotFound)
	}
	snapshot := mustSnapshot(t, service)
	if !slices.Equal(snapshot.Tasks, []Task{a, completed, head, b, canceled, tail}) {
		t.Fatalf("overview did not retain all task records in submission order: %+v", snapshot.Tasks)
	}
	checkSnapshotUsage(t, snapshot)
}

func TestMySQLConcurrentSubmissions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg := testdb.NewSchema(t, ctx, "../../db/init.sql")
	store := &mysqlTaskStore{db: testdb.Open(t, cfg)}
	service := newService(store)

	const submitted = 50
	type submission struct {
		request    int
		task       Task
		err        error
		returnedAt time.Time
		elapsed    time.Duration
	}
	start := make(chan struct{})
	results := make(chan submission, submitted)
	var ready sync.WaitGroup
	ready.Add(submitted)
	for request := 1; request <= submitted; request++ {
		go func() {
			name := fmt.Sprintf("one GPU %02d", request)
			timedStore := &timedMySQLStore{mysqlTaskStore: store}
			submitter := newService(timedStore)
			ready.Done()
			<-start
			task, err := submitter.Submit(ctx, name, 1)
			results <- submission{
				request:    request,
				task:       task,
				err:        err,
				returnedAt: time.Now(),
				elapsed:    timedStore.elapsed,
			}
		}()
	}
	ready.Wait()
	releasedAt := time.Now()
	close(start)

	returned := make([]submission, 0, submitted)
	for range submitted {
		returned = append(returned, <-results)
	}
	slices.SortStableFunc(returned, func(a, b submission) int { return a.returnedAt.Compare(b.returnedAt) })

	snapshot, err := service.Snapshot(ctx)
	if err != nil {
		t.Fatalf("load snapshot after concurrent submissions: %v", err)
	}
	queuePositions := make(map[string]int, len(snapshot.Tasks))
	for i, task := range snapshot.Tasks {
		queuePositions[task.ID] = i + 1
	}
	t.Log("返回位次按调用方观测时间排序，入队位次按 MySQL queue_seq 排序。事务耗时包含获取连接、等待行锁和提交。")
	durations := make([]time.Duration, 0, submitted)
	for i, result := range returned {
		durations = append(durations, result.elapsed)
		if result.err != nil {
			t.Errorf("请求 %02d 在返回位次 %02d 失败，耗时 %s，错误 %v", result.request, i+1, result.elapsed, result.err)
			continue
		}
		position, found := queuePositions[result.task.ID]
		if !found {
			t.Errorf("请求 %02d 返回的任务未出现在队列或重复返回 ID %q", result.request, result.task.ID)
			continue
		}
		delete(queuePositions, result.task.ID)
		persisted := snapshot.Tasks[position-1]
		if result.task != persisted {
			t.Errorf("请求 %02d 的返回任务与 MySQL 记录不一致，返回 %+v，持久化 %+v", result.request, result.task, persisted)
		}
		t.Logf("返回 %02d · 入队 %02d · 请求 %02d · %-7s · 节点 %-6s · 事务 %s",
			i+1, position, result.request, result.task.Status, result.task.NodeID, result.elapsed.Round(time.Microsecond))
	}
	slices.Sort(durations)
	median := (durations[submitted/2-1] + durations[submitted/2]) / 2
	p95 := durations[(95*submitted-1)/100]
	t.Logf("%d 次请求批次耗时 %s，事务最短 %s、中位 %s、P95 %s、最长 %s",
		submitted, returned[submitted-1].returnedAt.Sub(releasedAt).Round(time.Microsecond),
		durations[0].Round(time.Microsecond), median.Round(time.Microsecond), p95.Round(time.Microsecond),
		durations[submitted-1].Round(time.Microsecond))

	checkSnapshotUsage(t, snapshot)
	if len(snapshot.Tasks) != submitted || len(queuePositions) != 0 ||
		snapshot.Nodes[0].UsedGPU != 4 || snapshot.Nodes[1].UsedGPU != 2 {
		t.Fatalf("concurrent submissions did not persist and use the cluster as expected: %d tasks, %d unmatched tasks, nodes %+v",
			len(snapshot.Tasks), len(queuePositions), snapshot.Nodes)
	}
	for i, task := range snapshot.Tasks {
		expected := StatusQueued
		if i < 6 {
			expected = StatusRunning
		}
		if task.Status != expected {
			t.Fatalf("入队位次 %d 的任务状态为 %s，期望 %s", i+1, task.Status, expected)
		}
	}
	logNodeUsage(t, "50 个任务写入 MySQL，前 6 个任务运行，后 44 个任务排队", snapshot.Nodes)

	t.Run("manual_completion", func(t *testing.T) {
		timedStore := &timedMySQLStore{mysqlTaskStore: store}
		operator := newService(timedStore)
		for step := 1; step <= submitted; step++ {
			var running []int
			for i, task := range snapshot.Tasks {
				if task.Status == StatusRunning {
					running = append(running, i)
				}
			}
			if len(running) == 0 {
				t.Fatalf("第 %d 次手动完成前还有 %d 个任务未完成，但没有运行中的任务", step, submitted-step+1)
			}

			picked := running[mathrand.IntN(len(running))]
			completed, err := operator.Complete(ctx, snapshot.Tasks[picked].ID)
			if err != nil {
				t.Fatalf("第 %d 次手动完成失败，入队位次 %d，错误 %v", step, picked+1, err)
			}
			snapshot, err = service.Snapshot(ctx)
			if err != nil {
				t.Fatalf("读取第 %d 次完成后的任务状态失败，错误 %v", step, err)
			}
			if completed.Status != StatusCompleted || completed.FinishedAt.IsZero() || snapshot.Tasks[picked] != completed {
				t.Fatalf("第 %d 次手动完成未正确保存终态，任务 %+v", step, completed)
			}
			checkSnapshotUsage(t, snapshot)

			runningCount := snapshot.Nodes[0].UsedGPU + snapshot.Nodes[1].UsedGPU
			remaining := submitted - step
			if want := min(6, remaining); runningCount != want {
				t.Fatalf("第 %d 次手动完成后有 %d 个运行任务，期望 %d", step, runningCount, want)
			}
			t.Logf("完成 %02d/%02d · 入队 %02d · %s · 节点 %s · 事务 %s · 运行 %02d · 排队 %02d",
				step, submitted, picked+1, completed.Name, completed.NodeID,
				timedStore.elapsed.Round(time.Microsecond), runningCount, remaining-runningCount)
		}

		if len(snapshot.Tasks) != submitted {
			t.Fatalf("最终保留 %d 个任务，期望 %d", len(snapshot.Tasks), submitted)
		}
		for _, task := range snapshot.Tasks {
			if task.Status != StatusCompleted {
				t.Fatalf("所有任务应已完成，任务 %+v", task)
			}
		}
		logNodeUsage(t, "50 个任务全部 COMPLETED，节点 GPU 已全部释放", snapshot.Nodes)
	})
}

// Each caller has its own timer and shares the same MySQL connection pool.
type timedMySQLStore struct {
	*mysqlTaskStore
	elapsed time.Duration
}

func (s *timedMySQLStore) mutate(ctx context.Context, targetID string, change taskChange) (Task, error) {
	start := time.Now()
	task, err := s.mysqlTaskStore.mutate(ctx, targetID, change)
	s.elapsed = time.Since(start)
	return task, err
}
