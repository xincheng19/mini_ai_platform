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
	t.Logf("Best Fit 放置结果 · %d 卡 → %s（%s），%d 卡 → %s（%s）",
		small.GPUCount, small.NodeID, small.Status, large.GPUCount, large.NodeID, large.Status)
}

func TestSchedulingRequiresOneNodeAndBreaksTiesByID(t *testing.T) {
	service := NewService()
	nodeBTask := submitTask(t, service, "fill node-b", 2)
	submitTask(t, service, "partially fill node-a", 2)
	if _, err := service.Complete(t.Context(), nodeBTask.ID); err != nil {
		t.Fatal(err)
	}

	tie := submitTask(t, service, "one GPU in a tie", 1)
	if tie.Status != StatusRunning || tie.NodeID != "node-a" {
		t.Fatalf("one-GPU task in a tie = %s on %q, want RUNNING on node-a", tie.Status, tie.NodeID)
	}
	t.Logf("两个节点余量相同时，%d 卡任务 → %s（%s）", tie.GPUCount, tie.NodeID, tie.Status)

	large := submitTask(t, service, "three GPUs", 3)
	if large.Status != StatusQueued || large.NodeID != "" {
		t.Fatalf("three-GPU task = %s on %q, want QUEUED without a node", large.Status, large.NodeID)
	}
	logNodeUsage(t, "没有单个节点能满足三卡需求", mustSnapshot(t, service).Nodes)
	t.Logf("申请 %d 卡 → %s", large.GPUCount, large.Status)
	small := submitTask(t, service, "one GPU", 1)
	if small.Status != StatusRunning || small.NodeID != "node-b" {
		t.Fatalf("one-GPU task with node-a reserved = %s on %q, want RUNNING on node-b", small.Status, small.NodeID)
	}
	t.Logf("为三卡任务预留 node-a 后，%d 卡任务 → %s（%s）", small.GPUCount, small.NodeID, small.Status)
}

func TestSchedulingReservesNodeForOldestWaitingTask(t *testing.T) {
	service := NewService()
	running := submitTask(t, service, "running three GPUs", 3)
	one := submitTask(t, service, "running one GPU", 1)
	submitTask(t, service, "running one GPU on node-b", 1)
	large := submitTask(t, service, "waiting four GPUs", 4)
	next := submitTask(t, service, "waiting two GPUs", 2)
	if one.NodeID != "node-a" || large.Status != StatusQueued || next.Status != StatusQueued {
		t.Fatalf("unexpected initial placements: one = %+v, large = %+v, next = %+v", one, large, next)
	}

	if _, err := service.Complete(t.Context(), one.ID); err != nil {
		t.Fatal(err)
	}
	replacement := submitTask(t, service, "next one GPU", 1)
	if replacement.Status != StatusRunning || replacement.NodeID != "node-b" {
		t.Fatalf("one-GPU replacement = %+v, want RUNNING on node-b", replacement)
	}
	before := mustSnapshot(t, service)
	if before.Nodes[0].FreeGPU != 1 || before.Tasks[3].Status != StatusQueued {
		t.Fatalf("node-a should accumulate free GPUs while the four-GPU task waits: %+v", before)
	}
	logNodeUsage(t, "单卡任务结束，新单卡任务分配到 node-b，node-a 保留空出的 GPU", before.Nodes)

	if _, err := service.Complete(t.Context(), running.ID); err != nil {
		t.Fatal(err)
	}
	after := mustSnapshot(t, service)
	started := after.Tasks[3]
	if started.ID != large.ID || started.Status != StatusRunning || started.NodeID != "node-a" || after.Tasks[4].Status != StatusQueued {
		t.Fatalf("oldest task should take node-a before the later two-GPU task: %+v", after)
	}
	checkSnapshotUsage(t, after)
	logNodeUsage(t, "node-a 凑齐四卡后，队首任务启动，后续两卡任务继续等待", after.Nodes)
}

func TestCancelWaitingTaskReleasesNodeReservation(t *testing.T) {
	service := NewService()
	submitTask(t, service, "three GPUs on node-a", 3)
	submitTask(t, service, "one GPU on node-a", 1)
	submitTask(t, service, "one GPU on node-b", 1)
	head := submitTask(t, service, "waiting two GPUs", 2)
	tail := submitTask(t, service, "waiting one GPU", 1)
	if head.Status != StatusQueued || tail.Status != StatusQueued {
		t.Fatalf("node-b should be reserved for the two-GPU task: head = %+v, tail = %+v", head, tail)
	}

	canceled, err := service.Cancel(t.Context(), head.ID)
	if err != nil || canceled.Status != StatusCanceled || canceled.NodeID != "" {
		t.Fatalf("cancel waiting task = %+v, %v", canceled, err)
	}
	after := mustSnapshot(t, service)
	started := after.Tasks[4]
	if started.ID != tail.ID || started.Status != StatusRunning || started.NodeID != "node-b" {
		t.Fatalf("following task should take the GPU freed from reservation: %+v", after)
	}
	checkSnapshotUsage(t, after)
	logNodeUsage(t, "取消队首两卡任务后，单卡任务立即使用 node-b 的空闲卡", after.Nodes)
}

func TestSchedulingSkipsBlockedTaskAndFillsNodeInOrder(t *testing.T) {
	service := NewService()
	submitTask(t, service, "fill node-a", 4)
	nodeBTask := submitTask(t, service, "fill node-b", 2)
	submitTask(t, service, "three GPUs", 3)
	submitTask(t, service, "first one-GPU task", 1)
	submitTask(t, service, "second one-GPU task", 1)
	submitTask(t, service, "third one-GPU task", 1)

	if _, err := service.Complete(t.Context(), nodeBTask.ID); err != nil {
		t.Fatal(err)
	}
	snapshot := mustSnapshot(t, service)
	logNodeUsage(t, "释放 node-b 并补位后的节点用量", snapshot.Nodes)
	for i, want := range []Status{StatusQueued, StatusRunning, StatusRunning, StatusQueued} {
		task := snapshot.Tasks[i+2]
		if task.Status != want {
			t.Errorf("task %q = %s, want %s", task.Name, task.Status, want)
		}
		if want == StatusRunning && task.NodeID != "node-b" {
			t.Errorf("task %q placed on %q, want node-b", task.Name, task.NodeID)
		}
		t.Logf("队列中的第 %d 个任务 · %d 卡 → %s", i+1, task.GPUCount, task.Status)
	}
}
