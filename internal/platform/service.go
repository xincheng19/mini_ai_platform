package platform

import (
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"time"
)

type Service struct {
	mu        sync.Mutex
	tasks     []Task // Append order is the submission order.
	taskIndex map[string]int
	maxGPU    int
}

func NewService() *Service {
	maxGPU := 0
	for _, node := range clusterNodes {
		maxGPU = max(maxGPU, node.gpu)
	}
	return &Service{
		taskIndex: make(map[string]int),
		maxGPU:    maxGPU,
	}
}

func (s *Service) Submit(name string, gpuCount int) (Task, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Task{}, ErrInvalidTaskName
	}
	if gpuCount < 1 || gpuCount > s.maxGPU {
		return Task{}, fmt.Errorf("%w: gpuCount must be between 1 and %d", ErrInvalidGPUCount, s.maxGPU)
	}

	id := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	index := len(s.tasks)
	s.taskIndex[id] = index
	s.tasks = append(s.tasks, Task{
		ID:        id,
		Name:      name,
		GPUCount:  gpuCount,
		Status:    StatusQueued,
		CreatedAt: now,
	})
	s.schedule(now)
	return s.tasks[index], nil
}

func (s *Service) Complete(id string) (Task, error) {
	return s.finish(id, StatusCompleted)
}

func (s *Service) Cancel(id string) (Task, error) {
	return s.finish(id, StatusCanceled)
}

func (s *Service) finish(id string, target Status) (Task, error) {
	if strings.TrimSpace(id) == "" {
		return Task{}, ErrInvalidTaskID
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	index, found := s.taskIndex[id]
	if !found {
		return Task{}, fmt.Errorf("%w: %s", ErrTaskNotFound, id)
	}
	task := &s.tasks[index]
	if task.Status == target {
		return *task, nil
	}
	canFinish := task.Status == StatusRunning || (task.Status == StatusQueued && target == StatusCanceled)
	if !canFinish {
		return Task{}, fmt.Errorf("%w: cannot change task %s from %s to %s", ErrInvalidTaskState, id, task.Status, target)
	}

	now := time.Now()
	task.Status = target
	task.FinishedAt = now
	s.schedule(now)
	return *task, nil
}

func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks := make([]Task, len(s.tasks))
	copy(tasks, s.tasks)
	return Snapshot{Tasks: tasks, Nodes: s.nodeUsage()}
}

// nodeUsage derives occupancy from task state. The caller holds s.mu.
func (s *Service) nodeUsage() []Node {
	used := make(map[string]int, len(clusterNodes))
	for _, task := range s.tasks {
		if task.Status == StatusRunning {
			used[task.NodeID] += task.GPUCount
		}
	}

	nodes := make([]Node, 0, len(clusterNodes))
	for _, node := range clusterNodes {
		usedGPU := used[node.id]
		nodes = append(nodes, Node{
			ID:       node.id,
			TotalGPU: node.gpu,
			UsedGPU:  usedGPU,
			FreeGPU:  node.gpu - usedGPU,
		})
	}
	return nodes
}
