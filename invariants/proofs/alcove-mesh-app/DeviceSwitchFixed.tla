---------------------------- MODULE DeviceSwitchFixed ----------------------------
(***************************************************************************)
(* internal/shell/devices.go 页面内设备切换的状态机模型。                  *)
(*                                                                         *)
(* 对应关系（UI 线程按 FIFO 执行 s.post 入队的闭包，后台 goroutine 并发）：  *)
(*   ReqLocal       = switchToDeviceLocked("")：switchGen++，立即恢复本地。  *)
(*   ReqSwitch(d)   = switchToDeviceLocked(d)：switchGen++；已在 d 且        *)
(*                    activeClient≠nil 时直接返回；否则起后台 worker：       *)
(*                    Manager.Connect（已有出站连接则复用，否则新建）+ 取快照。*)
(*   Refresh        = refreshActiveRemote()：捕获 activeClient，起后台 worker。*)
(*   Complete(w)    = worker 的 RPC 返回（连接当时还活着才成功）→ s.post 入队：*)
(*                    切换闭包检查 gen；刷新闭包只检查 activeID == rc.DeviceID。*)
(*   Drop(c)        = 连接 c 断开：Serve 结束、删 outbound、                   *)
(*                    OnMeshPeerConnected(dev,false) 入队闭包：               *)
(*                    `if activeID == dev { activeClient = nil }`（不看是哪条连接）。*)
(*   Deliver        = UI 线程执行队首闭包。                                   *)
(* 抽象掉：快照内容、错误提示、视图 map 交换（真实代码测试 INV-S1 覆盖）。     *)
(*                                                                         *)
(* 本文件是 DeviceSwitch.tla 的修复版（fix-B 的 devices.go / manager.go）：   *)
(*   - 连接断开时先关闭 rc.Done() 再上报断开（Drop 一步内从 conns 删除并入队）；*)
(*   - 切换闭包只在 clientAlive(rc)（c \in conns）时生效；                    *)
(*   - 刷新闭包只在 activeClient 仍是同一条且活着的连接时生效；               *)
(*   - ReqSwitch 的“已在 d”短路要求 activeClient 活着。                       *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS Devs, MaxGen, MaxConn, MaxRefresh

VARIABLES gen, active, client, conns, connOf, devOf, workers, returned, queue, nextConn, refreshes

vars == <<gen, active, client, conns, connOf, devOf, workers, returned, queue, nextConn, refreshes>>
None == 0

Init == /\ gen = 0 /\ active = "L" /\ client = None
        /\ conns = {} /\ connOf = [d \in Devs |-> None] /\ devOf = [c \in 1..MaxConn |-> "L"]
        /\ workers = {} /\ returned = {} /\ queue = <<>> /\ nextConn = 1 /\ refreshes = 0

ReqLocal == /\ gen < MaxGen
            /\ gen' = gen + 1 /\ active' = "L" /\ client' = None
            /\ UNCHANGED <<conns, connOf, devOf, workers, returned, queue, nextConn, refreshes>>

ReqSwitch(d) ==
    /\ gen < MaxGen
    /\ gen' = gen + 1
    /\ IF active = d /\ client # None /\ client \in conns
         THEN UNCHANGED <<active, client, conns, connOf, devOf, workers, returned, queue, nextConn, refreshes>>
         ELSE IF connOf[d] # None
           THEN /\ workers' = workers \cup {[k |-> "switch", g |-> gen + 1, dev |-> d, c |-> connOf[d]]}
                /\ UNCHANGED <<active, client, conns, connOf, devOf, returned, queue, nextConn, refreshes>>
           ELSE /\ nextConn <= MaxConn
                /\ conns' = conns \cup {nextConn}
                /\ connOf' = [connOf EXCEPT ![d] = nextConn]
                /\ devOf' = [devOf EXCEPT ![nextConn] = d]
                /\ workers' = workers \cup {[k |-> "switch", g |-> gen + 1, dev |-> d, c |-> nextConn]}
                /\ nextConn' = nextConn + 1
                /\ UNCHANGED <<active, client, returned, queue, refreshes>>

Refresh == /\ client # None /\ refreshes < MaxRefresh
           /\ refreshes' = refreshes + 1
           /\ workers' = workers \cup {[k |-> "refresh", g |-> gen, dev |-> active, c |-> client]}
           /\ UNCHANGED <<gen, active, client, conns, connOf, devOf, returned, queue, nextConn>>

\* RPC 返回（当时连接活着才算成功；失败闭包不改 active/client，直接丢弃）。
Complete(w) == /\ w \in workers
               /\ workers' = workers \ {w}
               /\ returned' = IF w.c \in conns THEN returned \cup {w} ELSE returned
               /\ UNCHANGED <<gen, active, client, conns, connOf, devOf, queue, nextConn, refreshes>>

\* goroutine 执行 s.post(...)：与 RPC 返回之间可以插入别的事件（例如连接断开）。
Post(w) == /\ w \in returned
           /\ returned' = returned \ {w}
           /\ queue' = Append(queue, w)
           /\ UNCHANGED <<gen, active, client, conns, connOf, devOf, workers, nextConn, refreshes>>

Drop(c) == /\ c \in conns
           /\ conns' = conns \ {c}
           /\ connOf' = [d \in Devs |-> IF connOf[d] = c THEN None ELSE connOf[d]]
           /\ queue' = Append(queue, [k |-> "drop", g |-> 0, dev |-> devOf[c], c |-> c])
           /\ UNCHANGED <<gen, active, client, devOf, workers, returned, nextConn, refreshes>>

Deliver == /\ queue # <<>>
           /\ LET p == Head(queue) IN
              /\ queue' = Tail(queue)
              /\ CASE p.k = "switch" ->
                        IF p.g = gen /\ p.c \in conns THEN active' = p.dev /\ client' = p.c
                                                     ELSE UNCHANGED <<active, client>>
                   [] p.k = "refresh" ->
                        IF active = p.dev /\ client = p.c /\ p.c \in conns
                          THEN client' = p.c /\ UNCHANGED active
                          ELSE UNCHANGED <<active, client>>
                   [] p.k = "drop" ->
                        IF active = p.dev THEN client' = None /\ UNCHANGED active
                                          ELSE UNCHANGED <<active, client>>
           /\ UNCHANGED <<gen, conns, connOf, devOf, workers, returned, nextConn, refreshes>>

Next == \/ ReqLocal
        \/ \E d \in Devs \ {"L"} : ReqSwitch(d)
        \/ Refresh
        \/ \E w \in workers : Complete(w)
        \/ \E w \in returned : Post(w)
        \/ \E c \in conns : Drop(c)
        \/ Deliver

Spec == Init /\ [][Next]_vars

\* INV-S3：过期切换不生效——active 只能被 gen 等于当前 gen 的切换闭包改成远端设备。
\* 等价可检查形式：队列/worker 中 g < gen 的切换记录被交付时不改状态（由 Deliver 守卫保证），
\* 因此 active 与 client 所属设备一致：
ClientMatchesActive == client # None => devOf[client] = active

\* INV-S4：界面用来发命令的 activeClient 一定是一条活着的连接（静止时，即队列已排空）。
ClientLiveWhenQuiet == (queue = <<>> /\ workers = {} /\ returned = {}) => (client # None => client \in conns)
=============================================================================
