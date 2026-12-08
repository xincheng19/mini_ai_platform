package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"mini_ai_platform/internal/platform"
)

var errInvalidRequest = errors.New("invalid request body")

// Register installs the platform API routes on mux.
func Register(mux *http.ServeMux, service *platform.Service) {
	mux.HandleFunc("GET /api/overview", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		snapshot, err := service.Snapshot(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, toOverviewResponse(snapshot))
	})
	mux.HandleFunc("POST /api/tasks/submit", taskHandler(http.StatusCreated, func(ctx context.Context, input submitRequest) (platform.Task, error) {
		return service.Submit(ctx, input.Name, input.GPUCount)
	}))
	mux.HandleFunc("POST /api/tasks/complete", taskHandler(http.StatusOK, func(ctx context.Context, input taskRequest) (platform.Task, error) {
		return service.Complete(ctx, input.ID)
	}))
	mux.HandleFunc("POST /api/tasks/cancel", taskHandler(http.StatusOK, func(ctx context.Context, input taskRequest) (platform.Task, error) {
		return service.Cancel(ctx, input.ID)
	}))
}

func taskHandler[T any](status int, action func(context.Context, T) (platform.Task, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		input, err := decodeRequest[T](r.Body)
		if err != nil {
			writeError(w, err)
			return
		}

		task, err := action(r.Context(), input)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, status, toTaskResponse(task))
	}
}

func decodeRequest[T any](body io.Reader) (T, error) {
	var zero T
	var input *T
	decoder := json.NewDecoder(body)
	err := decoder.Decode(&input)
	var typeError *json.UnmarshalTypeError
	if err != nil && !errors.As(err, &typeError) {
		return zero, errInvalidRequest
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return zero, errInvalidRequest
	}
	if typeError != nil {
		switch typeError.Field {
		case "name":
			return zero, platform.ErrInvalidTaskName
		case "gpuCount":
			return zero, platform.ErrInvalidGPUCount
		case "id":
			return zero, platform.ErrInvalidTaskID
		default:
			return zero, errInvalidRequest
		}
	}
	if input == nil {
		return zero, errInvalidRequest
	}
	return *input, nil
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	var detail errorDetail
	switch {
	case errors.Is(err, errInvalidRequest):
		detail = errorDetail{Code: "INVALID_REQUEST", Message: "请求体必须是一个 JSON 对象"}
	case errors.Is(err, platform.ErrInvalidTaskName):
		detail = errorDetail{Code: "INVALID_TASK_NAME", Message: "name 必须是非空字符串"}
	case errors.Is(err, platform.ErrInvalidGPUCount):
		detail = errorDetail{Code: "INVALID_GPU_COUNT", Message: "gpuCount 必须是 1 到 4 之间的整数"}
	case errors.Is(err, platform.ErrInvalidTaskID):
		detail = errorDetail{Code: "INVALID_TASK_ID", Message: "id 必须是非空字符串"}
	case errors.Is(err, platform.ErrTaskNotFound):
		status = http.StatusNotFound
		detail = errorDetail{Code: "TASK_NOT_FOUND", Message: "任务不存在"}
	case errors.Is(err, platform.ErrInvalidTaskState):
		status = http.StatusConflict
		detail = errorDetail{Code: "INVALID_TASK_STATE", Message: "任务当前状态不允许执行此操作"}
	default:
		log.Printf("platform API error: %v", err)
		status = http.StatusInternalServerError
		detail = errorDetail{Code: "INTERNAL_ERROR", Message: "处理请求时发生内部错误"}
	}
	writeJSON(w, status, errorResponse{Error: detail})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write platform API response: %v", err)
	}
}
