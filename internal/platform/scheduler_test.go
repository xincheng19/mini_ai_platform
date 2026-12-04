package platform

import "testing"

func TestBestFitKeepsFourGPUNodeAvailable(t *testing.T) {
	service := NewService()
	small := submitTask(t, service, "two GPUs", 2)
	large := submitTask(t, service, "four GPUs", 4)

	if small.Status != StatusRunning || small.NodeID != "node-b" {
		t.Fatalf("two-GPU task = %s on %q, want RUNNING on node-b", small.Status, small.NodeID)
	}
	if large.Status != StatusRunning || large.NodeID != "node-a" {
		t.Fatalf("four-GPU task = %s on %q, want RUNNING on node-a", large.Status, large.NodeID)
	}
}

func TestSchedulingRequiresOneNodeAndBreaksTiesByID(t *testing.T) {
	service := NewService()
	nodeBTask := submitTask(t, service, "fill node-b", 2)
	submitTask(t, service, "partially fill node-a", 2)
	if _, err := service.Complete(nodeBTask.ID); err != nil {
		t.Fatal(err)
	}

	large := submitTask(t, service, "three GPUs", 3)
	if large.Status != StatusQueued || large.NodeID != "" {
		t.Fatalf("three-GPU task = %s on %q, want QUEUED without a node", large.Status, large.NodeID)
	}
	small := submitTask(t, service, "one GPU", 1)
	if small.Status != StatusRunning || small.NodeID != "node-a" {
		t.Fatalf("one-GPU task = %s on %q, want RUNNING on node-a", small.Status, small.NodeID)
	}
}

func TestSchedulingSkipsBlockedTaskAndFillsNodeInOrder(t *testing.T) {
	service := NewService()
	submitTask(t, service, "fill node-a", 4)
	nodeBTask := submitTask(t, service, "fill node-b", 2)
	submitTask(t, service, "three GPUs", 3)
	submitTask(t, service, "first one-GPU task", 1)
	submitTask(t, service, "second one-GPU task", 1)
	submitTask(t, service, "third one-GPU task", 1)

	if _, err := service.Complete(nodeBTask.ID); err != nil {
		t.Fatal(err)
	}
	snapshot := service.Snapshot()
	for i, want := range []Status{StatusQueued, StatusRunning, StatusRunning, StatusQueued} {
		task := snapshot.Tasks[i+2]
		if task.Status != want {
			t.Errorf("task %q = %s, want %s", task.Name, task.Status, want)
		}
		if want == StatusRunning && task.NodeID != "node-b" {
			t.Errorf("task %q placed on %q, want node-b", task.Name, task.NodeID)
		}
	}
}
