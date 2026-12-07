package httpapi

import (
	"time"

	"mini_ai_platform/internal/platform"
)

type submitRequest struct {
	Name     string `json:"name"`
	GPUCount int    `json:"gpuCount"`
}

type taskRequest struct {
	ID string `json:"id"`
}

type taskResponse struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	GPUCount   int             `json:"gpuCount"`
	Status     platform.Status `json:"status"`
	NodeID     *string         `json:"nodeId"`
	CreatedAt  time.Time       `json:"createdAt"`
	StartedAt  *time.Time      `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt"`
}

type nodeResponse struct {
	ID       string `json:"id"`
	TotalGPU int    `json:"totalGpu"`
	UsedGPU  int    `json:"usedGpu"`
	FreeGPU  int    `json:"freeGpu"`
}

type overviewResponse struct {
	Tasks []taskResponse `json:"tasks"`
	Nodes []nodeResponse `json:"nodes"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorResponse struct {
	Error errorDetail `json:"error"`
}

func toTaskResponse(task platform.Task) taskResponse {
	response := taskResponse{
		ID:        task.ID,
		Name:      task.Name,
		GPUCount:  task.GPUCount,
		Status:    task.Status,
		CreatedAt: task.CreatedAt,
	}
	if task.NodeID != "" {
		response.NodeID = &task.NodeID
	}
	if !task.StartedAt.IsZero() {
		response.StartedAt = &task.StartedAt
	}
	if !task.FinishedAt.IsZero() {
		response.FinishedAt = &task.FinishedAt
	}
	return response
}

func toOverviewResponse(snapshot platform.Snapshot) overviewResponse {
	tasks := make([]taskResponse, len(snapshot.Tasks))
	for i, task := range snapshot.Tasks {
		tasks[i] = toTaskResponse(task)
	}

	nodes := make([]nodeResponse, len(snapshot.Nodes))
	for i, node := range snapshot.Nodes {
		nodes[i] = nodeResponse{
			ID:       node.ID,
			TotalGPU: node.TotalGPU,
			UsedGPU:  node.UsedGPU,
			FreeGPU:  node.FreeGPU,
		}
	}
	return overviewResponse{Tasks: tasks, Nodes: nodes}
}
