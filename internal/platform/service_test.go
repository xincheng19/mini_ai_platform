package platform

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func TestCompleteReleasesGPUAndSchedulesWaitingTask(t *testing.T) {
	s := NewService()
	a := submitTask(t, s, "four GPUs", 4)
	b := submitTask(t, s, "two GPUs", 2)
	c := submitTask(t, s, "one GPU", 1)
	if a.Status != StatusRunning || a.NodeID != "node-a" || b.Status != StatusRunning || b.NodeID != "node-b" {
		t.Fatalf("initial placement: a = %+v, b = %+v", a, b)
	}
	if c.Status != StatusQueued || c.NodeID != "" || !c.StartedAt.IsZero() {
		t.Fatalf("task should wait without a node or start time: %+v", c)
	}

	completed, err := s.Complete(a.ID)
	if err != nil || completed.Status != StatusCompleted || completed.NodeID != a.NodeID || completed.FinishedAt.IsZero() {
		t.Fatalf("complete = %+v, %v", completed, err)
	}
	snapshot := s.Snapshot()
	started := snapshot.Tasks[2]
	if started.ID != c.ID || started.Status != StatusRunning || started.NodeID != a.NodeID || started.StartedAt.IsZero() {
		t.Fatalf("waiting task did not take released capacity: %+v", started)
	}
	if snapshot.Nodes[0].UsedGPU != 1 || snapshot.Nodes[1].UsedGPU != 2 {
		t.Fatalf("unexpected usage after completion: %+v", snapshot.Nodes)
	}

	replayed, err := s.Complete(a.ID)
	if err != nil || replayed != completed {
		t.Fatalf("completion replay = %+v, %v, want %+v", replayed, err, completed)
	}
	if _, err := s.Cancel(a.ID); !errors.Is(err, ErrInvalidTaskState) {
		t.Fatalf("cancel completed task = %v, want ErrInvalidTaskState", err)
	}
	if after := s.Snapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Fatalf("replay or conflict changed the snapshot: %+v", after)
	}

	snapshot.Tasks[2].Status = StatusCanceled
	snapshot.Nodes[0].UsedGPU = 0
	if after := s.Snapshot(); after.Tasks[2] != started || after.Nodes[0].UsedGPU != 1 {
		t.Fatalf("mutating returned snapshot changed service state: %+v", after)
	}
}

func TestCancelQueuedAndRunningTasks(t *testing.T) {
	s := NewService()
	running := submitTask(t, s, "running", 4)
	submitTask(t, s, "other running", 2)
	queued := submitTask(t, s, "queued", 1)
	replacement := submitTask(t, s, "replacement", 1)

	if _, err := s.Complete(queued.ID); !errors.Is(err, ErrInvalidTaskState) {
		t.Fatalf("complete queued task = %v, want ErrInvalidTaskState", err)
	}
	canceledQueued, err := s.Cancel(queued.ID)
	if err != nil || canceledQueued.Status != StatusCanceled || canceledQueued.NodeID != "" || !canceledQueued.StartedAt.IsZero() || canceledQueued.FinishedAt.IsZero() {
		t.Fatalf("cancel queued task = %+v, %v", canceledQueued, err)
	}
	if current := s.Snapshot(); current.Nodes[0].UsedGPU != 4 || current.Nodes[1].UsedGPU != 2 || current.Tasks[3].Status != StatusQueued {
		t.Fatalf("canceling a waiting task changed GPU usage or started another task: %+v", current)
	}
	canceledRunning, err := s.Cancel(running.ID)
	if err != nil || canceledRunning.Status != StatusCanceled || canceledRunning.NodeID != running.NodeID || canceledRunning.FinishedAt.IsZero() {
		t.Fatalf("cancel running task = %+v, %v", canceledRunning, err)
	}
	before := s.Snapshot()
	if started := before.Tasks[3]; started.ID != replacement.ID || started.Status != StatusRunning || started.NodeID != running.NodeID || before.Nodes[0].UsedGPU != 1 {
		t.Fatalf("running cancellation did not schedule the remaining task: %+v", before)
	}
	for _, canceled := range []Task{canceledQueued, canceledRunning} {
		replayed, err := s.Cancel(canceled.ID)
		if err != nil || replayed != canceled {
			t.Fatalf("cancel replay = %+v, %v, want %+v", replayed, err, canceled)
		}
		if _, err := s.Complete(canceled.ID); !errors.Is(err, ErrInvalidTaskState) {
			t.Fatalf("complete canceled task = %v, want ErrInvalidTaskState", err)
		}
	}
	if after := s.Snapshot(); !reflect.DeepEqual(after, before) {
		t.Fatalf("replay or conflict changed the snapshot: %+v", after)
	}
}

func TestRejectsInvalidSubmissionsAndUnknownTasks(t *testing.T) {
	s := NewService()
	before := s.Snapshot()
	for _, test := range []struct {
		name string
		gpus int
		want error
	}{
		{" \t", 1, ErrInvalidTaskName},
		{"zero GPUs", 0, ErrInvalidGPUCount},
		{"negative GPU count", -1, ErrInvalidGPUCount},
		{"larger than any node", 5, ErrInvalidGPUCount},
	} {
		if _, err := s.Submit(test.name, test.gpus); !errors.Is(err, test.want) {
			t.Errorf("Submit(%q, %d) = %v, want %v", test.name, test.gpus, err, test.want)
		}
	}
	for _, action := range []struct {
		name string
		run  func(string) (Task, error)
	}{{"complete", s.Complete}, {"cancel", s.Cancel}} {
		if _, err := action.run(" \t"); !errors.Is(err, ErrInvalidTaskID) {
			t.Errorf("%s blank ID = %v, want ErrInvalidTaskID", action.name, err)
		}
		if _, err := action.run("missing-task"); !errors.Is(err, ErrTaskNotFound) {
			t.Errorf("%s unknown task = %v, want ErrTaskNotFound", action.name, err)
		}
	}
	if after := s.Snapshot(); !reflect.DeepEqual(after, before) {
		t.Fatalf("rejected requests changed the snapshot: %+v", after)
	}
	if task := submitTask(t, s, "  valid name  ", 1); task.Name != "valid name" {
		t.Fatalf("stored task name = %q, want %q", task.Name, "valid name")
	}
}

func TestConcurrentSubmissionsAndTerminalOperations(t *testing.T) {
	s := NewService()
	const requested = 12
	start := make(chan struct{})
	var submissions sync.WaitGroup
	for range requested {
		submissions.Go(func() {
			<-start
			if _, err := s.Submit("one GPU", 1); err != nil {
				t.Errorf("concurrent submission failed: %v", err)
			}
		})
	}
	close(start)
	for range requested {
		checkSnapshotUsage(t, s.Snapshot())
	}
	submissions.Wait()
	before := s.Snapshot()
	checkSnapshotUsage(t, before)
	if len(before.Tasks) != requested || before.Nodes[0].UsedGPU != 4 || before.Nodes[1].UsedGPU != 2 {
		t.Fatalf("concurrent submissions did not fill exactly six GPUs: %+v", before)
	}
	for _, task := range before.Tasks[6:] {
		if task.Status != StatusQueued {
			t.Fatalf("task submitted after capacity was exhausted should wait: %+v", task)
		}
	}

	id := before.Tasks[0].ID
	finish := make(chan struct{})
	results := make(chan error, 2)
	for _, action := range []func(string) (Task, error){s.Complete, s.Cancel} {
		go func() {
			<-finish
			_, err := action(id)
			results <- err
		}()
	}
	close(finish)
	checkSnapshotUsage(t, s.Snapshot())
	first, second := <-results, <-results
	if !(first == nil && errors.Is(second, ErrInvalidTaskState) || second == nil && errors.Is(first, ErrInvalidTaskState)) {
		t.Fatalf("terminal operation results = %v, %v, want one success and one conflict", first, second)
	}
	final := s.Snapshot()
	checkSnapshotUsage(t, final)
	if final.Tasks[6].Status != StatusRunning || final.Tasks[6].NodeID != before.Tasks[0].NodeID || final.Tasks[7].Status != StatusQueued {
		t.Fatalf("exactly the oldest waiting task should take the single released GPU: %+v", final)
	}
}

func submitTask(t *testing.T, service *Service, name string, gpuCount int) Task {
	t.Helper()
	task, err := service.Submit(name, gpuCount)
	if err != nil {
		t.Fatalf("Submit(%q, %d) failed: %v", name, gpuCount, err)
	}
	return task
}

func checkSnapshotUsage(t *testing.T, snapshot Snapshot) {
	t.Helper()
	usedByNode := make(map[string]int)
	for _, task := range snapshot.Tasks {
		if task.Status == StatusRunning {
			usedByNode[task.NodeID] += task.GPUCount
		}
	}
	for _, node := range snapshot.Nodes {
		if node.UsedGPU != usedByNode[node.ID] || node.UsedGPU > node.TotalGPU || node.FreeGPU != node.TotalGPU-node.UsedGPU {
			t.Fatalf("node does not match running task allocations: %+v, tasks use %d", node, usedByNode[node.ID])
		}
		delete(usedByNode, node.ID)
	}
	if len(usedByNode) > 0 {
		t.Fatalf("running tasks refer to unknown nodes: %+v", usedByNode)
	}
}
