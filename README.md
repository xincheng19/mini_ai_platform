# Mini AI Computing Platform

Mini AI Computing Platform 是一个简化的 GPU 任务管理平台。项目使用两个模拟节点，`node-a` 有 4 张 GPU，`node-b` 有 2 张 GPU。每个任务的 GPU 需求须由同一节点满足。

用户可以在 Web 页面提交任务、查询节点用量，并手动完成或取消任务。任务状态包括 `QUEUED`、`RUNNING`、`COMPLETED` 和 `CANCELED`。

## 架构

Go 进程同时提供 [Web 页面](web)、[HTTP API](internal/httpapi) 和 [调度核心](internal/platform)。页面从概览接口读取同一时点的任务和节点用量，HTTP 层负责 JSON 解析和错误映射，调度核心负责资源和状态规则。

| 文件 | 职责 |
| --- | --- |
| [`model.go`](internal/platform/model.go) | 定义任务状态、节点容量、资源快照和业务错误。 |
| [`service.go`](internal/platform/service.go) | 维护内存任务状态，处理提交、完成、取消和查询。 |
| [`scheduler.go`](internal/platform/scheduler.go) | 按提交顺序扫描等待任务，并用 Best Fit 选择节点。 |

调度会跳过当前放不下的任务。对能放下的任务，选择分配后剩余 GPU 最少的节点，余量相同时按节点 ID 选择。节点用量由 `RUNNING` 任务汇总。任务首次完成或取消时，状态变更和等待任务补位在同一个临界区内执行。重复完成或取消返回原终态记录。

| 接口 | 请求体 | 成功响应 |
| --- | --- | --- |
| `POST /api/tasks/submit` | `{"name":"train-a","gpuCount":4}` | `201` 和任务记录，含排队状态 |
| `GET /api/overview` | 无 | `200` 和任务、节点的联合快照 |
| `POST /api/tasks/complete` | `{"id":"任务 ID"}` | `200` 和任务记录 |
| `POST /api/tasks/cancel` | `{"id":"任务 ID"}` | `200` 和任务记录 |

## 技术选型

- **Go 1.25，标准库。** 使用 `net/http` 提供 API 和页面，`embed` 将页面资源打包进程序。
- **原生 Web。** 页面使用 HTML、CSS 和 JavaScript，同源请求 JSON API。
- **单进程内存存储。** 任务记录是节点占用和等待队列的依据。服务重启会清空当前状态。
- **模拟 GPU 资源。** 开发与测试使用固定节点容量和手动任务操作，无需实际 GPU 或 Kubernetes 集群。

## 运行方法

在仓库根目录执行 `go run .`，然后打开 [GPU 任务调度](http://127.0.0.1:8080/)。如果端口已被占用，可以用 `go run . -addr 127.0.0.1:8081` 指定地址。

## 测试方法

在仓库根目录运行调度与 HTTP 接口测试。

```sh
go test -v ./...
go test -v -race ./...
```

测试覆盖节点放置、排队与自动补位、重复完成或取消、非法申请、未知任务，以及并发提交和终态竞争。

### 浏览器验收

浏览器验收时，依次提交 4 卡、2 卡和 1 卡任务。前两项分别在 `node-a` 和 `node-b` 运行，第三项等待。完成第一项，确认第三项自动转为运行，`node-a` 已分配 1 张 GPU。
