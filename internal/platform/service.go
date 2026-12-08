package platform

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"
)

type Service struct {
	store  taskStore
	maxGPU int
}

func NewService() *Service {
	return newService(&memoryTaskStore{})
}

func newService(store taskStore) *Service {
	maxGPU := 0
	for _, node := range clusterNodes {
		maxGPU = max(maxGPU, node.gpu)
	}
	return &Service{store: store, maxGPU: maxGPU}
}

func (s *Service) Submit(ctx context.Context, name string, gpuCount int) (Task, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Task{}, ErrInvalidTaskName
	}
	if gpuCount < 1 || gpuCount > s.maxGPU {
		return Task{}, fmt.Errorf("%w: gpuCount must be between 1 and %d", ErrInvalidGPUCount, s.maxGPU)
	}

	return s.store.mutate(ctx, "", func(tasks []Task) ([]Task, Task, error) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		tasks = append(tasks, Task{
			ID:        rand.Text(),
			Name:      name,
			GPUCount:  gpuCount,
			Status:    StatusQueued,
			CreatedAt: now,
		})
		schedule(tasks, now)
		return tasks, tasks[len(tasks)-1], nil
	})
}

func (s *Service) Complete(ctx context.Context, id string) (Task, error) {
	return s.finish(ctx, id, StatusCompleted)
}

func (s *Service) Cancel(ctx context.Context, id string) (Task, error) {
	return s.finish(ctx, id, StatusCanceled)
}

func (s *Service) finish(ctx context.Context, id string, target Status) (Task, error) {
	if strings.TrimSpace(id) == "" {
		return Task{}, ErrInvalidTaskID
	}

	return s.store.mutate(ctx, id, func(tasks []Task) ([]Task, Task, error) {
		index := slices.IndexFunc(tasks, func(task Task) bool { return task.ID == id })
		if index == -1 {
			return nil, Task{}, fmt.Errorf("%w: %s", ErrTaskNotFound, id)
		}
		task := &tasks[index]
		if task.Status == target {
			return tasks, *task, nil
		}
		canFinish := task.Status == StatusRunning || (task.Status == StatusQueued && target == StatusCanceled)
		if !canFinish {
			return nil, Task{}, fmt.Errorf("%w: cannot change task %s from %s to %s", ErrInvalidTaskState, id, task.Status, target)
		}

		now := time.Now().UTC().Truncate(time.Microsecond)
		task.Status = target
		task.FinishedAt = now
		schedule(tasks, now)
		return tasks, *task, nil
	})
}

func (s *Service) Snapshot(ctx context.Context) (Snapshot, error) {
	tasks, err := s.store.read(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Tasks: tasks, Nodes: nodeUsage(tasks)}, nil
}
