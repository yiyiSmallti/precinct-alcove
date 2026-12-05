---------------------------- MODULE MeshTrust ----------------------------
(***************************************************************************)
(* internal/mesh/manager.go 中“信任库 / 会话表”与吊销、改角色的并发模型。 *)
(*                                                                         *)
(* 只建模一个远端设备 d（对称性足够），四个并发参与者：                    *)
(*   Revoke  : RevokePeer   = R1 MarkRevoked; R2 Peers.Remove; R3 关 m.inbound[d] 与 m.outbound[d] *)
(*   SetRO   : SetPeerRole(d,readonly) = S1 Peers.SetRole; S2 改已登记会话的 Role *)
(*   Inbound : handleInbound 路径 1 = I1 Peers.Get(快照 rec)；I2 Peers.Upsert(rec)（authorizeInbound 内）；*)
(*             I3 sendServerAck（无状态，阻塞点）；I4 登记会话（role = rec.role）  *)
(*   Connect : Connect = C1 Peers.Get(rec)；C2 dial+握手（阻塞点）；C3 Peers.Upsert(rec)；C4 storeOutbound *)
(* PeerStore 每个方法内部持 s.mu、原子，所以每个方法一步。               *)
(* 抽象掉：LastSeen/DirectAddrs 等不影响授权的字段、网络失败分支、          *)
(* 配对码/同账号路径（另列）、多个会话（一个足以出反例）。                 *)
(*                                                                         *)
(* Fixed = TRUE 时模拟建议修复：I4/C4 在 m.mu 下重新核对信任库，           *)
(* C3/I2 只在记录仍存在时更新、且不回写 Role。                             *)
(***************************************************************************)
EXTENDS Naturals

CONSTANT Fixed

VARIABLES
    store,      \* "absent" | "full" | "ro"   (peers.json 中 d 的记录)
    revoked,    \* peers-revoked.json 中 d 的标记
    session,    \* "none" | "full" | "ro" | "closed"   (m.inbound[d] 中的会话)
    outbound,   \* m.outbound[d] 是否存在
    pcR, pcS, pcI, pcC,
    recI, recC  \* Inbound / Connect 在 Get 时读到的快照

vars == <<store, revoked, session, outbound, pcR, pcS, pcI, pcC, recI, recC>>

Init ==
    /\ store = "full" /\ revoked = FALSE /\ session = "none" /\ outbound = FALSE
    /\ pcR = "R1" /\ pcS = "S1" /\ pcI = "I1" /\ pcC = "C1"
    /\ recI = "absent" /\ recC = "absent"

\* ---------------- RevokePeer ----------------
R1 == pcR = "R1" /\ revoked' = TRUE /\ pcR' = "R2"
      /\ UNCHANGED <<store, session, outbound, pcS, pcI, pcC, recI, recC>>
R2 == pcR = "R2" /\ store' = "absent" /\ pcR' = "R3"
      /\ UNCHANGED <<revoked, session, outbound, pcS, pcI, pcC, recI, recC>>
R3 == pcR = "R3" /\ pcR' = "Done"
      /\ session' = (IF session \in {"full", "ro"} THEN "closed" ELSE session)
      /\ outbound' = FALSE
      /\ UNCHANGED <<store, revoked, pcS, pcI, pcC, recI, recC>>

\* ---------------- SetPeerRole(d, readonly) ----------------
S1 == pcS = "S1" /\ pcS' = "S2"
      /\ store' = (IF store = "absent" THEN store ELSE "ro")   \* SetRole 对未知设备报错、不改
      /\ UNCHANGED <<revoked, session, outbound, pcR, pcI, pcC, recI, recC>>
S2 == pcS = "S2" /\ pcS' = "Done"
      /\ session' = (IF session = "full" THEN "ro" ELSE session)
      /\ UNCHANGED <<store, revoked, outbound, pcR, pcI, pcC, recI, recC>>

\* ---------------- handleInbound（已信任路径 1） ----------------
I1 == pcI = "I1" /\ recI' = store
      /\ pcI' = (IF store = "absent" THEN "Rejected" ELSE "I2")
      /\ UNCHANGED <<store, revoked, session, outbound, pcR, pcS, pcC, recC>>
I2 == pcI = "I2" /\ pcI' = "I3"
      /\ store' = (IF Fixed THEN store ELSE recI)   \* 原码：Upsert(*existing) 整条回写
      /\ UNCHANGED <<revoked, session, outbound, pcR, pcS, pcC, recI, recC>>
I3 == pcI = "I3" /\ pcI' = "I4"                         \* sendServerAck：阻塞点
      /\ UNCHANGED <<store, revoked, session, outbound, pcR, pcS, pcC, recI, recC>>
I4 == pcI = "I4" /\ pcI' = "Done"
      /\ session' = (IF Fixed
                       THEN (IF store = "absent" THEN "closed" ELSE store)  \* 修复：登记时按当前信任库
                       ELSE recI)   \* 原码：用授权时的快照
      /\ UNCHANGED <<store, revoked, outbound, pcR, pcS, pcC, recI, recC>>

\* ---------------- Connect（出站） ----------------
C1 == pcC = "C1" /\ recC' = store
      /\ pcC' = (IF store = "absent" THEN "Rejected" ELSE "C2")
      /\ UNCHANGED <<store, revoked, session, outbound, pcR, pcS, pcI, recI>>
C2 == pcC = "C2" /\ pcC' = "C3"                         \* dial + 握手：阻塞点
      /\ UNCHANGED <<store, revoked, session, outbound, pcR, pcS, pcI, recI, recC>>
C3 == pcC = "C3" /\ pcC' = "C4"
      /\ store' = (IF Fixed THEN store ELSE recC)   \* 原码：Upsert(*peer) 整条回写
      /\ UNCHANGED <<revoked, session, outbound, pcR, pcS, pcI, recI, recC>>
C4 == pcC = "C4" /\ pcC' = "Done"
      /\ outbound' = (IF Fixed THEN store # "absent" ELSE TRUE)
      /\ UNCHANGED <<store, revoked, session, pcR, pcS, pcI, recI, recC>>

Done == /\ pcR = "Done" /\ pcS = "Done"
        /\ pcI \in {"Done", "Rejected"} /\ pcC \in {"Done", "Rejected"}
        /\ UNCHANGED vars

Next == R1 \/ R2 \/ R3 \/ S1 \/ S2 \/ I1 \/ I2 \/ I3 \/ I4 \/ C1 \/ C2 \/ C3 \/ C4 \/ Done

Spec == Init /\ [][Next]_vars

\* ---------------- 不变量 ----------------
TypeOK == /\ store \in {"absent", "full", "ro"}
          /\ session \in {"none", "full", "ro", "closed"}
          /\ outbound \in BOOLEAN /\ revoked \in BOOLEAN

\* INV-T1：RevokePeer 返回后，d 不在信任库、无活动会话、无出站连接。
RevokeIsFinal == (pcR = "Done") => (store = "absent" /\ session \in {"none", "closed"} /\ ~outbound)

\* INV-T2：SetPeerRole(readonly) 返回后（且未吊销），信任库与所有活动会话都是只读。
DowngradeIsFinal == (pcS = "Done" /\ pcR = "R1") => (store \in {"ro", "absent"} /\ session \in {"none", "ro", "closed"})
=============================================================================
