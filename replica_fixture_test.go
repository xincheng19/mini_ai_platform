package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mini_ai_platform/internal/testdb"
)

func buildReplicaBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "mini-ai-platform")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binary, ".")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build backend: %v\n%s", err, output)
	}
	return binary
}

func startReplicaPair(t *testing.T, binary string) [2]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	dsn := testdb.NewSchema(t, ctx, "db/init.sql").FormatDSN()
	return startSharedReplicas(t, ctx, binary, dsn)
}

func startSharedReplicas(t *testing.T, ctx context.Context, binary, dsn string) [2]string {
	t.Helper()
	return [2]string{startReplica(t, ctx, binary, dsn), startReplica(t, ctx, binary, dsn)}
}

func startReplica(t *testing.T, startup context.Context, binary, dsn string) string {
	t.Helper()
	cmd := exec.Command(binary, "-addr", "127.0.0.1:0")
	cmd.Env = append(cmd.Environ(), "MINI_AI_MYSQL_DSN="+dsn)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("capture backend logs: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start backend: %v", err)
	}

	ready := make(chan string, 1)
	done := make(chan struct{})
	var exitErr error
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			if _, address, found := strings.Cut(line, "Mini AI Computing Platform: "); found {
				ready <- address
			} else {
				t.Logf("后端 %d · %s", cmd.Process.Pid, line)
			}
		}
		exitErr = errors.Join(scanner.Err(), cmd.Wait())
	}()
	t.Cleanup(func() {
		select {
		case <-done:
			if !t.Failed() {
				t.Errorf("backend %d stopped during the test: %v", cmd.Process.Pid, exitErr)
			}
		default:
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Errorf("stop backend %d: %v", cmd.Process.Pid, err)
			}
			<-done
		}
	})

	select {
	case address := <-ready:
		t.Logf("后端 %d 已启动 · %s", cmd.Process.Pid, address)
		return address
	case <-done:
		t.Fatalf("backend stopped before listening: %v", exitErr)
	case <-startup.Done():
		t.Fatalf("wait for backend to listen: %v", startup.Err())
	}
	return ""
}

type replicaRequest struct {
	path string
	body any // A nil body makes a GET request.
}

type replicaResponse struct {
	status int
	body   []byte
}

var replicaClient = &http.Client{Timeout: 10 * time.Second}

func callReplica(t *testing.T, base string, request replicaRequest) replicaResponse {
	t.Helper()
	response, err := sendReplicaRequest(t.Context(), base, request)
	if err != nil {
		t.Fatalf("%s%s: %v", base, request.path, err)
	}
	return response
}

func callReplicasTogether(t *testing.T, bases [2]string, requests []replicaRequest) []replicaResponse {
	t.Helper()
	ctx := t.Context()
	start := make(chan struct{})
	var ready, inFlight sync.WaitGroup
	ready.Add(len(requests))
	responses := make([]replicaResponse, len(requests))
	for i, request := range requests {
		inFlight.Go(func() {
			ready.Done()
			<-start
			base := bases[i%len(bases)]
			response, err := sendReplicaRequest(ctx, base, request)
			if err != nil {
				t.Errorf("request %d to %s%s: %v", i+1, base, request.path, err)
				return
			}
			responses[i] = response
		})
	}
	ready.Wait()
	now := time.Now()
	close(start)
	inFlight.Wait()
	if t.Failed() {
		t.FailNow()
	}
	t.Logf("两个副本并发处理 %d 个 HTTP 请求 · 耗时 %s", len(requests), time.Since(now).Round(time.Millisecond))
	return responses
}

func sendReplicaRequest(ctx context.Context, base string, request replicaRequest) (replicaResponse, error) {
	method := http.MethodGet
	var body io.Reader
	if request.body != nil {
		data, err := json.Marshal(request.body)
		if err != nil {
			return replicaResponse{}, fmt.Errorf("encode request: %w", err)
		}
		method = http.MethodPost
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+request.path, body)
	if err != nil {
		return replicaResponse{}, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := replicaClient.Do(req)
	if err != nil {
		return replicaResponse{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return replicaResponse{status: resp.StatusCode, body: data}, err
}
