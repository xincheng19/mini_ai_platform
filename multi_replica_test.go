package main

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"

	"mini_ai_platform/internal/platform"
)

func TestMySQLMultiReplicaScheduling(t *testing.T) {
	if os.Getenv("MINI_AI_TEST_MYSQL_DSN") == "" {
		t.Skip("set MINI_AI_TEST_MYSQL_DSN to run the MySQL multi-replica test")
	}
	binary := buildReplicaBinary(t)

	t.Run("two_four_gpu_submissions", func(t *testing.T) {
		bases := startReplicaPair(t, binary)
		request := replicaSubmission("四卡任务", 4)
		responses := callReplicasTogether(t, bases, []replicaRequest{request, request})
		tasks := make([]platform.Task, len(responses))
		running := 0
		for i, response := range responses {
			task := decodeReplicaResponse[platform.Task](t, response, http.StatusCreated)
			tasks[i] = task
			switch task.Status {
			case platform.StatusRunning:
				running++
				if task.NodeID != "node-a" {
					t.Fatalf("四卡任务只能在 node-a 运行，实际为 %+v", task)
				}
			case platform.StatusQueued:
				if task.NodeID != "" {
					t.Fatalf("排队任务已绑定节点，实际为 %+v", task)
				}
			default:
				t.Fatalf("新任务状态应为 RUNNING 或 QUEUED，实际为 %+v", task)
			}
			t.Logf("副本 %d · HTTP %d · 任务 %s · %s · 节点 %q", i+1, response.status, task.ID, task.Status, task.NodeID)
		}
		if running != 1 {
			t.Fatalf("两个四卡申请应有一个运行、一个排队，实际有 %d 个运行", running)
		}
		snapshot := readReplicaOverview(t, bases)
		requireReplicaTasks(t, snapshot.Tasks, tasks)
		requireReplicaGPUUsage(t, snapshot.Nodes, 4, 0)
	})

	t.Run("fifty_single_gpu_submissions", func(t *testing.T) {
		bases := startReplicaPair(t, binary)
		requests := make([]replicaRequest, 50)
		for i := range requests {
			requests[i] = replicaSubmission("单卡任务", 1)
		}
		responses := callReplicasTogether(t, bases, requests)
		tasks := make([]platform.Task, len(responses))
		for i, response := range responses {
			tasks[i] = decodeReplicaResponse[platform.Task](t, response, http.StatusCreated)
		}
		snapshot := readReplicaOverview(t, bases)
		requireReplicaTasks(t, snapshot.Tasks, tasks)
		requireReplicaGPUUsage(t, snapshot.Nodes, 4, 2)
		for i, task := range snapshot.Tasks {
			want := platform.StatusQueued
			if i < 6 {
				want = platform.StatusRunning
			}
			if task.GPUCount != 1 || task.Status != want {
				t.Fatalf("入队位次 %d 应为单卡 %s 任务，实际为 %+v", i+1, want, task)
			}
		}
		t.Log("两个副本各受理 25 个请求，50 个任务均持久化 · 6 个运行 · 44 个排队")
	})

	t.Run("competing_terminal_updates", func(t *testing.T) {
		bases := startReplicaPair(t, binary)
		tasks := make([]platform.Task, 0, 3)
		for i, gpuCount := range []int{4, 2, 1} {
			response := callReplica(t, bases[i%len(bases)], replicaSubmission("终态竞争", gpuCount))
			tasks = append(tasks, decodeReplicaResponse[platform.Task](t, response, http.StatusCreated))
		}
		if tasks[0].Status != platform.StatusRunning || tasks[0].NodeID != "node-a" ||
			tasks[1].Status != platform.StatusRunning || tasks[1].NodeID != "node-b" ||
			tasks[2].Status != platform.StatusQueued {
			t.Fatalf("终态测试需要先占满两个节点并排队一个任务，实际为 %+v", tasks)
		}
		before := readReplicaOverview(t, bases)
		requireReplicaTasks(t, before.Tasks, tasks)

		body := map[string]string{"id": tasks[0].ID}
		requests := []replicaRequest{
			{path: "/api/tasks/complete", body: body},
			{path: "/api/tasks/cancel", body: body},
		}
		responses := callReplicasTogether(t, bases, requests)
		winner := 0
		if responses[0].status == http.StatusConflict {
			winner = 1
		}
		loser := 1 - winner
		updated := decodeReplicaResponse[platform.Task](t, responses[winner], http.StatusOK)
		conflict := decodeReplicaResponse[struct {
			Error struct{ Code string }
		}](t, responses[loser], http.StatusConflict)
		if conflict.Error.Code != "INVALID_TASK_STATE" {
			t.Fatalf("预期状态冲突，实际错误码为 %q", conflict.Error.Code)
		}
		wantStatus := [2]platform.Status{platform.StatusCompleted, platform.StatusCanceled}[winner]
		if updated.ID != tasks[0].ID || updated.Status != wantStatus || updated.FinishedAt.IsZero() {
			t.Fatalf("任务应变为 %s 并保存结束时间，实际为 %+v", wantStatus, updated)
		}

		after := readReplicaOverview(t, bases)
		requireReplicaGPUUsage(t, after.Nodes, 1, 2)
		if len(after.Tasks) != len(tasks) || after.Tasks[0] != updated || after.Tasks[1] != tasks[1] {
			t.Fatalf("仅应更新原四卡任务与已排队任务，实际为 %+v", after.Tasks)
		}
		started := after.Tasks[2]
		if started.ID != tasks[2].ID || started.Status != platform.StatusRunning ||
			started.NodeID != "node-a" || started.StartedAt.IsZero() {
			t.Fatalf("应由原排队任务补位到 node-a，实际为 %+v", started)
		}

		replay := callReplica(t, bases[loser], requests[winner])
		if replayed := decodeReplicaResponse[platform.Task](t, replay, http.StatusOK); replayed != updated {
			t.Fatalf("另一副本重放应返回原终态记录，实际为 %+v", replayed)
		}
		replayed := readReplicaOverview(t, bases)
		if !slices.Equal(replayed.Tasks, after.Tasks) || !slices.Equal(replayed.Nodes, after.Nodes) {
			t.Fatalf("重放改变了任务或 GPU 用量，实际为 %+v", replayed)
		}
		t.Logf("完成请求 HTTP %d · 取消请求 HTTP %d · 终态 %s · 跨副本重放 HTTP %d · 补位一次",
			responses[0].status, responses[1].status, updated.Status, replay.status)
	})
}

func replicaSubmission(name string, gpuCount int) replicaRequest {
	return replicaRequest{
		path: "/api/tasks/submit",
		body: map[string]any{"name": name, "gpuCount": gpuCount},
	}
}

func decodeReplicaResponse[T any](t *testing.T, response replicaResponse, status int) T {
	t.Helper()
	if response.status != status {
		t.Fatalf("预期 HTTP %d，实际为 %d · %s", status, response.status, response.body)
	}
	var decoded T
	if err := json.Unmarshal(response.body, &decoded); err != nil {
		t.Fatalf("解析 HTTP %d 响应失败 · %v · %s", status, err, response.body)
	}
	return decoded
}

func readReplicaOverview(t *testing.T, bases [2]string) platform.Snapshot {
	t.Helper()
	request := replicaRequest{path: "/api/overview"}
	first := decodeReplicaResponse[platform.Snapshot](t, callReplica(t, bases[0], request), http.StatusOK)
	second := decodeReplicaResponse[platform.Snapshot](t, callReplica(t, bases[1], request), http.StatusOK)
	if !slices.Equal(first.Tasks, second.Tasks) || !slices.Equal(first.Nodes, second.Nodes) {
		t.Fatalf("两个副本的概览不一致 · 副本 1 %+v · 副本 2 %+v", first, second)
	}
	return first
}

func requireReplicaTasks(t *testing.T, persisted, accepted []platform.Task) {
	t.Helper()
	if len(persisted) != len(accepted) {
		t.Fatalf("持久化了 %d 个任务，实际受理 %d 个任务", len(persisted), len(accepted))
	}
	want := make(map[string]platform.Task, len(accepted))
	for _, task := range accepted {
		if task.ID == "" {
			t.Fatal("受理响应缺少任务 ID")
		}
		if _, exists := want[task.ID]; exists {
			t.Fatalf("重复受理任务 ID %q", task.ID)
		}
		want[task.ID] = task
	}
	for _, task := range persisted {
		if expected, found := want[task.ID]; !found || expected != task {
			t.Fatalf("持久化任务与受理响应不符 · 实际 %+v · 预期 %+v", task, expected)
		}
		delete(want, task.ID)
	}
}

func requireReplicaGPUUsage(t *testing.T, nodes []platform.Node, usedA, usedB int) {
	t.Helper()
	want := []platform.Node{
		{ID: "node-a", TotalGPU: 4, UsedGPU: usedA, FreeGPU: 4 - usedA},
		{ID: "node-b", TotalGPU: 2, UsedGPU: usedB, FreeGPU: 2 - usedB},
	}
	if !slices.Equal(nodes, want) {
		t.Fatalf("节点 GPU 用量不符 · 实际 %+v · 预期 %+v", nodes, want)
	}
	t.Logf("两个副本概览一致 · node-a 已用 %d/4 · node-b 已用 %d/2", usedA, usedB)
}
