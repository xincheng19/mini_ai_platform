# Mini AI Computing Platform

Mini AI Computing Platform 是一个简化的 GPU 任务管理平台。项目使用两个模拟节点，`node-a` 有 4 张 GPU，`node-b` 有 2 张 GPU。每个任务的 GPU 需求须由同一节点满足。

当前已实现任务提交、排队、节点分配、手动完成和取消，以及任务与节点资源的查询。任务状态包括 `QUEUED`、`RUNNING`、`COMPLETED` 和 `CANCELED`。

## 架构

调度核心位于 [`internal/platform`](internal/platform)，按文件区分模型、任务服务和调度策略。

| 文件 | 职责 |
| --- | --- |
| [`model.go`](internal/platform/model.go) | 定义任务状态、节点容量、资源快照和业务错误。 |
| [`service.go`](internal/platform/service.go) | 维护内存任务状态，处理提交、完成、取消和查询。 |
| [`scheduler.go`](internal/platform/scheduler.go) | 按提交顺序扫描等待任务，并用 Best Fit 选择节点。 |

调度会跳过当前放不下的任务。对能放下的任务，选择分配后剩余 GPU 最少的节点，余量相同时按节点 ID 选择。节点用量由 `RUNNING` 任务汇总。任务首次完成或取消时，状态变更和等待任务补位在同一个临界区内执行。重复完成或取消返回原终态记录。

## 技术选型

- **Go 1.25，标准库。** 调度核心使用 `sync.Mutex` 保护状态和分配，测试使用 `testing`。
- **单进程内存存储。** 任务记录是节点占用和等待队列的依据。服务重启会清空当前状态。
- **模拟 GPU 资源。** 开发与测试使用固定节点容量和手动任务操作，无需实际 GPU 或 Kubernetes 集群。

## 运行方法

## 测试方法

在仓库根目录执行以下命令，运行调度核心的单元测试和竞态检测。

```sh
go test ./internal/platform
go test -race ./internal/platform
```

测试覆盖 4 卡和 2 卡任务占满节点后 1 卡任务排队、资源释放后自动补位、单节点分配约束、重复完成或取消、非法申请与未知任务，以及并发提交和终态竞争。
