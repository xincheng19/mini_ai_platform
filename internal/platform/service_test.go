package platform

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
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
	t.Logf("提交 %d 卡 → %s（%s），%d 卡 → %s（%s），%d 卡 → %s",
		a.GPUCount, a.NodeID, a.Status, b.GPUCount, b.NodeID, b.Status, c.GPUCount, c.Status)
	logNodeUsage(t, "三次提交后的节点用量", s.Snapshot().Nodes)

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
	t.Logf("原 %d 卡任务 → %s，等待中的 %d 卡任务 %s → %s（%s）",
		completed.GPUCount, completed.Status, started.GPUCount, c.Status, started.Status, started.NodeID)
	logNodeUsage(t, "释放资源并补位后", snapshot.Nodes)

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
	t.Logf("重复完成 → %s，尝试取消已完成任务 → 状态冲突，节点用量不变", replayed.Status)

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
	current := s.Snapshot()
	if current.Nodes[0].UsedGPU != 4 || current.Nodes[1].UsedGPU != 2 || current.Tasks[3].Status != StatusQueued {
		t.Fatalf("canceling a waiting task changed GPU usage or started another task: %+v", current)
	}
	t.Logf("排队任务 %s → %s，其余等待任务仍为 %s", queued.Status, canceledQueued.Status, current.Tasks[3].Status)
	logNodeUsage(t, "取消排队任务后", current.Nodes)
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
	t.Logf("运行任务 %s → %s，剩余等待任务 → %s（%s），重复取消后快照一致",
		running.Status, canceledRunning.Status, before.Tasks[3].Status, before.Tasks[3].NodeID)
	logNodeUsage(t, "取消运行任务并补位后", before.Nodes)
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
		_, err := s.Submit(test.name, test.gpus)
		if !errors.Is(err, test.want) {
			t.Errorf("Submit(%q, %d) = %v, want %v", test.name, test.gpus, err, test.want)
		}
		t.Logf("提交名称 %q、GPU %d → %v", test.name, test.gpus, err)
	}
	for _, action := range []struct {
		name string
		run  func(string) (Task, error)
	}{{"complete", s.Complete}, {"cancel", s.Cancel}} {
		_, err := action.run(" \t")
		if !errors.Is(err, ErrInvalidTaskID) {
			t.Errorf("%s blank ID = %v, want ErrInvalidTaskID", action.name, err)
		}
		t.Logf("%s 空 ID → %v", action.name, err)
		_, err = action.run("missing-task")
		if !errors.Is(err, ErrTaskNotFound) {
			t.Errorf("%s unknown task = %v, want ErrTaskNotFound", action.name, err)
		}
		t.Logf("%s 未知任务 → %v", action.name, err)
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
	t.Logf("并发提交 %d 个单卡任务，%d 个运行，%d 个排队",
		len(before.Tasks), before.Nodes[0].UsedGPU+before.Nodes[1].UsedGPU, len(before.Tasks[6:]))
	logNodeUsage(t, "并发提交后的节点用量", before.Nodes)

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
	t.Logf("并发完成与取消只有一次生效，原任务 → %s，队首 → %s（%s），下一项仍为 %s",
		final.Tasks[0].Status, final.Tasks[6].Status, final.Tasks[6].NodeID, final.Tasks[7].Status)
	logNodeUsage(t, "并发终止并补位后", final.Nodes)
}

func logNodeUsage(t *testing.T, step string, nodes []Node) {
	t.Helper()
	var output strings.Builder
	output.WriteString(step)
	for _, node := range nodes {
		fmt.Fprintf(&output, "\n  %s  已分配 %d/%d · 剩余 %d", node.ID, node.UsedGPU, node.TotalGPU, node.FreeGPU)
	}
	t.Log(output.String())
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
