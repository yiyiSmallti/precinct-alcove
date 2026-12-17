# 调度器接入

同一个 Alcove 进程的生产者和消费者通过 `a.Scheduler()` 共用实例。只有宿主调用 `Close`。独立测试用 `sched.Open(filepath.Join(t.TempDir(), "tasks.log"), sched.Options{})`。同一路径拒绝第二个写进程（锁在旁边的 `.lock` 文件上）。别的进程用 `sched.View` 只读打开，反复调 `Refresh` 取新事件，`alcove --queue --follow` 就是这样做的。

## 提交和派发

- 为业务选择独立的 `Kind`，例如 `mail`。宿主只派发 `alcove.prompt` 和 `alcove.card`。新消费者只领取自身类型。
- `Submit(key, Spec{ID: id, Kind: kind, DependsOn: ids})` 创建逻辑任务。任务 ID 和每个写请求的 key 都要带来源前缀。重传同一操作复用 key，新的操作换 key。一个任务可有多次运行，每次运行只有一份派发租约。
- 成功操作的回执与状态同步落盘。同键同参返回原快照，同键异参返回 `ErrConflict`。校验失败没有副作用，可以稍后重试。重放领取回执不代表再次执行，先核对 `CheckLease`，接收端按业务 ID 去重。外部调用与本地日志之间只能承诺至少一次投递。
- 已知的依赖最好在提交时一次写入。也可以在首次领取前用 `AddDependency(key, dependent, prerequisite)` 加边。失败、取消、转人工的前置任务都会阻塞后续任务。还没开始的任务可以用 `RemoveDependency(key, dependent, prerequisite)` 去掉一条边，前置任务失败了也能去掉；去掉后满足条件就会进入就绪集合。父子关系不隐含依赖。需要人作决定时，可先创建单独的门控任务，在得到答复时结算它（见「只是记录的任务」）。
- 按 `Ready()` 顺序找到自己的任务，调用 `Claim(key, id, worker)`。并发竞争后遇到 `ErrNotReady` 或 `ErrState` 应刷新集合。每次成功领取后重新排序。每个工作区或 Bot 轮转，同一非空 `Folder` 始终串行。优先级限制在 −10 至 10，每等一分钟加一点。
- `Payload`、回执和结果留在本地追加日志中，勿传凭证或敏感的模型返回值。事件只带元数据。日志超过 4 MB 时压缩：丢掉结束超过 30 天的任务（`Options.Retain`）、纯续租和被覆盖的并发设置，连同它们的回执；未结束的、等人处理的以及它们依赖的任务一直保留。

## 只是记录的任务

邮件、决策门、任务图的节点是别人可以依赖的事实，本身不是活。提交时设 `Record: true`：不占并发名额，不出现在 `Queue()`，不能 `Claim`。用 `Settle(key, id, by, failure, result)` 一步结算，成功要求自己的前置都已完成；`Permanent` 和 `Stopped` 会继续挡住依赖它的任务。编排（`internal/app/orchestration.go`）的运行、任务、决策门和信件都是这样存的，真正跑的执行者才是 `alcove.worker`。

## 租约和恢复

保存领取响应的 `task.Active().Lease`，每个后续变更都带原租约。默认租期 1 分钟，建议每 30 秒调用 `Heartbeat(key, id, lease, tokenDelta)`。用量按增量计，同一条用量回报应使用同一 key。返回 `Human` 时宿主应立即停止执行者。选定不同设备或执行者时用 `Place`，只复核变了的那一项。

选定的设备或执行者已满时 `Place` 返回 `ErrNotReady`，占用不变。要排队等位置就调 `Await(key, id, lease, device, executor)`：任务让出名额、停住计时，带着 `Want` 出现在 `Queue()` 里（不在 `Ready()` 里），和新任务一起排先后；原因变空后由宿主用 `Want` 里的值调 `Place`。两个值都传空表示不等了，留在原处继续。`alcove.card` 的这一步由宿主派发器做。

向外发出不可撤回的动作前先调 `MarkSent`。重启后没有这个标记的运行可以直接重来，有标记的要先对账。等人回答或设备离线时调 `Park(key, id, lease, true)`：不占并发、租约不过期、计时暂停，文件夹互斥仍然保留；恢复时再传 `false`。

`Finish(key, id, lease, sched.Success, result)` 结算成功。临时错误、失联和超时分别使用 `Transient`、`Lost`、`Timeout`，初始退避 1 秒，第二次 2 秒，第三次转 `Human`。宿主自己中断的用 `Interrupted`，会重试但不计入三次，总共最多 10 次运行。`Spec.Timeout` 限制单次运行，超时重试（`Limits.Timeout` 只是供生产者取用的默认值，宿主把它填给 `alcove.prompt`，到点停下这一轮，不重发）；`Spec.WallTime` 是全部运行合计的预算，用完直接转 `Human`。确定不可重试用 `Permanent`。用户主动取消用 `Cancel(key, id)`，并调用具体执行器的停止接口。

每个消费者定期扫描自己的 `RunningTasks(kind)` 并调用 `Reap(key, id, lease)`。尚未过期返回 `ErrNotReady`，旧租约返回 `ErrLease`。恢复后仍在租期内的派发保持占位，先向原执行者对账：执行者还在就 `Adopt`（租约过期也能接上，停机时间不计时；宿主一直在运行时不要用，否则会退还已用掉的时长），确定没了就 `Interrupt`。电脑睡眠后租约过期但执行者仍在本进程时同样用 `Adopt`。只有确认旧任务结束，才能重新执行有外部副作用的工作。

## 上下级任务

上级会等下级做完的，提交下级时要写明上级，否则两个上级可能各占一个名额、互相挡住对方的下级。`ParentLease` 填上级当前的租约：那次运行一结束，下级就成为 `Orphaned`，由宿主取消。`Parent` 填上级的任务 ID：下级可以比上级活得久；上级在另一台设备上时填一个本机没有的 ID。

这样的任务只等真正在干活的任务：自己的上级，以及别的还有未完成下级的任务，都不算占它的名额。普通任务仍把这些上级算在内。因此上限被调低、等待中的任务恢复后超限，或内存持续紧张时，总有任务能往下走。文件夹互斥不受影响。

## 等一个回答

`Spec.Gate` 为真的任务是一个问题，不是活：不进 `Queue()`、不占名额、不能领取。先 `Submit` 它，再用 `AddDependency` 让要等回答的任务依赖它，还在排队（包括等着重试）的任务都可以加。有了回答调 `SettleGate(key, id, answer)`，等它的任务随即可以领取；几个问题要全部回答。已经在跑的任务挡不住，宿主用 `Park` 让它让出名额。问题本身和往来消息在 `internal/core/mailbox`。

`Load(device)` 是一台设备在跑和在排队的任务数，选设备时用。

## 写盘失败

写不进磁盘时操作返回 `ErrStorage`，没有任何效果，`Fault()` 给出原因，所有排队原因改为等磁盘恢复。之后每次写入都会先修好文件再写，无需重启；宿主每秒调一次 `Recover(key)` 试探。读接口（`Queue`、`Get`、`Limits` 等）不等磁盘，可以在界面线程调用；`Configure` 等写接口会等，不要在界面线程调用。

## 订阅和压力

先调用 `Subscribe(buffer)` 再读取 `List(kind)` 和 `Queue()`。事件通知后刷新快照。通道关闭可能因消费太慢，宿主仍在运行时重新订阅。到达退避时间或跨日不会写日志，消费者还需定时刷新就绪集合。

内存紧张或进程数增长过快时宿主调用 `SetPressure(原因)`。它只挡新启动，而且只在还有别的任务在跑时才挡，这样持续紧张也不会让所有任务停住。`Open` 返回 `ErrCorrupt` 时可用 `Salvage` 备份原文件并保留损坏之前的记录。
