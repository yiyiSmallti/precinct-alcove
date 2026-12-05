---------------------------- MODULE RuntimeManager ----------------------------
(***************************************************************************)
(* internal/runtime/manager.go 的 Ensure / Stop 与进程生命周期（空闲退出、  *)
(* 崩溃、shutdown 完成、watch 驱逐）对单个 Key 的模型。                     *)
(*                                                                         *)
(* 与代码的对应（manager.go，提交 a77aa00）：                              *)
(*   reg           = m.procs[k]                                            *)
(*   inMap         = m.starting[k] 所对应的那次启动的编号（0 = 不在表里）   *)
(*   open          = 已开始、但 st.done 尚未 close 的启动编号集合          *)
(*   stStopped[i]  = 第 i 次启动的 startState.stopped                      *)
(*   st[p]         = 进程 p 的状态：none/launching/alive/stopping/exited   *)
(*                   alive = 已就绪且未 markStopping；stopping = 已被       *)
(*                   markStopping（Stop、空闲计时器 p.Stop(0)）            *)
(*   每个持 m.mu 的临界区建模为一个原子步；临界区之间（解锁后）的空隙是     *)
(*   独立的步，环境动作（空闲计时器、崩溃、shutdown 完成）可在其中插入。   *)
(* 抽象掉：ctx 取消、ReadOnly 不一致的重启分支、provider 撤销、OnCleanup、  *)
(* 事件通道；Launch 被抽象为“成功（alive）或失败（exited）”。             *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets, TLC

CONSTANTS Ensurers, Stoppers, MaxProcs

Procs == 1..MaxProcs

(* --algorithm mgr
variables
  st = [p \in Procs |-> "none"],
  nextP = 1,
  reg = 0,
  inMap = 0,
  open = {},
  stStopped = [p \in Procs |-> FALSE],
  badReturn = FALSE,
  badStop = FALSE;

define
  Alive == {p \in Procs : st[p] = "alive"}
  \* 同一 Key 至多一个“活着且没被要求停”的进程（不重复启动）
  InvOneAlive == Cardinality(Alive) <= 1
  \* Ensure 不返回已被 Alcove 自己标记为停止中的进程（cce1efe 的意图）
  InvNoStoppingReturned == ~badReturn
  \* Stop(k) 返回时，调用时刻已存在（启动中/运行/停止中）的进程都已退出
  InvStopPost == ~badStop
end define;

\* 环境：空闲计时器、崩溃（均不公平：可发生可不发生）
process Env = "env"
begin
env:
  while TRUE do
    either
      \* 空闲计时器到期：p.Stop(0) → markStopping
      with q \in Alive do st[q] := "stopping" end with;
    or
      \* 进程自己退出（崩溃）
      with q \in {x \in Procs : st[x] \in {"alive", "stopping"}} do st[q] := "exited" end with;
    end either;
  end while;
end process;

\* shutdown 成功：停止中的进程最终退出（公平）
fair process Shut = "shut"
begin
shut:
  while TRUE do
    with q \in {x \in Procs : st[x] = "stopping"} do st[q] := "exited" end with;
  end while;
end process;

\* watch 协程：进程退出后把它从 procs 里删掉（公平）
fair process Watch = "watch"
begin
watch:
  while TRUE do
    await reg # 0 /\ st[reg] = "exited";
    reg := 0;
  end while;
end process;

fair process E \in Ensurers
variables ep = 0, mine = 0, act = "", w = 0, ok = FALSE;
begin
e_cs:
  \* manager.go 251-357：持锁检查 procs / starting
  if reg # 0 /\ st[reg] = "exited" then
    reg := 0; act := "loop";
  elsif reg # 0 /\ st[reg] = "stopping" then
    ep := reg; act := "waitexit";
  elsif reg # 0 then
    ep := reg; act := "return";
  elsif inMap # 0 then
    w := inMap; act := "waitstart";
  elsif nextP > MaxProcs then
    act := "giveup";
  else
    mine := nextP; nextP := nextP + 1; st[mine] := "launching";
    inMap := mine; open := open \cup {mine};
    act := "launch";
  end if;
e_dispatch:
  if act = "loop" then goto e_cs;
  elsif act = "waitexit" then goto e_waitexit;
  elsif act = "return" then goto e_return;
  elsif act = "waitstart" then goto e_waitstart;
  elsif act = "giveup" then goto Done;
  else goto e_launch;
  end if;
e_waitexit:
  await st[ep] = "exited";
  goto e_cs;
e_waitstart:
  await w \notin open;
  goto e_cs;
e_return:
  \* 解锁之后、return 之前：此刻进程若已被 Alcove 标记停止即为违例
  if st[ep] = "stopping" then badReturn := TRUE; end if;
  goto Done;
e_launch:
  \* Launch：成功（initialize 有回应）或失败（已退出）
  either
    if st[mine] = "launching" then st[mine] := "alive"; ok := TRUE; end if;
  or
    st[mine] := "exited"; ok := FALSE;
  end either;
e_reg:
  \* manager.go 322-338：持锁删 starting、按 stopped 决定是否登记
  inMap := 0;
  if ok /\ ~stStopped[mine] then
    reg := mine;
  end if;
e_after:
  if ok /\ stStopped[mine] then
    \* manager.go 339-343：p.Stop(DefaultStopGrace); <-p.Exited()
    if st[mine] = "alive" then st[mine] := "stopping"; end if;
e_stopwait:
    await st[mine] = "exited";
  end if;
e_close:
  \* close(st.done)
  open := open \ {mine};
end process;

fair process S \in Stoppers
variables snap = {}, sp = 0, sact = "", sw = 0, first = FALSE;
begin
s_inv:
  snap := {q \in Procs : st[q] \in {"launching", "alive", "stopping"}};
s_cs:
  \* manager.go 437-453
  if inMap # 0 then
    stStopped[inMap] := TRUE; sw := inMap; sact := "waitstart";
  else
    sp := reg;
    if reg # 0 /\ st[reg] = "alive" then
      st[reg] := "stopping"; first := TRUE; sact := "shutdown";
    elsif reg # 0 then
      first := FALSE; sact := "shutdown";
    else
      sact := "none";
    end if;
  end if;
s_dispatch:
  if sact = "waitstart" then goto s_waitstart;
  elsif sact = "none" then goto s_check;
  else goto s_wait;
  end if;
s_waitstart:
  await sw \notin open;
  goto s_cs;
s_wait:
  await st[sp] = "exited";
s_evict:
  if reg = sp then reg := 0; end if;
s_check:
  if \E q \in snap : st[q] # "exited" then badStop := TRUE; end if;
end process;

end algorithm; *)
\* BEGIN TRANSLATION
VARIABLES pc, st, nextP, reg, inMap, open, stStopped, badReturn, badStop

(* define statement *)
Alive == {p \in Procs : st[p] = "alive"}

InvOneAlive == Cardinality(Alive) <= 1

InvNoStoppingReturned == ~badReturn

InvStopPost == ~badStop

VARIABLES ep, mine, act, w, ok, snap, sp, sact, sw, first

vars == << pc, st, nextP, reg, inMap, open, stStopped, badReturn, badStop, ep, 
           mine, act, w, ok, snap, sp, sact, sw, first >>

ProcSet == {"env"} \cup {"shut"} \cup {"watch"} \cup (Ensurers) \cup (Stoppers)

Init == (* Global variables *)
        /\ st = [p \in Procs |-> "none"]
        /\ nextP = 1
        /\ reg = 0
        /\ inMap = 0
        /\ open = {}
        /\ stStopped = [p \in Procs |-> FALSE]
        /\ badReturn = FALSE
        /\ badStop = FALSE
        (* Process E *)
        /\ ep = [self \in Ensurers |-> 0]
        /\ mine = [self \in Ensurers |-> 0]
        /\ act = [self \in Ensurers |-> ""]
        /\ w = [self \in Ensurers |-> 0]
        /\ ok = [self \in Ensurers |-> FALSE]
        (* Process S *)
        /\ snap = [self \in Stoppers |-> {}]
        /\ sp = [self \in Stoppers |-> 0]
        /\ sact = [self \in Stoppers |-> ""]
        /\ sw = [self \in Stoppers |-> 0]
        /\ first = [self \in Stoppers |-> FALSE]
        /\ pc = [self \in ProcSet |-> CASE self = "env" -> "env"
                                        [] self = "shut" -> "shut"
                                        [] self = "watch" -> "watch"
                                        [] self \in Ensurers -> "e_cs"
                                        [] self \in Stoppers -> "s_inv"]

env == /\ pc["env"] = "env"
       /\ \/ /\ \E q \in Alive:
                  st' = [st EXCEPT ![q] = "stopping"]
          \/ /\ \E q \in {x \in Procs : st[x] \in {"alive", "stopping"}}:
                  st' = [st EXCEPT ![q] = "exited"]
       /\ pc' = [pc EXCEPT !["env"] = "env"]
       /\ UNCHANGED << nextP, reg, inMap, open, stStopped, badReturn, badStop, 
                       ep, mine, act, w, ok, snap, sp, sact, sw, first >>

Env == env

shut == /\ pc["shut"] = "shut"
        /\ \E q \in {x \in Procs : st[x] = "stopping"}:
             st' = [st EXCEPT ![q] = "exited"]
        /\ pc' = [pc EXCEPT !["shut"] = "shut"]
        /\ UNCHANGED << nextP, reg, inMap, open, stStopped, badReturn, badStop, 
                        ep, mine, act, w, ok, snap, sp, sact, sw, first >>

Shut == shut

watch == /\ pc["watch"] = "watch"
         /\ reg # 0 /\ st[reg] = "exited"
         /\ reg' = 0
         /\ pc' = [pc EXCEPT !["watch"] = "watch"]
         /\ UNCHANGED << st, nextP, inMap, open, stStopped, badReturn, badStop, 
                         ep, mine, act, w, ok, snap, sp, sact, sw, first >>

Watch == watch

e_cs(self) == /\ pc[self] = "e_cs"
              /\ IF reg # 0 /\ st[reg] = "exited"
                    THEN /\ reg' = 0
                         /\ act' = [act EXCEPT ![self] = "loop"]
                         /\ UNCHANGED << st, nextP, inMap, open, ep, mine, w >>
                    ELSE /\ IF reg # 0 /\ st[reg] = "stopping"
                               THEN /\ ep' = [ep EXCEPT ![self] = reg]
                                    /\ act' = [act EXCEPT ![self] = "waitexit"]
                                    /\ UNCHANGED << st, nextP, inMap, open, 
                                                    mine, w >>
                               ELSE /\ IF reg # 0
                                          THEN /\ ep' = [ep EXCEPT ![self] = reg]
                                               /\ act' = [act EXCEPT ![self] = "return"]
                                               /\ UNCHANGED << st, nextP, 
                                                               inMap, open, 
                                                               mine, w >>
                                          ELSE /\ IF inMap # 0
                                                     THEN /\ w' = [w EXCEPT ![self] = inMap]
                                                          /\ act' = [act EXCEPT ![self] = "waitstart"]
                                                          /\ UNCHANGED << st, 
                                                                          nextP, 
                                                                          inMap, 
                                                                          open, 
                                                                          mine >>
                                                     ELSE /\ IF nextP > MaxProcs
                                                                THEN /\ act' = [act EXCEPT ![self] = "giveup"]
                                                                     /\ UNCHANGED << st, 
                                                                                     nextP, 
                                                                                     inMap, 
                                                                                     open, 
                                                                                     mine >>
                                                                ELSE /\ mine' = [mine EXCEPT ![self] = nextP]
                                                                     /\ nextP' = nextP + 1
                                                                     /\ st' = [st EXCEPT ![mine'[self]] = "launching"]
                                                                     /\ inMap' = mine'[self]
                                                                     /\ open' = (open \cup {mine'[self]})
                                                                     /\ act' = [act EXCEPT ![self] = "launch"]
                                                          /\ w' = w
                                               /\ ep' = ep
                         /\ reg' = reg
              /\ pc' = [pc EXCEPT ![self] = "e_dispatch"]
              /\ UNCHANGED << stStopped, badReturn, badStop, ok, snap, sp, 
                              sact, sw, first >>

e_dispatch(self) == /\ pc[self] = "e_dispatch"
                    /\ IF act[self] = "loop"
                          THEN /\ pc' = [pc EXCEPT ![self] = "e_cs"]
                          ELSE /\ IF act[self] = "waitexit"
                                     THEN /\ pc' = [pc EXCEPT ![self] = "e_waitexit"]
                                     ELSE /\ IF act[self] = "return"
                                                THEN /\ pc' = [pc EXCEPT ![self] = "e_return"]
                                                ELSE /\ IF act[self] = "waitstart"
                                                           THEN /\ pc' = [pc EXCEPT ![self] = "e_waitstart"]
                                                           ELSE /\ IF act[self] = "giveup"
                                                                      THEN /\ pc' = [pc EXCEPT ![self] = "Done"]
                                                                      ELSE /\ pc' = [pc EXCEPT ![self] = "e_launch"]
                    /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                    badReturn, badStop, ep, mine, act, w, ok, 
                                    snap, sp, sact, sw, first >>

e_waitexit(self) == /\ pc[self] = "e_waitexit"
                    /\ st[ep[self]] = "exited"
                    /\ pc' = [pc EXCEPT ![self] = "e_cs"]
                    /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                    badReturn, badStop, ep, mine, act, w, ok, 
                                    snap, sp, sact, sw, first >>

e_waitstart(self) == /\ pc[self] = "e_waitstart"
                     /\ w[self] \notin open
                     /\ pc' = [pc EXCEPT ![self] = "e_cs"]
                     /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                     badReturn, badStop, ep, mine, act, w, ok, 
                                     snap, sp, sact, sw, first >>

e_return(self) == /\ pc[self] = "e_return"
                  /\ IF st[ep[self]] = "stopping"
                        THEN /\ badReturn' = TRUE
                        ELSE /\ TRUE
                             /\ UNCHANGED badReturn
                  /\ pc' = [pc EXCEPT ![self] = "Done"]
                  /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                  badStop, ep, mine, act, w, ok, snap, sp, 
                                  sact, sw, first >>

e_launch(self) == /\ pc[self] = "e_launch"
                  /\ \/ /\ IF st[mine[self]] = "launching"
                              THEN /\ st' = [st EXCEPT ![mine[self]] = "alive"]
                                   /\ ok' = [ok EXCEPT ![self] = TRUE]
                              ELSE /\ TRUE
                                   /\ UNCHANGED << st, ok >>
                     \/ /\ st' = [st EXCEPT ![mine[self]] = "exited"]
                        /\ ok' = [ok EXCEPT ![self] = FALSE]
                  /\ pc' = [pc EXCEPT ![self] = "e_reg"]
                  /\ UNCHANGED << nextP, reg, inMap, open, stStopped, 
                                  badReturn, badStop, ep, mine, act, w, snap, 
                                  sp, sact, sw, first >>

e_reg(self) == /\ pc[self] = "e_reg"
               /\ inMap' = 0
               /\ IF ok[self] /\ ~stStopped[mine[self]]
                     THEN /\ reg' = mine[self]
                     ELSE /\ TRUE
                          /\ reg' = reg
               /\ pc' = [pc EXCEPT ![self] = "e_after"]
               /\ UNCHANGED << st, nextP, open, stStopped, badReturn, badStop, 
                               ep, mine, act, w, ok, snap, sp, sact, sw, first >>

e_after(self) == /\ pc[self] = "e_after"
                 /\ IF ok[self] /\ stStopped[mine[self]]
                       THEN /\ IF st[mine[self]] = "alive"
                                  THEN /\ st' = [st EXCEPT ![mine[self]] = "stopping"]
                                  ELSE /\ TRUE
                                       /\ st' = st
                            /\ pc' = [pc EXCEPT ![self] = "e_stopwait"]
                       ELSE /\ pc' = [pc EXCEPT ![self] = "e_close"]
                            /\ st' = st
                 /\ UNCHANGED << nextP, reg, inMap, open, stStopped, badReturn, 
                                 badStop, ep, mine, act, w, ok, snap, sp, sact, 
                                 sw, first >>

e_stopwait(self) == /\ pc[self] = "e_stopwait"
                    /\ st[mine[self]] = "exited"
                    /\ pc' = [pc EXCEPT ![self] = "e_close"]
                    /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                    badReturn, badStop, ep, mine, act, w, ok, 
                                    snap, sp, sact, sw, first >>

e_close(self) == /\ pc[self] = "e_close"
                 /\ open' = open \ {mine[self]}
                 /\ pc' = [pc EXCEPT ![self] = "Done"]
                 /\ UNCHANGED << st, nextP, reg, inMap, stStopped, badReturn, 
                                 badStop, ep, mine, act, w, ok, snap, sp, sact, 
                                 sw, first >>

E(self) == e_cs(self) \/ e_dispatch(self) \/ e_waitexit(self)
              \/ e_waitstart(self) \/ e_return(self) \/ e_launch(self)
              \/ e_reg(self) \/ e_after(self) \/ e_stopwait(self)
              \/ e_close(self)

s_inv(self) == /\ pc[self] = "s_inv"
               /\ snap' = [snap EXCEPT ![self] = {q \in Procs : st[q] \in {"launching", "alive", "stopping"}}]
               /\ pc' = [pc EXCEPT ![self] = "s_cs"]
               /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                               badReturn, badStop, ep, mine, act, w, ok, sp, 
                               sact, sw, first >>

s_cs(self) == /\ pc[self] = "s_cs"
              /\ IF inMap # 0
                    THEN /\ stStopped' = [stStopped EXCEPT ![inMap] = TRUE]
                         /\ sw' = [sw EXCEPT ![self] = inMap]
                         /\ sact' = [sact EXCEPT ![self] = "waitstart"]
                         /\ UNCHANGED << st, sp, first >>
                    ELSE /\ sp' = [sp EXCEPT ![self] = reg]
                         /\ IF reg # 0 /\ st[reg] = "alive"
                               THEN /\ st' = [st EXCEPT ![reg] = "stopping"]
                                    /\ first' = [first EXCEPT ![self] = TRUE]
                                    /\ sact' = [sact EXCEPT ![self] = "shutdown"]
                               ELSE /\ IF reg # 0
                                          THEN /\ first' = [first EXCEPT ![self] = FALSE]
                                               /\ sact' = [sact EXCEPT ![self] = "shutdown"]
                                          ELSE /\ sact' = [sact EXCEPT ![self] = "none"]
                                               /\ first' = first
                                    /\ st' = st
                         /\ UNCHANGED << stStopped, sw >>
              /\ pc' = [pc EXCEPT ![self] = "s_dispatch"]
              /\ UNCHANGED << nextP, reg, inMap, open, badReturn, badStop, ep, 
                              mine, act, w, ok, snap >>

s_dispatch(self) == /\ pc[self] = "s_dispatch"
                    /\ IF sact[self] = "waitstart"
                          THEN /\ pc' = [pc EXCEPT ![self] = "s_waitstart"]
                          ELSE /\ IF sact[self] = "none"
                                     THEN /\ pc' = [pc EXCEPT ![self] = "s_check"]
                                     ELSE /\ pc' = [pc EXCEPT ![self] = "s_wait"]
                    /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                    badReturn, badStop, ep, mine, act, w, ok, 
                                    snap, sp, sact, sw, first >>

s_waitstart(self) == /\ pc[self] = "s_waitstart"
                     /\ sw[self] \notin open
                     /\ pc' = [pc EXCEPT ![self] = "s_cs"]
                     /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                     badReturn, badStop, ep, mine, act, w, ok, 
                                     snap, sp, sact, sw, first >>

s_wait(self) == /\ pc[self] = "s_wait"
                /\ st[sp[self]] = "exited"
                /\ pc' = [pc EXCEPT ![self] = "s_evict"]
                /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                badReturn, badStop, ep, mine, act, w, ok, snap, 
                                sp, sact, sw, first >>

s_evict(self) == /\ pc[self] = "s_evict"
                 /\ IF reg = sp[self]
                       THEN /\ reg' = 0
                       ELSE /\ TRUE
                            /\ reg' = reg
                 /\ pc' = [pc EXCEPT ![self] = "s_check"]
                 /\ UNCHANGED << st, nextP, inMap, open, stStopped, badReturn, 
                                 badStop, ep, mine, act, w, ok, snap, sp, sact, 
                                 sw, first >>

s_check(self) == /\ pc[self] = "s_check"
                 /\ IF \E q \in snap[self] : st[q] # "exited"
                       THEN /\ badStop' = TRUE
                       ELSE /\ TRUE
                            /\ UNCHANGED badStop
                 /\ pc' = [pc EXCEPT ![self] = "Done"]
                 /\ UNCHANGED << st, nextP, reg, inMap, open, stStopped, 
                                 badReturn, ep, mine, act, w, ok, snap, sp, 
                                 sact, sw, first >>

S(self) == s_inv(self) \/ s_cs(self) \/ s_dispatch(self)
              \/ s_waitstart(self) \/ s_wait(self) \/ s_evict(self)
              \/ s_check(self)

(* Allow infinite stuttering to prevent deadlock on termination. *)
Terminating == /\ \A self \in ProcSet: pc[self] = "Done"
               /\ UNCHANGED vars

Next == Env \/ Shut \/ Watch
           \/ (\E self \in Ensurers: E(self))
           \/ (\E self \in Stoppers: S(self))
           \/ Terminating

Spec == /\ Init /\ [][Next]_vars
        /\ WF_vars(Shut)
        /\ WF_vars(Watch)
        /\ \A self \in Ensurers : WF_vars(E(self))
        /\ \A self \in Stoppers : WF_vars(S(self))

Termination == <>(\A self \in ProcSet: pc[self] = "Done")

\* END TRANSLATION

\* 所有 Ensure / Stop 调用最终返回（不卡死）
AllReturn == <>(\A self \in Ensurers \cup Stoppers : pc[self] = "Done")
=============================================================================
