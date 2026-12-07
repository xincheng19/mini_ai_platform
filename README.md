# Mini AI Computing Platform

Mini AI Computing Platform 是一个用于演示任务排队、GPU 分配和资源释放的轻量平台。模拟集群包含 4 卡的 `node-a` 和 2 卡的 `node-b`，每个任务的 GPU 需求由同一节点满足。

用户可以在 Web 页面提交任务、查看 GPU 用量，并手动完成或取消任务。节点卡片列出运行中的任务。页面每 5 秒刷新一次，也支持手动刷新。

## 本地运行

安装 Go 1.25 或更高版本，在仓库根目录启动服务。

```sh
go run .
```

打开 [GPU 任务管理平台](http://127.0.0.1:8080/)。如果默认端口被占用，可执行 `go run . -addr 127.0.0.1:8081`，然后访问 [备用端口](http://127.0.0.1:8081/)。

## 架构与技术选型

单个 Go 进程通过标准库 `net/http` 提供页面和 API，并使用 `embed` 打包 HTML、CSS 和 JavaScript。页面通过概览接口读取同一时点的任务和节点用量。

| 模块 | 职责 |
| --- | --- |
| [`main.go`](main.go) 与 [`web/`](web) | 启动服务并提供任务提交、操作和节点概览页面。 |
| [`internal/httpapi/`](internal/httpapi) | 定义 JSON 接口，解析输入并把业务错误映射为 HTTP 响应。 |
| [`model.go`](internal/platform/model.go) | 定义任务状态、节点容量、资源快照和业务错误。 |
| [`service.go`](internal/platform/service.go) | 在内存中维护 `QUEUED`、`RUNNING`、`COMPLETED` 和 `CANCELED` 状态。 |
| [`scheduler.go`](internal/platform/scheduler.go) | 按提交顺序扫描等待任务，并用 Best Fit 选择节点。 |

调度会跳过暂时放不下的任务，并为可放置的任务选择分配后剩余 GPU 最少的节点。余量相同时，按节点定义顺序优先选择 `node-a`。GPU 用量由运行中的任务汇总，任务状态变更和等待任务补位由同一把锁保护。

## HTTP API

| 接口 | 请求体 | 成功响应 |
| --- | --- | --- |
| `POST /api/tasks/submit` | `{"name":"train-a","gpuCount":4}` | `201` 和任务记录，含排队状态 |
| `GET /api/overview` | 无 | `200` 和任务、节点的联合快照 |
| `POST /api/tasks/complete` | `{"id":"任务 ID"}` | `200` 和任务记录 |
| `POST /api/tasks/cancel` | `{"id":"任务 ID"}` | `200` 和任务记录 |

重放已成功的完成或取消请求会返回已有的终态记录。非法输入、任务不存在和状态冲突分别返回 `400`、`404` 和 `409`，错误体包含 `error.code` 和 `error.message`。

## 测试方法

在仓库根目录运行调度与 HTTP 接口测试。

```sh
go test -v ./...
go test -v -race ./...
```

详细输出会展示任务状态、节点 GPU 用量和 HTTP 状态码。测试覆盖节点放置、排队与自动补位、重复完成或取消、非法申请、未知任务，以及并发提交和终态竞争。加上 `-count=1` 会强制重新执行测试。

### 浏览器验收

浏览器验收时，依次提交 4 卡、2 卡和 1 卡任务。前两项分别在 `node-a` 和 `node-b` 运行，第三项等待。完成第一项，确认第三项自动转为运行，`node-a` 已分配 1 张 GPU。

## 当前限制

- 本地版本以固定节点和手动完成操作模拟 GPU 执行，使用 Go 工具链完成本地启动和验证。
- 状态保存在单个进程的内存中，服务重启会清空任务。
- 可放置的小任务能跳过暂时放不下的大任务。持续提交小任务时，大任务可能长时间排队。

## Kubernetes 接入设计

[Kubernetes 设计说明](docs/k8s设计说明.md)描述如何将平台任务映射为 Job、声明和分配 GPU、排查 `Pending`、同步任务状态，并在正文中提供 YAML 示例。
