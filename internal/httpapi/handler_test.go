package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"mini_ai_platform/internal/platform"
)

type apiTestTask struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	GPUCount   int             `json:"gpuCount"`
	Status     string          `json:"status"`
	NodeID     json.RawMessage `json:"nodeId"`
	CreatedAt  string          `json:"createdAt"`
	StartedAt  json.RawMessage `json:"startedAt"`
	FinishedAt json.RawMessage `json:"finishedAt"`
}

type apiTestNode struct {
	ID       string `json:"id"`
	TotalGPU int    `json:"totalGpu"`
	UsedGPU  int    `json:"usedGpu"`
	FreeGPU  int    `json:"freeGpu"`
}

type apiTestOverview struct {
	Tasks []apiTestTask `json:"tasks"`
	Nodes []apiTestNode `json:"nodes"`
}

func TestAPIQueuesAndSchedulesWaitingTask(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, platform.NewService())

	var overview apiTestOverview
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &overview)
	if overview.Tasks == nil || len(overview.Tasks) != 0 {
		t.Fatalf("initial tasks = %v, want an empty array", overview.Tasks)
	}
	if want := []apiTestNode{{"node-a", 4, 0, 4}, {"node-b", 2, 0, 2}}; !reflect.DeepEqual(overview.Nodes, want) {
		t.Fatalf("initial nodes = %+v, want %+v", overview.Nodes, want)
	}
	logOverview(t, "初始集群", overview)

	var tasks [3]apiTestTask
	for i, want := range []struct {
		gpuCount int
		status   string
		nodeID   string
	}{
		{4, "RUNNING", `"node-a"`},
		{2, "RUNNING", `"node-b"`},
		{1, "QUEUED", "null"},
	} {
		name := fmt.Sprintf("train-%d", i+1)
		body := fmt.Sprintf(`{"name":%q,"gpuCount":%d}`, name, want.gpuCount)
		task := &tasks[i]
		requestAPI(t, mux, http.MethodPost, "/api/tasks/submit", body, http.StatusCreated, task)
		if task.ID == "" || task.Name != name || task.GPUCount != want.gpuCount || task.Status != want.status ||
			string(task.NodeID) != want.nodeID || task.CreatedAt == "" || string(task.FinishedAt) != "null" {
			t.Fatalf("submit %s: unexpected task %+v", name, task)
		}
	}
	if string(tasks[2].StartedAt) != "null" {
		t.Fatalf("queued task startedAt = %s, want null", tasks[2].StartedAt)
	}
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &overview)
	if !reflect.DeepEqual(overview.Tasks, tasks[:]) {
		t.Fatalf("tasks after submission = %+v, want %+v", overview.Tasks, tasks)
	}
	if want := []apiTestNode{{"node-a", 4, 4, 0}, {"node-b", 2, 2, 0}}; !reflect.DeepEqual(overview.Nodes, want) {
		t.Fatalf("nodes after submission = %+v, want %+v", overview.Nodes, want)
	}
	logOverview(t, "依次提交 4、2、1 卡任务", overview)

	completeBody := fmt.Sprintf(`{"id":%q}`, tasks[0].ID)
	var completed apiTestTask
	requestAPI(t, mux, http.MethodPost, "/api/tasks/complete", completeBody, http.StatusOK, &completed)
	if completed.ID != tasks[0].ID || completed.Status != "COMPLETED" || string(completed.NodeID) != `"node-a"` ||
		len(completed.FinishedAt) == 0 || string(completed.FinishedAt) == "null" {
		t.Fatalf("complete: unexpected task %+v", completed)
	}
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &overview)
	if len(overview.Tasks) != 3 || !reflect.DeepEqual(overview.Tasks[0], completed) || !reflect.DeepEqual(overview.Tasks[1], tasks[1]) {
		t.Fatalf("unexpected task order or state: %+v", overview.Tasks)
	}
	waiting := overview.Tasks[2]
	if waiting.ID != tasks[2].ID || waiting.Status != "RUNNING" || string(waiting.NodeID) != `"node-a"` ||
		len(waiting.StartedAt) == 0 || string(waiting.StartedAt) == "null" {
		t.Fatalf("waiting task did not get scheduled: %+v", waiting)
	}
	if want := []apiTestNode{{"node-a", 4, 1, 3}, {"node-b", 2, 2, 0}}; !reflect.DeepEqual(overview.Nodes, want) {
		t.Fatalf("nodes after completion = %+v, want %+v", overview.Nodes, want)
	}
	logOverview(t, "完成 4 卡任务后，等待任务自动补位", overview)

	var replayed apiTestTask
	requestAPI(t, mux, http.MethodPost, "/api/tasks/complete", completeBody, http.StatusOK, &replayed)
	if !reflect.DeepEqual(replayed, completed) {
		t.Fatalf("completion replay = %+v, want %+v", replayed, completed)
	}
	var afterReplay apiTestOverview
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &afterReplay)
	if !reflect.DeepEqual(afterReplay, overview) {
		t.Fatalf("completion replay changed the overview: %+v", afterReplay)
	}
	t.Logf("重复完成 %s 后，任务状态与 GPU 用量一致", completed.Name)
}

func TestAPICancelsQueuedAndRunningTasks(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, platform.NewService())

	var running, other, queued apiTestTask
	requestAPI(t, mux, http.MethodPost, "/api/tasks/submit", `{"name":"a","gpuCount":4}`, http.StatusCreated, &running)
	requestAPI(t, mux, http.MethodPost, "/api/tasks/submit", `{"name":"b","gpuCount":2}`, http.StatusCreated, &other)
	requestAPI(t, mux, http.MethodPost, "/api/tasks/submit", `{"name":"c","gpuCount":1}`, http.StatusCreated, &queued)

	cancelQueued := fmt.Sprintf(`{"id":%q}`, queued.ID)
	var canceled apiTestTask
	requestAPI(t, mux, http.MethodPost, "/api/tasks/cancel", cancelQueued, http.StatusOK, &canceled)
	if canceled.Status != "CANCELED" || string(canceled.NodeID) != "null" || string(canceled.StartedAt) != "null" {
		t.Fatalf("cancel queued task: unexpected task %+v", canceled)
	}
	var overview apiTestOverview
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &overview)
	if want := []apiTestNode{{"node-a", 4, 4, 0}, {"node-b", 2, 2, 0}}; !reflect.DeepEqual(overview.Nodes, want) {
		t.Fatalf("queued cancellation changed GPU usage: %+v", overview.Nodes)
	}
	logOverview(t, "取消排队任务，节点用量不变", overview)

	cancelRunning := fmt.Sprintf(`{"id":%q}`, running.ID)
	requestAPI(t, mux, http.MethodPost, "/api/tasks/cancel", cancelRunning, http.StatusOK, &canceled)
	if canceled.Status != "CANCELED" || string(canceled.NodeID) != `"node-a"` {
		t.Fatalf("cancel running task: unexpected task %+v", canceled)
	}
	var replayed apiTestTask
	requestAPI(t, mux, http.MethodPost, "/api/tasks/cancel", cancelRunning, http.StatusOK, &replayed)
	if !reflect.DeepEqual(replayed, canceled) {
		t.Fatalf("cancel replay = %+v, want %+v", replayed, canceled)
	}
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &overview)
	if want := []apiTestNode{{"node-a", 4, 0, 4}, {"node-b", 2, 2, 0}}; !reflect.DeepEqual(overview.Nodes, want) {
		t.Fatalf("nodes after cancellation and replay = %+v, want %+v", overview.Nodes, want)
	}
	logOverview(t, "取消运行任务并重放取消请求", overview)
}

func TestAPIReturnsRequestAndStateErrors(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, platform.NewService())

	var running, queued apiTestTask
	requestAPI(t, mux, http.MethodPost, "/api/tasks/submit", `{"name":"a","gpuCount":4}`, http.StatusCreated, &running)
	requestAPI(t, mux, http.MethodPost, "/api/tasks/submit", `{"name":"b","gpuCount":3}`, http.StatusCreated, &queued)
	waitingBody := fmt.Sprintf(`{"id":%q}`, queued.ID)
	var before apiTestOverview
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &before)

	for _, tt := range []struct {
		name   string
		action string
		body   string
		status int
		code   string
	}{
		{"empty body", "submit", "", 400, "INVALID_REQUEST"},
		{"malformed JSON", "submit", "{", 400, "INVALID_REQUEST"},
		{"top level null", "submit", "null", 400, "INVALID_REQUEST"},
		{"top level array", "submit", "[]", 400, "INVALID_REQUEST"},
		{"extra JSON", "submit", `{"name":"a","gpuCount":1}{}`, 400, "INVALID_REQUEST"},
		{"missing name", "submit", `{"gpuCount":1}`, 400, "INVALID_TASK_NAME"},
		{"blank name", "submit", `{"name":" ","gpuCount":1}`, 400, "INVALID_TASK_NAME"},
		{"wrong name type", "submit", `{"name":17,"gpuCount":1}`, 400, "INVALID_TASK_NAME"},
		{"missing GPU count", "submit", `{"name":"a"}`, 400, "INVALID_GPU_COUNT"},
		{"wrong GPU count type", "submit", `{"name":"a","gpuCount":"1"}`, 400, "INVALID_GPU_COUNT"},
		{"fractional GPU count", "submit", `{"name":"a","gpuCount":1.5}`, 400, "INVALID_GPU_COUNT"},
		{"zero GPUs", "submit", `{"name":"a","gpuCount":0}`, 400, "INVALID_GPU_COUNT"},
		{"more GPUs than one node", "submit", `{"name":"a","gpuCount":5}`, 400, "INVALID_GPU_COUNT"},
		{"empty ID", "complete", `{"id":""}`, 400, "INVALID_TASK_ID"},
		{"wrong ID type", "cancel", `{"id":17}`, 400, "INVALID_TASK_ID"},
		{"missing task", "cancel", `{"id":"unknown-task"}`, 404, "TASK_NOT_FOUND"},
		{"invalid transition", "complete", waitingBody, 409, "INVALID_TASK_STATE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var response struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			requestAPI(t, mux, http.MethodPost, "/api/tasks/"+tt.action, tt.body, tt.status, &response)
			if response.Error.Code != tt.code || response.Error.Message == "" {
				t.Fatalf("error = %+v, want code %q and a message", response.Error, tt.code)
			}
			t.Logf("错误响应 %s · %s", response.Error.Code, response.Error.Message)
		})
	}

	var after apiTestOverview
	requestAPI(t, mux, http.MethodGet, "/api/overview", "", http.StatusOK, &after)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("rejected requests changed the overview: %+v", after)
	}
	t.Log("拒绝请求前后的任务状态与节点用量一致")
}

func logOverview(t *testing.T, stage string, overview apiTestOverview) {
	t.Helper()
	var output strings.Builder
	output.WriteString(stage)
	for _, node := range overview.Nodes {
		usage := "[" + strings.Repeat("#", node.UsedGPU) + strings.Repeat("-", node.FreeGPU) + "]"
		fmt.Fprintf(&output, "\n  %-6s | %-6s | 已分配 %d/%d | 剩余 %d", node.ID, usage, node.UsedGPU, node.TotalGPU, node.FreeGPU)
	}
	for _, task := range overview.Tasks {
		node := strings.Trim(string(task.NodeID), `"`)
		if node == "null" {
			node = "未分配"
		}
		fmt.Fprintf(&output, "\n  %-7s | %d GPU | %-9s | 节点 %s", task.Name, task.GPUCount, task.Status, node)
	}
	t.Log(output.String())
}

func requestAPI(t *testing.T, handler http.Handler, method, path, body string, wantStatus int, response any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s %s returned %d, want %d. Body: %s", method, path, rec.Code, wantStatus, rec.Body.String())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("%s %s content type = %q", method, path, rec.Header().Get("Content-Type"))
	}
	if err := json.Unmarshal(rec.Body.Bytes(), response); err != nil {
		t.Fatalf("%s %s returned invalid JSON: %v", method, path, err)
	}
	t.Logf("%s %s → HTTP %d", method, path, rec.Code)
}
