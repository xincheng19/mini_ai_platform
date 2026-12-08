# Mini AI Computing Platform

Mini AI Computing Platform 是一个用于演示任务排队、GPU 分配和资源释放的轻量平台。模拟集群包含 4 卡的 `node-a` 和 2 卡的 `node-b`，每个任务的 GPU 需求由同一节点满足。

用户可以在 Web 页面提交任务、查看 GPU 用量，并手动完成或取消任务。节点卡片列出运行中的任务。页面每 5 秒刷新一次，也支持手动刷新。

## 本地运行

### 初始化 MySQL

安装 Docker 和 Docker Compose 后，在仓库根目录创建本地配置并首次启动 MySQL 8.4。

```sh
cp .env.example .env
docker compose up -d --wait mysql
docker compose ps mysql
```

MySQL 监听 `127.0.0.1:3306`，数据库和应用用户名均为 `mini_ai_platform`，连接密码为 `.env` 中的 `MYSQL_PASSWORD`。

空数据卷首次启动时，[初始化 SQL](db/init.sql) 创建任务表和调度锁表，并插入 `id = 1` 的集群锁记录。任务表用 `queue_seq` 记录入队顺序，任务 ID 保持唯一。可输入应用用户的密码检查初始化结果。

```sh
docker compose exec mysql mysql --user=mini_ai_platform --password \
  --database=mini_ai_platform --execute='SHOW TABLES; SELECT id FROM scheduler_lock;'
```

`mysql-data` 命名卷保存数据库文件。执行 `docker compose down` 停止服务后，使用 `docker compose up -d --wait mysql` 启动时会继续使用原数据卷。

### 启动 Go 服务

安装 Go 1.25 或更高版本。将下面的 `PASSWORD` 替换为 `.env` 中的 `MYSQL_PASSWORD`，再从仓库根目录启动。

```sh
export MINI_AI_MYSQL_DSN='mini_ai_platform:123456@tcp(127.0.0.1:3306)/mini_ai_platform'
go run .
```

打开 [GPU 任务管理平台](http://127.0.0.1:8080/)。如果默认端口被占用，可执行 `go run . -addr 127.0.0.1:8081`，然后访问 [备用端口](http://127.0.0.1:8081/)。

## 架构与技术选型

Go 服务通过标准库 `net/http` 提供页面和 API，使用 `embed` 打包 HTML、CSS 和 JavaScript，并通过 `database/sql` 和 MySQL 驱动持久化任务。页面通过概览接口读取同一时点的任务和节点用量。

| 模块 | 职责 |
| --- | --- |
| [`main.go`](main.go) 与 [`web/`](web) | 启动服务并提供任务提交、操作和节点概览页面。 |
| [`internal/httpapi/`](internal/httpapi) | 定义 JSON 接口，解析输入并把业务错误映射为 HTTP 响应。 |
| [`model.go`](internal/platform/model.go) | 定义任务状态、节点容量、资源快照和业务错误。 |
| [`service.go`](internal/platform/service.go) | 校验任务输入并处理 `QUEUED`、`RUNNING`、`COMPLETED` 和 `CANCELED` 之间的状态转换。 |
| [`mysql.go`](internal/platform/mysql.go) | 按入队序号读取任务，在一次事务中提交任务变更和补位结果。 |
| [`scheduler.go`](internal/platform/scheduler.go) | 按提交顺序调度，为受阻的队首任务预留一个节点，并用 Best Fit 放置可运行任务。 |

调度为可放置的任务选择分配后剩余 GPU 最少的节点。队首任务暂时放不下时，调度器从总容量足够的节点中选择总容量最小的一个进行预留，后续任务仍可在其他节点补位。队首任务一旦获得足够 GPU 就会启动，也可以使用先释放出足够资源的其他节点。启动或取消队首任务后，调度器按新的队首重新判断是否需要预留。选节点时如遇并列，按节点定义顺序选择。

提交、完成和取消都在 MySQL 事务中先锁定 `scheduler_lock` 的集群记录，再读取任务、调度和保存变更。概览从一次任务查询汇总 `RUNNING` 任务的 GPU 用量。服务重启后继续使用已保存的任务状态和入队顺序。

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

详细输出会展示任务状态、节点 GPU 用量和 HTTP 状态码。测试覆盖节点放置、单节点预留与释放、排队与自动补位、重复完成或取消、非法申请、未知任务，以及 50 个并发提交和终态竞争。加上 `-count=1` 会强制重新执行测试。

### MySQL 集成测试

提供具备建库、删库和创建触发器权限的测试连接。测试使用独立的临时数据库，验证重连恢复、事务回滚和 50 个单卡任务并发提交。并发用例输出每次请求的返回顺序、数据库入队顺序、任务状态和事务耗时。事务耗时包含获取连接、等待行锁和提交，日志同时给出整批耗时、事务耗时中位数和 P95。预期 6 个运行、44 个排队。

并发用例随后从当前运行的任务中随机选择一个并手动完成。测试逐次核对补位和 GPU 用量，记录完成位次和事务耗时，最终确认 50 个任务均为 `COMPLETED`，两个节点的 GPU 全部释放。

```sh
MINI_AI_TEST_MYSQL_DSN='root:123456@tcp(127.0.0.1:3306)/' \
  go test -v -race -count=1 -run '^TestMySQL(TransactionsAndRecovery|ConcurrentSubmissions)$' ./internal/platform
```

### 双副本调度验收

手动演示时，在两个终端设置相同的 `MINI_AI_MYSQL_DSN`，分别运行 `go run . -addr 127.0.0.1:8080` 和 `go run . -addr 127.0.0.1:8081`。两个后端通过同一个 MySQL 数据库处理任务。

自动化测试为每个场景创建独立的测试数据库，并启动两个监听随机本地端口的后端进程。测试分别验证两个 4 卡任务争用同一个节点、50 个单卡任务并发时恰有 6 个运行，以及两个副本同时完成和取消同一个任务时只有一项操作成功。两个副本在操作结束后应返回相同的概览。运行前将 `PASSWORD` 替换为测试数据库管理员的密码。

```sh
MINI_AI_TEST_MYSQL_DSN='root:123456@tcp(127.0.0.1:3306)/' \
  go test -v -race -count=1 -run '^TestMySQLMultiReplicaScheduling$' .
```

### 完整重启验收

启动本机 Docker，使用 Docker Compose 2.24.4 或更高版本，在仓库根目录运行以下命令。测试使用独立的 Compose 项目、命名卷和随机本地端口。[Compose 配置覆盖](https://docs.docker.com/reference/compose-file/merge/#replace-value)

```sh
MINI_AI_TEST_COMPOSE=1 go test -v -race -count=1 -run '^TestComposeReplicaRestartRecovery$' .
```

测试通过两个后端依次提交 4、2、1、4 卡任务，停止两个后端后保留数据卷重建 MySQL。重新启动两个后端，核对任务 ID、状态、时间戳、节点绑定、队列顺序和 GPU 用量。随后由第二个后端完成原运行中的 4 卡任务，确认原 1 卡等待任务补位、后提交的 4 卡任务继续排队，再从第一个后端重放完成请求并核对状态与资源用量。

### 浏览器验收

浏览器验收时，依次提交 4 卡、2 卡和 1 卡任务。前两项分别在 `node-a` 和 `node-b` 运行，第三项等待。完成第一项，确认第三项自动转为运行，`node-a` 已分配 1 张 GPU。

## 当前限制

- 本地版本以固定节点和手动完成操作模拟 GPU 执行，使用 Go 工具链完成本地启动和验证。
- 预留期间，预留节点的部分 GPU 可能暂时闲置。队首任务仍需等待足够 GPU 释放。

## Kubernetes 接入设计

[Kubernetes 设计说明](docs/k8s设计说明.md)描述如何将平台任务映射为 Job、声明和分配 GPU、排查 `Pending`、同步任务状态，并在正文中提供 YAML 示例。
