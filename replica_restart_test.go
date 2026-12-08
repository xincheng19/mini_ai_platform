package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"mini_ai_platform/internal/platform"
)

func TestComposeReplicaRestartRecovery(t *testing.T) {
	if os.Getenv("MINI_AI_TEST_COMPOSE") != "1" {
		t.Skip("set MINI_AI_TEST_COMPOSE=1 to run the Compose restart test")
	}
	binary := buildReplicaBinary(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()

	override := filepath.Join(t.TempDir(), "ports.yaml")
	if err := os.WriteFile(override, []byte(`services:
  mysql:
    ports: !override
      - target: 3306
        host_ip: 127.0.0.1
`), 0600); err != nil {
		t.Fatalf("write test port override: %v", err)
	}
	project := "mini-ai-restart-" + strings.ToLower(rand.Text())
	rootPassword, appPassword := rand.Text(), rand.Text()
	docker := func(ctx context.Context, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Env = append(cmd.Environ(), "MYSQL_ROOT_PASSWORD="+rootPassword, "MYSQL_PASSWORD="+appPassword)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s%s", strings.Join(args, " "), err, output, stderr.String())
		}
		return strings.TrimSpace(string(output))
	}
	compose := func(ctx context.Context, args ...string) string {
		t.Helper()
		return docker(ctx, append([]string{"compose", "--project-name", project, "-f", "compose.yaml", "-f", override}, args...)...)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		compose(cleanupCtx, "down", "--volumes")
	})

	compose(ctx, "up", "-d", "--wait", "--wait-timeout", "90", "mysql")
	const volumeFormat = `{{range .Mounts}}{{if eq .Destination "/var/lib/mysql"}}{{.Name}}{{end}}{{end}}`
	oldContainer := compose(ctx, "ps", "-q", "mysql")
	oldVolume := docker(ctx, "inspect", "--format", volumeFormat, oldContainer)
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = "mini_ai_platform", appPassword, "mini_ai_platform"
	cfg.Net = "tcp"
	cfg.Addr = compose(ctx, "port", "mysql", "3306")

	var before platform.Snapshot
	if !t.Run("before_restart", func(t *testing.T) {
		bases := startSharedReplicas(t, ctx, binary, cfg.FormatDSN())
		inputs := []struct {
			gpus   int
			status platform.Status
			node   string
		}{
			{4, platform.StatusRunning, "node-a"},
			{2, platform.StatusRunning, "node-b"},
			{1, platform.StatusQueued, ""},
			{4, platform.StatusQueued, ""},
		}
		tasks := make([]platform.Task, 0, len(inputs))
		for i, input := range inputs {
			resp := callReplica(t, bases[i%len(bases)], replicaSubmission("重启验收", input.gpus))
			task := decodeReplicaResponse[platform.Task](t, resp, http.StatusCreated)
			if task.GPUCount != input.gpus || task.Status != input.status || task.NodeID != input.node {
				t.Fatalf("第 %d 个任务的初始分配不符，实际 %+v", i+1, task)
			}
			tasks = append(tasks, task)
			t.Logf("入队 %d · %s · %d 卡 · %s · 节点 %q", i+1, task.ID, task.GPUCount, task.Status, task.NodeID)
		}
		before = readReplicaOverview(t, bases)
		if !slices.Equal(before.Tasks, tasks) {
			t.Fatalf("重启前的入队顺序或任务状态与受理结果不符，实际 %+v", before.Tasks)
		}
		requireReplicaGPUUsage(t, before.Nodes, 4, 2)
	}) {
		return
	}

	t.Log("两个后端均已停止，开始重建 MySQL 容器")
	compose(ctx, "up", "-d", "--force-recreate", "--wait", "--wait-timeout", "90", "mysql")
	newContainer := compose(ctx, "ps", "-q", "mysql")
	newVolume := docker(ctx, "inspect", "--format", volumeFormat, newContainer)
	if newContainer == oldContainer || oldVolume == "" || newVolume != oldVolume {
		t.Fatalf("期望重建 MySQL 容器并复用原命名卷，容器 %q → %q，卷 %q → %q",
			oldContainer, newContainer, oldVolume, newVolume)
	}
	t.Logf("MySQL 已用新容器启动，继续使用原卷 %s", newVolume)
	cfg.Addr = compose(ctx, "port", "mysql", "3306")

	t.Run("after_restart", func(t *testing.T) {
		bases := startSharedReplicas(t, ctx, binary, cfg.FormatDSN())
		restored := readReplicaOverview(t, bases)
		if !slices.Equal(restored.Tasks, before.Tasks) || !slices.Equal(restored.Nodes, before.Nodes) {
			t.Fatalf("重启前后快照不一致\n重启前 %+v\n重启后 %+v", before, restored)
		}
		t.Log("两个新后端的任务 ID、状态、时间、节点绑定、入队顺序和 GPU 用量均已恢复")

		request := replicaRequest{path: "/api/tasks/complete", body: map[string]string{"id": before.Tasks[0].ID}}
		resp := callReplica(t, bases[1], request)
		completed := decodeReplicaResponse[platform.Task](t, resp, http.StatusOK)
		if completed.ID != before.Tasks[0].ID || completed.Status != platform.StatusCompleted || completed.FinishedAt.IsZero() {
			t.Fatalf("原四卡任务应保存完成状态，实际 %+v", completed)
		}
		after := readReplicaOverview(t, bases)
		requireReplicaGPUUsage(t, after.Nodes, 1, 2)
		if len(after.Tasks) != len(before.Tasks) || after.Tasks[0] != completed ||
			after.Tasks[1] != before.Tasks[1] || after.Tasks[3] != before.Tasks[3] {
			t.Fatalf("完成四卡任务后应保留其他任务及其队列顺序，实际 %+v", after.Tasks)
		}
		started := after.Tasks[2]
		if started.ID != before.Tasks[2].ID || started.Status != platform.StatusRunning ||
			started.NodeID != "node-a" || started.StartedAt.IsZero() {
			t.Fatalf("原队首单卡任务应补位到 node-a，实际 %+v", started)
		}
		t.Logf("副本 2 完成 %s，原队首 %s 补位到 node-a，后续四卡任务继续排队", completed.ID, started.ID)

		replay := decodeReplicaResponse[platform.Task](t, callReplica(t, bases[0], request), http.StatusOK)
		snapshot := readReplicaOverview(t, bases)
		if replay != completed || !slices.Equal(snapshot.Tasks, after.Tasks) || !slices.Equal(snapshot.Nodes, after.Nodes) {
			t.Fatalf("副本 1 重放完成请求后状态或用量不一致，实际 %+v", snapshot)
		}
		t.Log("副本 1 重放返回同一终态，GPU 只释放一次")
	})
}
