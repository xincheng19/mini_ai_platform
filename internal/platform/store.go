package platform

import (
	"context"
	"slices"
	"sync"
)

// A mutation works on tasks in submission order and may append a new task.
type taskChange func([]Task) ([]Task, Task, error)

type taskStore interface {
	read(context.Context) ([]Task, error)
	mutate(context.Context, taskChange) (Task, error)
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

func (s *memoryTaskStore) mutate(_ context.Context, change taskChange) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks, result, err := change(slices.Clone(s.tasks))
	if err != nil {
		return Task{}, err
	}
	s.tasks = tasks
	return result, nil
}
