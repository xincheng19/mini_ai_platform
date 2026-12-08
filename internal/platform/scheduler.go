package platform

import "time"

// schedule attempts queued tasks in submission order within a store mutation.
func schedule(tasks []Task, now time.Time) {
	nodes := nodeUsage(tasks)
	reserved := -1
	for i := range tasks {
		task := &tasks[i]
		if task.Status != StatusQueued {
			continue
		}

		best := -1
		for j, node := range nodes {
			if j == reserved || node.FreeGPU < task.GPUCount {
				continue
			}
			// A tighter fit leaves fewer free GPUs after placement.
			if best == -1 || node.FreeGPU < nodes[best].FreeGPU {
				best = j
			}
		}
		if best == -1 {
			if reserved == -1 {
				// The first blocked task reserves the smallest node that can run it.
				for j, node := range nodes {
					if node.TotalGPU >= task.GPUCount && (reserved == -1 || node.TotalGPU < nodes[reserved].TotalGPU) {
						reserved = j
					}
				}
			}
			continue
		}

		task.Status = StatusRunning
		task.NodeID = nodes[best].ID
		task.StartedAt = now
		nodes[best].FreeGPU -= task.GPUCount
	}
}

func nodeUsage(tasks []Task) []Node {
	used := make(map[string]int, len(clusterNodes))
	for _, task := range tasks {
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
