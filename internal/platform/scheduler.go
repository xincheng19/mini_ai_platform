package platform

import "time"

// schedule attempts queued tasks in submission order while the caller holds s.mu.
func (s *Service) schedule(now time.Time) {
	nodes := s.nodeUsage()
	for i := range s.tasks {
		task := &s.tasks[i]
		if task.Status != StatusQueued {
			continue
		}

		best := -1
		for j, node := range nodes {
			if node.FreeGPU < task.GPUCount {
				continue
			}
			// A tighter fit leaves fewer free GPUs after placement.
			if best == -1 || node.FreeGPU < nodes[best].FreeGPU {
				best = j
			}
		}
		if best == -1 {
			continue
		}

		task.Status = StatusRunning
		task.NodeID = nodes[best].ID
		task.StartedAt = now
		nodes[best].FreeGPU -= task.GPUCount
	}
}
