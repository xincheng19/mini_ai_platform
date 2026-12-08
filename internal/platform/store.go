package platform

import (
	"context"
	"slices"
	"sync"
)

// A mutation receives active tasks in submission order and its target, including a terminal target.
// It may append a new task.
type taskChange func([]Task) ([]Task, Task, error)

type taskStore interface {
	read(context.Context) ([]Task, error)
	mutate(context.Context, string, taskChange) (Task, error)
}

type memoryTaskStore struct {
	mu    sync.Mutex
	tasks []Task
}

func (s *memoryTaskStore) read(context.Context) ([]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tasks), nil
}

func (s *memoryTaskStore) mutate(_ context.Context, _ string, change taskChange) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks, result, err := change(slices.Clone(s.tasks))
	if err != nil {
		return Task{}, err
	}
	s.tasks = tasks
	return result, nil
}
