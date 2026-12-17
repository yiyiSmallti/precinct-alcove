# 调度器接入

同一个 Alcove 进程的生产者和消费者通过 `a.Scheduler()` 共用实例。只有宿主调用 `Close`。独立测试用 `sched.Open(filepath.Join(t.TempDir(), "tasks.log"), sched.Options{})`。同一路径拒绝第二个写进程，命令行和远端通过宿主订阅。

## 提交和派发

- 为业务选择独立的 `Kind`，例如 `mail`。宿主只派发 `alcove.prompt` 和 `alcove.card`。新消费者只领取自身类型。
- `Submit(key, Spec{ID: id, Kind: kind, DependsOn: ids})` 创建逻辑任务。任务 ID 和每个写请求的 key 都要带来源前缀。重传同一操作复用 key，新的操作换 key。一个任务可有多次运行，每次运行只有一份派发租约。
- 成功操作的回执与状态同步落盘。同键同参返回原快照，同键异参返回 `ErrConflict`。校验失败没有副作用，可以稍后重试。重放领取回执不代表再次执行，先核对 `CheckLease`，接收端按业务 ID 去重。外部调用与本地日志之间只能承诺至少一次投递。
- 已知的依赖最好在提交时一次写入。也可以在首次领取前用 `AddDependency(key, dependent, prerequisite)` 加边。失败、取消、转人工的前置任务都会阻塞后续任务。父子关系不隐含依赖。需要人作决定时，可先创建单独的门控任务，在得到答复时领取并结算它。
- 按 `Ready()` 顺序找到自己的任务，调用 `Claim(key, id, worker)`。并发竞争后遇到 `ErrNotReady` 或 `ErrState` 应刷新集合。每次成功领取后重新排序。每个工作区或 Bot 轮转，同一非空 `Folder` 始终串行。优先级限制在 −10 至 10，每等一分钟加一点。
- `Payload`、回执和结果留在本地追加日志中，勿传凭证或敏感的模型返回值。事件只带元数据。日志保留历史以便跨重启重放回执。

## 租约和恢复

保存领取响应的 `task.Active().Lease`，每个后续变更都带原租约。默认租期 1 分钟，建议每 30 秒调用 `Heartbeat(key, id, lease, tokenDelta)`。用量按增量计，同一条用量回报应使用同一 key。返回 `Human` 时宿主应立即停止执行者。选定不同设备或执行者时用 `Place` 复核并发。

`Finish(key, id, lease, sched.Success, result)` 结算成功。临时错误、失联和超时分别使用 `Transient`、`Lost`、`Timeout`，初始退避 1 秒，第二次 2 秒，第三次转 `Human`。确定不可重试用 `Permanent`。用户主动取消用 `Cancel(key, id)`，并调用具体执行器的停止接口。

每个消费者定期扫描自己的 `RunningTasks(kind)` 并调用 `Reap(key, id, lease)`。尚未过期返回 `ErrNotReady`，旧租约返回 `ErrLease`。恢复后仍在租期内的派发保持占位，先向原执行者对账。只有确认旧任务结束，才能重新执行有外部副作用的工作。

先调用 `Subscribe(buffer)` 再读取 `List(kind)` 和 `Queue()`。事件通知后刷新快照。通道关闭可能因消费太慢，宿主仍在运行时重新订阅。到达退避时间或跨日不会写日志，消费者还需定时刷新就绪集合。
