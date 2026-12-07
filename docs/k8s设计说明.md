# Kubernetes 设计说明

当前版本使用两台模拟节点调度 GPU 任务。接入真实集群时，平台将每次计算任务转换为一个 Kubernetes Job，通过 List/Watch 同步 Job 和 Pod 的状态。以下流程和 YAML 描述真实集群的接入方案

![GPU 任务从提交、节点绑定到状态回传的流程图](img.png)

## 任务转换为 Job 和 Pod

### 1. 提交 GPU 计算任务

1. 用户通过 `POST /api/tasks/submit` 提交 `name` 和 `gpuCount`
2. 平台校验请求，生成任务 ID，并用 `gpu-task-` 加小写任务 ID 作为确定的 Job 名称
3. 平台用已配置的计算模板构造 `batch/v1` Job。任务名称用于页面展示，镜像和命令来自模板。Job 及其 Pod 模板都带有 `mini-ai-platform/task-id` 标签，GPU 数写入计算容器的 `resources.limits["nvidia.com/gpu"]`

### 2. 创建 Job 对象

平台调用 `POST /apis/batch/v1/namespaces/{namespace}/jobs`。创建成功后，保存任务 ID 对应的命名空间、Job 名称和 UID

若创建响应超时或返回 `AlreadyExists`，按确定的名称读取对象，核对任务标签和已记录的 UID，再决定关联或重试

### 3. Job Controller 创建 Pod

1. Job Controller 根据 `spec.template` 创建所需的 Pod，并在 `metadata.ownerReferences` 中写入所属 Job 的 UID。
2. API Server 保存 Pod，随后由 Kubernetes Scheduler 处理待调度的 Pod

## YAML 示例

以下 Job 对应任务 ID `example`，申请一张 GPU，并运行 NVIDIA CUDA 向量加法示例
### Job

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: gpu-task-example
  labels:
    app.kubernetes.io/name: mini-ai-platform
    mini-ai-platform/task-id: example
spec:
  parallelism: 1
  completions: 1
  backoffLimit: 0
  activeDeadlineSeconds: 600
  template:
    metadata:
      labels:
        app.kubernetes.io/name: mini-ai-platform
        mini-ai-platform/task-id: example
    spec:
      restartPolicy: Never
      containers:
        - name: vector-add
          image: nvcr.io/nvidia/k8s/cuda-sample:vectoradd-cuda12.5.0
          imagePullPolicy: IfNotPresent
          resources:
            requests:
              cpu: "1"
              memory: "1Gi"
            limits:
              cpu: "1"
              memory: "1Gi"
              nvidia.com/gpu: 1
```

| 字段 | 说明 |
| --- | --- |
| `parallelism` 和 `completions` | 分别表示目标并行 Pod 数和所需成功完成的 Pod 数 |
| `backoffLimit` | 示例设为 `0`，Pod 执行失败后 Job 不再创建 Pod 重试 |
| `activeDeadlineSeconds` | 从 Job 的 `status.startTime` 起计时，等待调度和镜像拉取也计入 600 秒。达到时限时，Job 终止活动 Pod，并以 `DeadlineExceeded` 报告失败 |

### Pod

Job Controller 实际创建的 Pod 以 `spec.template` 为基础，并带有生成的名称和指向 Job 的所有者引用

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: gpu-pod-example
spec:
  restartPolicy: Never
  containers:
    - name: vector-add
      image: nvcr.io/nvidia/k8s/cuda-sample:vectoradd-cuda12.5.0
      imagePullPolicy: IfNotPresent
      resources:
        requests:
          cpu: "1"
          memory: "1Gi"
        limits:
          cpu: "1"
          memory: "1Gi"
          nvidia.com/gpu: 1
```

| 字段 | 作用                                                   |
| --- |------------------------------------------------------|
| `restartPolicy: Never` | 容器退出后，kubelet 不在同一个 Pod 中重启它                         |
| `image` 和 `imagePullPolicy` | 使用指定版本的镜像和镜像默认入口，`IfNotPresent` 表示节点没有该镜像时才拉取        |
| `resources.requests` 中的 `cpu` 和 `memory` | Kubernetes Scheduler 据此判断节点资源能否满足请求                  |
| `resources.limits` 中的 `cpu` 和 `memory` | 限制容器使用的 CPU 和主机内存。CPU 超出限额时会被限流，内存超限可能触发 `OOMKilled` |
| `resources.limits["nvidia.com/gpu"]` | 声明 NVIDIA GPU 数量，具体的请求与分配规则见下节                       |

### 目标集群配置

根据实际集群配置，这些字段可写入 Job 的 `spec.template.spec`：

- `tolerations` 匹配目标节点的污点。污点（taints）设置在节点上，容忍设置在 Pod 上
- `runtimeClassName` 引用目标集群已有的 RuntimeClass，用于显式选择容器运行时配置
- `nodeSelector` 使用节点池已有的标签，将 Pod 调度范围限制到指定节点池
- `imagePullSecrets` 引用目标命名空间中的镜像拉取 Secret，用于访问需要认证的镜像仓库

## GPU 的声明与分配

### 资源声明

GPU 节点需要兼容的驱动、容器运行环境和 NVIDIA Device Plugin。插件向本机 kubelet 注册扩展资源 `nvidia.com/gpu`，并通过 `ListAndWatch` 上报设备及健康状态

kubelet 向 API Server 更新节点的 `status.capacity` 和 `status.allocatable`

容器的 GPU 数量用整数声明。仅写 GPU `limits` 时，Kubernetes 将同一数值用作 `requests`。同时写两处时，两值必须相等，GPU `requests` 也必须有对应的 `limits`

### 4. Kubernetes Scheduler 选择节点并提交绑定

1. Kubernetes Scheduler 根据 Pod 的 GPU、CPU、内存请求及节点约束过滤候选节点，再打分并选定一台节点
2. Scheduler 向 API Server 提交绑定，API Server 把选中的节点记录到 Pod 的 `spec.nodeName`。整个 Pod 的 GPU 请求由同一台节点满足

### 5. kubelet 启动已绑定的 Pod

目标节点的 kubelet 观察到绑定给本机的 Pod 后，在创建计算容器时调用设备插件的 `Allocate`。插件返回设备访问配置，由 kubelet 交给容器运行时

### 6. kubelet 上报 Pod 和节点状态

kubelet 上报 Pod 状态，平台可从 Pod 的 `status.containerStatuses[].state` 读取计算容器的状态

### 7. Job Controller 更新 Job 状态

Job Controller 汇总关联 Pod 的执行结果，更新 Job 的完成或失败条件

## Pod Pending 排查

Pod 的 `Pending` 阶段包含等待调度和已绑定后等待容器启动

先确认命名空间和 Job 名称，找到关联 Pod 后，检查 `spec.nodeName`、`PodScheduled` 条件和事件

### 相关命令
```sh
kubectl -n "$ns" describe job "$job" # 查看指定 ns 下的 Job 详情
kubectl -n "$ns" get pods -l "mini-ai-platform/task-id=$task_id" -o wide # 按平台任务 ID 查询关联 Pod
kubectl -n "$ns" describe pod "$pod" # 查看具体 Pod 的调度和容器启动详情
```
### 问题定位
| 观察结果 | 下一步排查方向 |
| --- | --- |
| Job 存在，尚未创建 Pod | 检查 Job 是否暂停及是否有 `FailedCreate` 事件，按事件核对命名空间配额、准入策略或 Pod 模板 |
| Pod 未绑定，出现 `FailedScheduling` | 若报 `Insufficient nvidia.com/gpu`，用 `kubectl describe node "$node"` 查看候选节点的 `Allocatable` 和 `Allocated resources`，确认单节点余量。节点未报告 GPU 时，检查驱动及设备插件注册。若事件指向其他原因，再核对节点选择、亲和性、污点及其他资源 |
| Pod 已绑定，计算容器仍在等待 | 根据 Pod 事件和容器 `state.waiting` 的原因排查镜像拉取、卷挂载、Pod 沙箱创建或设备分配 |

以上步骤先定位阶段，再根据事件检查对应组件

## 平台获取任务运行状态

### 8. 使用 List/Watch 同步状态

1. **初始化缓存：** 在目标命名空间内分别 List Job 和 Pod。用每个 List 响应的 `metadata.resourceVersion` 启动对应的 Watch
2. **确认归属：** 任务标签用于筛选对象。通过 Pod 的 `metadata.ownerReferences` 中的 Job UID 确认其归属。同名重建的 Job 有不同的 UID
3. **根据缓存重算状态：** 使用 SharedInformer 同步两类对象。首次缓存完成后，结合最新的 Job 和关联 Pod 计算任务状态。重复事件触发同样的状态计算
4. **恢复连接：** Watch 断开后，从该类对象最后收到的版本继续。如果服务端返回 `410 Gone`，重新 List 对应资源，重建缓存和 Watch

| Kubernetes 观察结果 | 平台状态                              |
| --- |-----------------------------------|
| Job 已受理，计算容器尚未运行 | `QUEUED`，按 Pod 是否绑定区分“等待调度”和“已绑定待启动” |
| Job 尚未进入终态，Pod 的 `status.containerStatuses` 中计算容器的 `state.running` 已设置 | `RUNNING`，展示 Pod 的绑定节点            |
| Job 条件 `Complete=True` | `COMPLETED`                       |
| Job 条件 `Failed=True` | 接入真实集群时使用 `FAILED`，并记录失败原因        |
| 平台已接受取消，且关联 Pod 已停止 | `CANCELED`                       |

### 注意
- 容器退出后，以 Job 的完成或失败条件确认执行结果，并保留已确认的终态
- 取消时先记录请求，再以 Job UID 为删除前置条件发起前台级联删除
- 清理期间展示“取消中”，确认关联 Pod 停止后再标记取消成功
- node 失联或发生强制删除时，需要核实工作负载是否退出

## 模拟调度器与 Kubernetes Scheduler 的职责

| 角色 | 职责 |
| --- | --- |
| 当前模拟调度器 | 按任务提交顺序扫描等待队列，跳过当前放不下的任务，使用 Best Fit 选择模拟节点，在任务完成或取消后补位 |
| Kubernetes Scheduler | 根据 Pod 的资源请求和节点约束选择节点，并提交绑定 |
| kubelet 和设备插件 | 在绑定节点上完成 GPU 设备分配与容器启动 |
