package platform

import "time"

// schedule attempts queued tasks in submission order while the caller holds s.mu.
func (s *Service) schedule(now time.Time) {
	nodes := s.nodeUsage()
	reserved := -1
	for i := range s.tasks {
		task := &s.tasks[i]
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
