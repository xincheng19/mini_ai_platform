package platform

import (
	"errors"
	"time"
)

type Status string

const (
	StatusQueued    Status = "QUEUED"
	StatusRunning   Status = "RUNNING"
	StatusCompleted Status = "COMPLETED"
	StatusCanceled  Status = "CANCELED"
)

var (
	ErrInvalidTaskName  = errors.New("task name must not be blank")
	ErrInvalidGPUCount  = errors.New("invalid GPU count")
	ErrInvalidTaskID    = errors.New("task ID must not be blank")
	ErrTaskNotFound     = errors.New("task not found")
	ErrInvalidTaskState = errors.New("invalid task state")
)

type Task struct {
	ID         string
	Name       string
	GPUCount   int
	Status     Status
	NodeID     string
	CreatedAt  time.Time
	StartedAt  time.Time
	FinishedAt time.Time
}

type Node struct {
	ID       string
	TotalGPU int
	UsedGPU  int
	FreeGPU  int
}

type Snapshot struct {
	Tasks []Task
	Nodes []Node
}

type nodeCapacity struct {
	id  string
	gpu int
}

// The order also breaks ties in node selection.
var clusterNodes = [...]nodeCapacity{
	{id: "node-a", gpu: 4},
	{id: "node-b", gpu: 2},
}
