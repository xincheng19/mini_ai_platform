# Mini AI Computing Platform

Mini AI Computing Platform 是一个简化的 GPU 任务管理平台。

用户可以在 Web 页面提交任务、查看 GPU 节点资源用量，并手动完成或取消任务。

调度策略结合 FIFO 和 BestEffort，按照任务提交顺序为可放置的任务选择分配后剩余 GPU 最少的节点。

为避免小任务持续到达导致大任务饿死，队首任务暂时放不下时，调度器从总容量足够的节点中选择总容量最小的一个进行预留，后续任务仍可在其他节点补位。

## 架构与技术选型

### 1. Go 标准库和原生 Web

- **技术栈**：Go 后端服务通过标准库 `net/http` 提供 Web 页面和 API，使用 `embed` 打包 HTML、CSS 和 JavaScript 进应用。
- **选型原因**：项目只有一套操作页面，原生 Web 足以支撑表单、任务列表和 GPU 用量展示，请求解析、错误映射和界面状态由项目代码自己维护。
当前接口少，代码容易定位，将来如果页面和交互明显增多，可选组件化框架实现明显的复用收益。

### 2. MySQL

- **技术栈**：database/sql 加 MySQL 驱动，同时提供持久化、事务和跨副本共用的行锁。
- **选型原因**：MySQL 保存任务状态和队列顺序。多个后端副本在同一事务里先锁定集群协调行，再检查 GPU 余量、调度并提交，避免 GPU 超分和同一任务被重复调度。这个项目只有两张表和几条关键 SQL，显式写出「先锁哪一行、何时读任务、何时提交」成本不高且便于核查并发正确性。

### 3. Docker

- **技术栈**：Docker Compose
- **选型原因**：适合本地开发、面试演示和集成测试。用 compose.yaml 统一 MySQL 镜像、端口、初始化脚本和健康检查，用命名卷保留数据，让不同开发环境能按同样的步骤启动。

### 项目架构
| 模块 | 职责 |
| --- | --- |
| [`main.go`](main.go) 与 [`web/`](web) | 启动服务并提供任务提交、操作和节点概览页面。 |
| [`internal/httpapi/`](internal/httpapi) | 定义 JSON 接口，解析输入并把业务错误映射为 HTTP 响应。 |
| [`model.go`](internal/platform/model.go) | 定义任务状态、节点容量、资源快照和业务错误。 |
| [`service.go`](internal/platform/service.go) | 校验任务输入并处理 `QUEUED`、`RUNNING`、`COMPLETED` 和 `CANCELED` 之间的状态转换。 |
| [`mysql.go`](internal/platform/mysql.go) | 按入队序号读取活跃任务，在一次事务中提交任务变更和补位结果。 |
| [`scheduler.go`](internal/platform/scheduler.go) | 按提交顺序调度，为受阻的队首任务预留一个节点，并用 Best Fit 放置可运行任务。 |


提交、完成和取消都在 MySQL 事务中先锁定 `scheduler_lock` 的集群记录，再按入队序号读取 `QUEUED` 和 `RUNNING` 任务，并保存调度结果。完成或取消的目标不在活跃任务中时，按任务 ID 补查目标记录。概览查询返回完整任务历史，并汇总 `RUNNING` 任务的 GPU 用量。服务重启后继续使用已保存的任务状态和入队顺序。

## HTTP API

| 接口 | 请求体 | 成功响应 |
| --- | --- | --- |
| `POST /api/tasks/submit` | `{"name":"train-a","gpuCount":4}` | `201` 和任务记录，含排队状态 |
| `GET /api/overview` | 无 | `200` 和任务、节点的联合快照 |
| `POST /api/tasks/complete` | `{"id":"任务 ID"}` | `200` 和任务记录 |
| `POST /api/tasks/cancel` | `{"id":"任务 ID"}` | `200` 和任务记录 |

重放已成功的完成或取消请求会返回已有的终态记录。非法输入、任务不存在和状态冲突分别返回 `400`、`404` 和 `409`，错误体包含 `error.code` 和 `error.message`。


## 本地运行方法

### 初始化 MySQL

安装 Docker 和 Docker Compose 后，在仓库根目录创建本地配置并首次启动 MySQL 8.4

```sh
cp .env.example .env
# 默认配置密码 123456，端口号 3306
docker compose up -d --wait mysql
docker compose ps mysql
```

MySQL 默认通过 `127.0.0.1:3306` 访问，数据库和应用用户名均为 `mini_ai_platform`，连接密码默认为 123456。首次启动需要拉取 MySQL 镜像。

首次启动时，[初始化 SQL](db/init.sql) 创建任务表和调度锁表，并插入 `id = 1` 的集群锁记录。任务表用 `queue_seq` 记录入队顺序，任务 ID 保持唯一。可输入应用用户的密码检查初始化结果。

```sh
docker compose exec mysql mysql --user=mini_ai_platform --password \
  --database=mini_ai_platform --execute='SHOW TABLES; SELECT id FROM scheduler_lock;'
```

`mysql-data` 命名卷保存数据库文件。执行 `docker compose down` 停止服务后，使用 `docker compose up -d --wait mysql` 启动时会继续使用原数据卷。

### 启动 Go 服务

安装 Go 1.25 或更高版本，再从仓库根目录启动。下面的 DSN 使用 `.env.example` 的示例值。修改了 `MYSQL_PASSWORD` 或 `MYSQL_PORT` 时，需同步调整 DSN。

```sh
export MINI_AI_MYSQL_DSN='mini_ai_platform:123456@tcp(127.0.0.1:3306)/mini_ai_platform'
go run .
```

打开 [GPU 任务管理平台](http://127.0.0.1:8080/)。如果默认端口被占用，可执行 `go run . -addr 127.0.0.1:8081`，然后访问 [备用端口](http://127.0.0.1:8081/)。

### 操作示例

1. 提交任务

![img.png](docs/submit.png)

2. 手动完成或取消任务

![img.png](docs/complete_or_cancel.png)

## 测试方法

在仓库根目录运行调度与 HTTP 接口测试。使用 `-race` 需启用 CGO，非 macOS 平台还需安装 C 编译器。

```sh
go test -v ./...
go test -v -race ./...
```

详细输出会展示任务状态、节点 GPU 用量和 HTTP 状态码。测试覆盖节点放置、单节点预留与释放、排队与自动补位、重复完成或取消、非法申请、未知任务，以及 50 个并发提交和终态竞争。加上 `-count=1` 会强制重新执行测试。

### MySQL 集成测试

设置 `MINI_AI_TEST_MYSQL_DSN` 启用数据库集成测试。以下两个测试命令使用 `.env.example` 的管理员密码和端口，修改了 `MYSQL_ROOT_PASSWORD` 或 `MYSQL_PORT` 时，需同步调整测试 DSN。测试使用独立的临时数据库，验证重连恢复、事务回滚、活跃任务查询及终态重放，以及 50 个单卡任务并发提交。并发用例输出每次请求的返回顺序、数据库入队顺序、任务状态和事务耗时。事务耗时包含获取连接、等待行锁和提交，日志同时给出整批耗时、事务耗时中位数和 P95。预期 6 个运行、44 个排队。

并发用例随后从当前运行的任务中随机选择一个并手动完成。测试逐次核对补位和 GPU 用量，记录完成位次和事务耗时，最终确认 50 个任务均为 `COMPLETED`，两个节点的 GPU 全部释放。

```sh
MINI_AI_TEST_MYSQL_DSN='root:123456@tcp(127.0.0.1:3306)/' \
  go test -v -race -count=1 -run '^TestMySQL(TransactionsAndRecovery|ConcurrentSubmissions|SchedulingReadsActiveTasks)$' ./internal/platform
```

### 多副本调度测试

手动演示时，在两个终端设置相同的 `MINI_AI_MYSQL_DSN`，分别运行 `go run . -addr 127.0.0.1:8080` 和 `go run . -addr 127.0.0.1:8081`。两个后端通过同一个 MySQL 数据库处理任务。

自动化测试为每个场景创建独立的测试数据库，并启动两个监听随机本地端口的后端进程。测试分别验证两个 4 卡任务争用同一个节点、50 个单卡任务并发时恰有 6 个运行，以及两个副本同时完成和取消同一个任务时只有一项操作成功。两个副本在操作结束后应返回相同的概览。

```sh
MINI_AI_TEST_MYSQL_DSN='root:123456@tcp(127.0.0.1:3306)/' \
  go test -v -race -count=1 -run '^TestMySQLMultiReplicaScheduling$' .
```

### 完整重启验收

启动本机 Docker，使用 Docker Compose 2.24.4 或更高版本，在仓库根目录运行以下命令。测试使用独立的 Compose 项目、命名卷和随机本地端口。

```sh
MINI_AI_TEST_COMPOSE=1 go test -v -race -count=1 -run '^TestComposeReplicaRestartRecovery$' .
```

测试通过两个后端依次提交 4、2、1、4 卡任务，停止两个后端后保留数据卷重建 MySQL。重新启动两个后端，核对任务 ID、状态、时间戳、节点绑定、队列顺序和 GPU 用量。随后由第二个后端完成原运行中的 4 卡任务，确认原 1 卡等待任务补位、后提交的 4 卡任务继续排队，再从第一个后端重放完成请求并核对状态与资源用量。

## Kubernetes 接入设计

[Kubernetes 设计说明](docs/k8s设计说明.md)描述如何将平台任务映射为 Job、声明和分配 GPU、排查 `Pending`、同步任务状态，并在正文中提供 YAML 示例。

## AI 使用说明

AI 协助的工作、方案调整和核心功能验证见 [AI 使用说明](<docs/AI 使用说明.md>)。

## 已知限制

### 1. 调度策略预留牺牲部分即时利用率

队首大任务受阻时，预留节点上已经空出的 GPU 会留给它，可能暂时闲置。大任务何时启动，仍取决于已有任务何时释放足够资源。

后续可通过延迟预留、按预计结束时间补位、优先级抢占等策略实现更高的资源利用率

### 2. 同一集群的调度写入串行

提交、完成和取消共用一条数据库行锁。增加后端副本后，这些写操作仍需排队。事务持锁期间读取全部活跃任务，等待队列越长，读取和调度可能越耗时。

后续可采用异步入队、批量调度策略分摊查询和拿锁成本

### 3. 提交接口允许产生重复任务

同一个提交请求因超时而被重发时，每次受理都会生成新任务 ID。完成和取消的同类重放会返回原终态，因此这两类操作可以安全重试。

后续可通过同一任务设置幂等键来保证幂等性
