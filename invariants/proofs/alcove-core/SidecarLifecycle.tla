--------------------------- MODULE SidecarLifecycle ---------------------------
(***************************************************************************)
(* internal/plugins/sidecar/manager.go 的单个插件生命周期模型：             *)
(* Start → launch（setState(Starting) → spawn → 发布 proc → handshake →    *)
(* 持锁判定 → setState(Running) / crashed）、Stop、supervise、退避重启。   *)
(*                                                                         *)
(* 对应关系：state = p.state，gen = p.generation，stopping = p.stopping，   *)
(* proc = p.proc（0 为 nil），alive[i] = 第 i 个进程是否活着。             *)
(* 每个持 p.mu 的临界区是一个原子步；setState / setStateFor 自己加锁，      *)
(* 也是一个原子步；锁外的步骤之间可以任意交错。                          *)
(* 抽象掉：UI 注册与 cleanup 的内容、OnState 回调、ctx 超时、stderr。       *)
(* 崩溃次数上限 MaxCrashes，崩溃窗口视为无限长。                         *)
(***************************************************************************)
EXTENDS Integers, FiniteSets, TLC

CONSTANTS MaxProcs, MaxCrashes

(* --algorithm sidecar
variables
  state = "stopped",
  gen = 0,
  stopping = FALSE,
  proc = 0,
  alive = [i \in 1..MaxProcs |-> FALSE],
  nextP = 1,
  crashes = 0,
  timerGen = -1,      \* 已排程的退避重启（time.AfterFunc）所带的 gen，-1 表示没有
  runGen = 0;         \* supervise(pr, gen) 的 gen

define
  \* 没有任何调用、启动、退避计时器、supervise 在进行时，状态必须自洽
  Quiet == /\ pc["start"] = "Done" /\ pc["stop"] = "Done"
           /\ timerGen = -1 /\ pc["timer"] = "tm_wait"
           /\ pc["sup"] = "sv_wait"
  InvQuietConsistent ==
    Quiet => /\ state # "starting"
             /\ (state = "running" => proc # 0 /\ alive[proc])
  \* 静止时：stopping 为真（最后一次是 Stop）则状态必须是 stopped
  InvQuietStopped == Quiet => (stopping => state = "stopped")
  \* 静止时：被 Stop 之后不得显示 running（而进程已被 Stop 杀掉）
  InvQuietNotRunningAfterStop == Quiet => ~(stopping /\ state = "running")
end define;

\* 进程崩溃（不公平）
process Crash = "crash"
begin
cr:
  while TRUE do
    with i \in {j \in 1..MaxProcs : alive[j]} do alive[i] := FALSE end with;
  end while;
end process;

\* Start(spec) 一次，然后在同一 goroutine 里 launch(ctx, gen)
fair process Start = "start"
variables mygen = 0, pr = 0, hsok = FALSE, lres = "";
begin
s_lock:
  if state \in {"running", "starting", "backoff"} then
    goto Done;
  else
    stopping := FALSE; crashes := 0; gen := gen + 1; mygen := gen;
  end if;
l_setStarting:
  state := "starting";               \* setState(Starting, "") —— 不检查 gen
l_spawn:
  either
    if nextP <= MaxProcs then pr := nextP; nextP := nextP + 1; alive[pr] := TRUE;
    else pr := 0; end if;
  or
    pr := 0;                          \* spawn 失败
  end either;
l_publish:
  if pr # 0 /\ mygen = gen /\ ~stopping then proc := pr; end if;
l_handshake:
  if pr # 0 /\ alive[pr] then
    either hsok := TRUE; or hsok := FALSE; alive[pr] := FALSE; end either;
  else
    hsok := FALSE;
  end if;
l_decide:
  if mygen # gen \/ stopping then
    if proc = pr then proc := 0; end if;
    if pr # 0 then alive[pr] := FALSE; end if;
    lres := "stale";
  elsif hsok then
    lres := "ok";
  else
    if proc = pr then proc := 0; end if;
    lres := "crash";
  end if;
l_after:
  if lres = "ok" then
l_setRunning:
    state := "running"; runGen := mygen;               \* setState(Running, "") —— 不检查 gen
  elsif lres = "crash" then
l_crashed:
    \* crashed(gen, err)：持锁检查 gen；setStateFor(gen, ...)
    if mygen = gen /\ ~stopping then
      crashes := crashes + 1;
      if crashes >= MaxCrashes then state := "crashed";
      else state := "backoff"; timerGen := mygen; end if;
    end if;
  end if;
end process;

fair process Stop = "stop"
variables spr = 0;
begin
p_lock:
  stopping := TRUE; gen := gen + 1; spr := proc; proc := 0;
p_kill:
  if spr # 0 then alive[spr] := FALSE; end if;
p_state:
  state := "stopped";                 \* setState(Stopped, "")
end process;

\* time.AfterFunc(delay, ...) 退避重启
fair process Timer = "timer"
variables tg = 0, tpr = 0, ths = FALSE, tres = "";
begin
tm_wait:
  while TRUE do
    await timerGen # -1;
    tg := timerGen; timerGen := -1;
tm_check:
    if ~(tg = gen /\ ~stopping /\ state = "backoff") then goto tm_wait; end if;
tm_setStarting:
    state := "starting";
tm_spawn:
    either
      if nextP <= MaxProcs then tpr := nextP; nextP := nextP + 1; alive[tpr] := TRUE;
      else tpr := 0; end if;
    or tpr := 0;
    end either;
tm_publish:
    if tpr # 0 /\ tg = gen /\ ~stopping then proc := tpr; end if;
tm_handshake:
    if tpr # 0 /\ alive[tpr] then
      either ths := TRUE; or ths := FALSE; alive[tpr] := FALSE; end either;
    else ths := FALSE; end if;
tm_decide:
    if tg # gen \/ stopping then
      if proc = tpr then proc := 0; end if;
      if tpr # 0 then alive[tpr] := FALSE; end if;
      tres := "stale";
    elsif ths then tres := "ok";
    else
      if proc = tpr then proc := 0; end if;
      tres := "crash";
    end if;
tm_after:
    if tres = "ok" then
tm_setRunning:
      state := "running"; runGen := tg;
    elsif tres = "crash" then
tm_crashed:
      if tg = gen /\ ~stopping then
        crashes := crashes + 1;
        if crashes >= MaxCrashes then state := "crashed";
        else state := "backoff"; timerGen := tg; end if;
      end if;
    end if;
  end while;
end process;

\* supervise：运行中的进程退出时，非预期的就算崩溃
fair process Sup = "sup"
variables sv = 0;
begin
sv_wait:
  while TRUE do
    await state = "running" /\ proc # 0 /\ ~alive[proc];
    sv := proc;
sv_lock:
    if proc = sv then proc := 0; end if;
    if ~stopping /\ runGen = gen then
sv_crashed:
      crashes := crashes + 1;
      if crashes >= MaxCrashes then state := "crashed";
      else state := "backoff"; timerGen := gen; end if;
    end if;
  end while;
end process;

end algorithm; *)
\* BEGIN TRANSLATION
VARIABLES pc, state, gen, stopping, proc, alive, nextP, crashes, timerGen, 
          runGen

(* define statement *)
Quiet == /\ pc["start"] = "Done" /\ pc["stop"] = "Done"
         /\ timerGen = -1 /\ pc["timer"] = "tm_wait"
         /\ pc["sup"] = "sv_wait"
InvQuietConsistent ==
  Quiet => /\ state # "starting"
           /\ (state = "running" => proc # 0 /\ alive[proc])

InvQuietStopped == Quiet => (stopping => state = "stopped")

InvQuietNotRunningAfterStop == Quiet => ~(stopping /\ state = "running")

VARIABLES mygen, pr, hsok, lres, spr, tg, tpr, ths, tres, sv

vars == << pc, state, gen, stopping, proc, alive, nextP, crashes, timerGen, 
           runGen, mygen, pr, hsok, lres, spr, tg, tpr, ths, tres, sv >>

ProcSet == {"crash"} \cup {"start"} \cup {"stop"} \cup {"timer"} \cup {"sup"}

Init == (* Global variables *)
        /\ state = "stopped"
        /\ gen = 0
        /\ stopping = FALSE
        /\ proc = 0
        /\ alive = [i \in 1..MaxProcs |-> FALSE]
        /\ nextP = 1
        /\ crashes = 0
        /\ timerGen = -1
        /\ runGen = 0
        (* Process Start *)
        /\ mygen = 0
        /\ pr = 0
        /\ hsok = FALSE
        /\ lres = ""
        (* Process Stop *)
        /\ spr = 0
        (* Process Timer *)
        /\ tg = 0
        /\ tpr = 0
        /\ ths = FALSE
        /\ tres = ""
        (* Process Sup *)
        /\ sv = 0
        /\ pc = [self \in ProcSet |-> CASE self = "crash" -> "cr"
                                        [] self = "start" -> "s_lock"
                                        [] self = "stop" -> "p_lock"
                                        [] self = "timer" -> "tm_wait"
                                        [] self = "sup" -> "sv_wait"]

cr == /\ pc["crash"] = "cr"
      /\ \E i \in {j \in 1..MaxProcs : alive[j]}:
           alive' = [alive EXCEPT ![i] = FALSE]
      /\ pc' = [pc EXCEPT !["crash"] = "cr"]
      /\ UNCHANGED << state, gen, stopping, proc, nextP, crashes, timerGen, 
                      runGen, mygen, pr, hsok, lres, spr, tg, tpr, ths, tres, 
                      sv >>

Crash == cr

s_lock == /\ pc["start"] = "s_lock"
          /\ IF state \in {"running", "starting", "backoff"}
                THEN /\ pc' = [pc EXCEPT !["start"] = "Done"]
                     /\ UNCHANGED << gen, stopping, crashes, mygen >>
                ELSE /\ stopping' = FALSE
                     /\ crashes' = 0
                     /\ gen' = gen + 1
                     /\ mygen' = gen'
                     /\ pc' = [pc EXCEPT !["start"] = "l_setStarting"]
          /\ UNCHANGED << state, proc, alive, nextP, timerGen, runGen, pr, 
                          hsok, lres, spr, tg, tpr, ths, tres, sv >>

l_setStarting == /\ pc["start"] = "l_setStarting"
                 /\ state' = "starting"
                 /\ pc' = [pc EXCEPT !["start"] = "l_spawn"]
                 /\ UNCHANGED << gen, stopping, proc, alive, nextP, crashes, 
                                 timerGen, runGen, mygen, pr, hsok, lres, spr, 
                                 tg, tpr, ths, tres, sv >>

l_spawn == /\ pc["start"] = "l_spawn"
           /\ \/ /\ IF nextP <= MaxProcs
                       THEN /\ pr' = nextP
                            /\ nextP' = nextP + 1
                            /\ alive' = [alive EXCEPT ![pr'] = TRUE]
                       ELSE /\ pr' = 0
                            /\ UNCHANGED << alive, nextP >>
              \/ /\ pr' = 0
                 /\ UNCHANGED <<alive, nextP>>
           /\ pc' = [pc EXCEPT !["start"] = "l_publish"]
           /\ UNCHANGED << state, gen, stopping, proc, crashes, timerGen, 
                           runGen, mygen, hsok, lres, spr, tg, tpr, ths, tres, 
                           sv >>

l_publish == /\ pc["start"] = "l_publish"
             /\ IF pr # 0 /\ mygen = gen /\ ~stopping
                   THEN /\ proc' = pr
                   ELSE /\ TRUE
                        /\ proc' = proc
             /\ pc' = [pc EXCEPT !["start"] = "l_handshake"]
             /\ UNCHANGED << state, gen, stopping, alive, nextP, crashes, 
                             timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                             tpr, ths, tres, sv >>

l_handshake == /\ pc["start"] = "l_handshake"
               /\ IF pr # 0 /\ alive[pr]
                     THEN /\ \/ /\ hsok' = TRUE
                                /\ alive' = alive
                             \/ /\ hsok' = FALSE
                                /\ alive' = [alive EXCEPT ![pr] = FALSE]
                     ELSE /\ hsok' = FALSE
                          /\ alive' = alive
               /\ pc' = [pc EXCEPT !["start"] = "l_decide"]
               /\ UNCHANGED << state, gen, stopping, proc, nextP, crashes, 
                               timerGen, runGen, mygen, pr, lres, spr, tg, tpr, 
                               ths, tres, sv >>

l_decide == /\ pc["start"] = "l_decide"
            /\ IF mygen # gen \/ stopping
                  THEN /\ IF proc = pr
                             THEN /\ proc' = 0
                             ELSE /\ TRUE
                                  /\ proc' = proc
                       /\ IF pr # 0
                             THEN /\ alive' = [alive EXCEPT ![pr] = FALSE]
                             ELSE /\ TRUE
                                  /\ alive' = alive
                       /\ lres' = "stale"
                  ELSE /\ IF hsok
                             THEN /\ lres' = "ok"
                                  /\ proc' = proc
                             ELSE /\ IF proc = pr
                                        THEN /\ proc' = 0
                                        ELSE /\ TRUE
                                             /\ proc' = proc
                                  /\ lres' = "crash"
                       /\ alive' = alive
            /\ pc' = [pc EXCEPT !["start"] = "l_after"]
            /\ UNCHANGED << state, gen, stopping, nextP, crashes, timerGen, 
                            runGen, mygen, pr, hsok, spr, tg, tpr, ths, tres, 
                            sv >>

l_after == /\ pc["start"] = "l_after"
           /\ IF lres = "ok"
                 THEN /\ pc' = [pc EXCEPT !["start"] = "l_setRunning"]
                 ELSE /\ IF lres = "crash"
                            THEN /\ pc' = [pc EXCEPT !["start"] = "l_crashed"]
                            ELSE /\ pc' = [pc EXCEPT !["start"] = "Done"]
           /\ UNCHANGED << state, gen, stopping, proc, alive, nextP, crashes, 
                           timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                           tpr, ths, tres, sv >>

l_setRunning == /\ pc["start"] = "l_setRunning"
                /\ state' = "running"
                /\ runGen' = mygen
                /\ pc' = [pc EXCEPT !["start"] = "Done"]
                /\ UNCHANGED << gen, stopping, proc, alive, nextP, crashes, 
                                timerGen, mygen, pr, hsok, lres, spr, tg, tpr, 
                                ths, tres, sv >>

l_crashed == /\ pc["start"] = "l_crashed"
             /\ IF mygen = gen /\ ~stopping
                   THEN /\ crashes' = crashes + 1
                        /\ IF crashes' >= MaxCrashes
                              THEN /\ state' = "crashed"
                                   /\ UNCHANGED timerGen
                              ELSE /\ state' = "backoff"
                                   /\ timerGen' = mygen
                   ELSE /\ TRUE
                        /\ UNCHANGED << state, crashes, timerGen >>
             /\ pc' = [pc EXCEPT !["start"] = "Done"]
             /\ UNCHANGED << gen, stopping, proc, alive, nextP, runGen, mygen, 
                             pr, hsok, lres, spr, tg, tpr, ths, tres, sv >>

Start == s_lock \/ l_setStarting \/ l_spawn \/ l_publish \/ l_handshake
            \/ l_decide \/ l_after \/ l_setRunning \/ l_crashed

p_lock == /\ pc["stop"] = "p_lock"
          /\ stopping' = TRUE
          /\ gen' = gen + 1
          /\ spr' = proc
          /\ proc' = 0
          /\ pc' = [pc EXCEPT !["stop"] = "p_kill"]
          /\ UNCHANGED << state, alive, nextP, crashes, timerGen, runGen, 
                          mygen, pr, hsok, lres, tg, tpr, ths, tres, sv >>

p_kill == /\ pc["stop"] = "p_kill"
          /\ IF spr # 0
                THEN /\ alive' = [alive EXCEPT ![spr] = FALSE]
                ELSE /\ TRUE
                     /\ alive' = alive
          /\ pc' = [pc EXCEPT !["stop"] = "p_state"]
          /\ UNCHANGED << state, gen, stopping, proc, nextP, crashes, timerGen, 
                          runGen, mygen, pr, hsok, lres, spr, tg, tpr, ths, 
                          tres, sv >>

p_state == /\ pc["stop"] = "p_state"
           /\ state' = "stopped"
           /\ pc' = [pc EXCEPT !["stop"] = "Done"]
           /\ UNCHANGED << gen, stopping, proc, alive, nextP, crashes, 
                           timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                           tpr, ths, tres, sv >>

Stop == p_lock \/ p_kill \/ p_state

tm_wait == /\ pc["timer"] = "tm_wait"
           /\ timerGen # -1
           /\ tg' = timerGen
           /\ timerGen' = -1
           /\ pc' = [pc EXCEPT !["timer"] = "tm_check"]
           /\ UNCHANGED << state, gen, stopping, proc, alive, nextP, crashes, 
                           runGen, mygen, pr, hsok, lres, spr, tpr, ths, tres, 
                           sv >>

tm_check == /\ pc["timer"] = "tm_check"
            /\ IF ~(tg = gen /\ ~stopping /\ state = "backoff")
                  THEN /\ pc' = [pc EXCEPT !["timer"] = "tm_wait"]
                  ELSE /\ pc' = [pc EXCEPT !["timer"] = "tm_setStarting"]
            /\ UNCHANGED << state, gen, stopping, proc, alive, nextP, crashes, 
                            timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                            tpr, ths, tres, sv >>

tm_setStarting == /\ pc["timer"] = "tm_setStarting"
                  /\ state' = "starting"
                  /\ pc' = [pc EXCEPT !["timer"] = "tm_spawn"]
                  /\ UNCHANGED << gen, stopping, proc, alive, nextP, crashes, 
                                  timerGen, runGen, mygen, pr, hsok, lres, spr, 
                                  tg, tpr, ths, tres, sv >>

tm_spawn == /\ pc["timer"] = "tm_spawn"
            /\ \/ /\ IF nextP <= MaxProcs
                        THEN /\ tpr' = nextP
                             /\ nextP' = nextP + 1
                             /\ alive' = [alive EXCEPT ![tpr'] = TRUE]
                        ELSE /\ tpr' = 0
                             /\ UNCHANGED << alive, nextP >>
               \/ /\ tpr' = 0
                  /\ UNCHANGED <<alive, nextP>>
            /\ pc' = [pc EXCEPT !["timer"] = "tm_publish"]
            /\ UNCHANGED << state, gen, stopping, proc, crashes, timerGen, 
                            runGen, mygen, pr, hsok, lres, spr, tg, ths, tres, 
                            sv >>

tm_publish == /\ pc["timer"] = "tm_publish"
              /\ IF tpr # 0 /\ tg = gen /\ ~stopping
                    THEN /\ proc' = tpr
                    ELSE /\ TRUE
                         /\ proc' = proc
              /\ pc' = [pc EXCEPT !["timer"] = "tm_handshake"]
              /\ UNCHANGED << state, gen, stopping, alive, nextP, crashes, 
                              timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                              tpr, ths, tres, sv >>

tm_handshake == /\ pc["timer"] = "tm_handshake"
                /\ IF tpr # 0 /\ alive[tpr]
                      THEN /\ \/ /\ ths' = TRUE
                                 /\ alive' = alive
                              \/ /\ ths' = FALSE
                                 /\ alive' = [alive EXCEPT ![tpr] = FALSE]
                      ELSE /\ ths' = FALSE
                           /\ alive' = alive
                /\ pc' = [pc EXCEPT !["timer"] = "tm_decide"]
                /\ UNCHANGED << state, gen, stopping, proc, nextP, crashes, 
                                timerGen, runGen, mygen, pr, hsok, lres, spr, 
                                tg, tpr, tres, sv >>

tm_decide == /\ pc["timer"] = "tm_decide"
             /\ IF tg # gen \/ stopping
                   THEN /\ IF proc = tpr
                              THEN /\ proc' = 0
                              ELSE /\ TRUE
                                   /\ proc' = proc
                        /\ IF tpr # 0
                              THEN /\ alive' = [alive EXCEPT ![tpr] = FALSE]
                              ELSE /\ TRUE
                                   /\ alive' = alive
                        /\ tres' = "stale"
                   ELSE /\ IF ths
                              THEN /\ tres' = "ok"
                                   /\ proc' = proc
                              ELSE /\ IF proc = tpr
                                         THEN /\ proc' = 0
                                         ELSE /\ TRUE
                                              /\ proc' = proc
                                   /\ tres' = "crash"
                        /\ alive' = alive
             /\ pc' = [pc EXCEPT !["timer"] = "tm_after"]
             /\ UNCHANGED << state, gen, stopping, nextP, crashes, timerGen, 
                             runGen, mygen, pr, hsok, lres, spr, tg, tpr, ths, 
                             sv >>

tm_after == /\ pc["timer"] = "tm_after"
            /\ IF tres = "ok"
                  THEN /\ pc' = [pc EXCEPT !["timer"] = "tm_setRunning"]
                  ELSE /\ IF tres = "crash"
                             THEN /\ pc' = [pc EXCEPT !["timer"] = "tm_crashed"]
                             ELSE /\ pc' = [pc EXCEPT !["timer"] = "tm_wait"]
            /\ UNCHANGED << state, gen, stopping, proc, alive, nextP, crashes, 
                            timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                            tpr, ths, tres, sv >>

tm_setRunning == /\ pc["timer"] = "tm_setRunning"
                 /\ state' = "running"
                 /\ runGen' = tg
                 /\ pc' = [pc EXCEPT !["timer"] = "tm_wait"]
                 /\ UNCHANGED << gen, stopping, proc, alive, nextP, crashes, 
                                 timerGen, mygen, pr, hsok, lres, spr, tg, tpr, 
                                 ths, tres, sv >>

tm_crashed == /\ pc["timer"] = "tm_crashed"
              /\ IF tg = gen /\ ~stopping
                    THEN /\ crashes' = crashes + 1
                         /\ IF crashes' >= MaxCrashes
                               THEN /\ state' = "crashed"
                                    /\ UNCHANGED timerGen
                               ELSE /\ state' = "backoff"
                                    /\ timerGen' = tg
                    ELSE /\ TRUE
                         /\ UNCHANGED << state, crashes, timerGen >>
              /\ pc' = [pc EXCEPT !["timer"] = "tm_wait"]
              /\ UNCHANGED << gen, stopping, proc, alive, nextP, runGen, mygen, 
                              pr, hsok, lres, spr, tg, tpr, ths, tres, sv >>

Timer == tm_wait \/ tm_check \/ tm_setStarting \/ tm_spawn \/ tm_publish
            \/ tm_handshake \/ tm_decide \/ tm_after \/ tm_setRunning
            \/ tm_crashed

sv_wait == /\ pc["sup"] = "sv_wait"
           /\ state = "running" /\ proc # 0 /\ ~alive[proc]
           /\ sv' = proc
           /\ pc' = [pc EXCEPT !["sup"] = "sv_lock"]
           /\ UNCHANGED << state, gen, stopping, proc, alive, nextP, crashes, 
                           timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                           tpr, ths, tres >>

sv_lock == /\ pc["sup"] = "sv_lock"
           /\ IF proc = sv
                 THEN /\ proc' = 0
                 ELSE /\ TRUE
                      /\ proc' = proc
           /\ IF ~stopping /\ runGen = gen
                 THEN /\ pc' = [pc EXCEPT !["sup"] = "sv_crashed"]
                 ELSE /\ pc' = [pc EXCEPT !["sup"] = "sv_wait"]
           /\ UNCHANGED << state, gen, stopping, alive, nextP, crashes, 
                           timerGen, runGen, mygen, pr, hsok, lres, spr, tg, 
                           tpr, ths, tres, sv >>

sv_crashed == /\ pc["sup"] = "sv_crashed"
              /\ crashes' = crashes + 1
              /\ IF crashes' >= MaxCrashes
                    THEN /\ state' = "crashed"
                         /\ UNCHANGED timerGen
                    ELSE /\ state' = "backoff"
                         /\ timerGen' = gen
              /\ pc' = [pc EXCEPT !["sup"] = "sv_wait"]
              /\ UNCHANGED << gen, stopping, proc, alive, nextP, runGen, mygen, 
                              pr, hsok, lres, spr, tg, tpr, ths, tres, sv >>

Sup == sv_wait \/ sv_lock \/ sv_crashed

(* Allow infinite stuttering to prevent deadlock on termination. *)
Terminating == /\ \A self \in ProcSet: pc[self] = "Done"
               /\ UNCHANGED vars

Next == Crash \/ Start \/ Stop \/ Timer \/ Sup
           \/ Terminating

Spec == /\ Init /\ [][Next]_vars
        /\ WF_vars(Start)
        /\ WF_vars(Stop)
        /\ WF_vars(Timer)
        /\ WF_vars(Sup)

Termination == <>(\A self \in ProcSet: pc[self] = "Done")

\* END TRANSLATION
=============================================================================
