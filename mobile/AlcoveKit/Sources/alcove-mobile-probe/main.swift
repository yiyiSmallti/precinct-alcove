// alcove-mobile-probe runs the phone's client code (AlcoveKit) from the
// command line, so e2e/mobile_test.go can drive it against a real Alcove
// core. It keeps the phone's identity and trusted desktops in --state and
// prints one JSON object per command on stdout.
//
//   alcove-mobile-probe --state DIR [--name NAME] pair CODE
//
// --no-direct (any command) leaves out the desktop's direct addresses, so
// the connection goes through the punch or the relay. ALCOVE_STUN_SERVER
// (host:port) points the punch's STUN queries elsewhere; ALCOVE_RELAY_ONLY=1
// skips the punch, so the signaling service's relay carries the connection.
//   alcove-mobile-probe --state DIR snapshot
//   alcove-mobile-probe --state DIR go-direct             (a relayed session, replaced by a direct one)
//   alcove-mobile-probe --state DIR link CODE              (pair, no snapshot)
//   alcove-mobile-probe --state DIR account                (fetch the account grant from the first desktop)
//   alcove-mobile-probe --state DIR group                  (list the account's desktops online)
//   alcove-mobile-probe --state DIR join --device ID       (connect to one of them on the account)
//   alcove-mobile-probe --state DIR chat --workspace ID --text TEXT [--approve OUTCOME] [--timeout SECONDS]
//   alcove-mobile-probe --state DIR interrupt --workspace ID --text TEXT [--timeout SECONDS]
//   alcove-mobile-probe --state DIR dirs [--path PATH]
//   alcove-mobile-probe --state DIR create-project --dir DIR [--title NAME] [--folder NAME]
//   alcove-mobile-probe --state DIR rename-project --id ID --title NAME
//   alcove-mobile-probe --state DIR remove-project --id ID
//   alcove-mobile-probe --state DIR settings [--effort E] [--runtime KIND] [--compaction on|off] [--threshold N] [--each]
//   alcove-mobile-probe --state DIR set-model --credential ID --model MODEL
//   alcove-mobile-probe --state DIR set-context --credential ID --model MODEL --tokens N
//   alcove-mobile-probe --state DIR term-input --workspace ID --session ID [--text T]... [--key K]... [--ctrl C]...
//   alcove-mobile-probe --state DIR term-encode [--feed BYTES]... [--key K[+ctrl]]... [--char C[+alt]]... [--paste T]...
//   alcove-mobile-probe --state DIR term-resume --workspace ID --session ID [--timeout SECONDS]
import AlcoveKit
import CryptoKit
import Foundation

struct ProbeError: Error { var message: String }

struct StoredIdentity: Codable {
    var deviceId: String
    var deviceName: String
    var key: Data
}

func emit(_ obj: [String: Any]) {
    let data = try! JSONSerialization.data(withJSONObject: obj, options: [.sortedKeys])
    FileHandle.standardOutput.write(data)
    FileHandle.standardOutput.write(Data("\n".utf8))
}

func fail(_ err: Error) -> Never {
    var out: [String: Any] = ["ok": false, "error": (err as? LocalizedError)?.errorDescription ?? "\(err)"]
    if case AlcoveError.rpc(let code, let message) = err {
        out["rpcCode"] = code
        out["rpcMessage"] = message
    }
    if case AlcoveError.rejected = err { out["rejected"] = true }
    emit(out)
    exit(1)
}

var args = Array(CommandLine.arguments.dropFirst())
func option(_ name: String) -> String? {
    guard let i = args.firstIndex(of: name), i + 1 < args.count else { return nil }
    let v = args[i + 1]
    args.removeSubrange(i...(i + 1))
    return v
}

/// Every value of a repeatable option, in the order given.
func options(_ name: String) -> [String] {
    var out: [String] = []
    while let v = option(name) { out.append(v) }
    return out
}

/// Holds the first error a callback reports.
final class FailureBox: @unchecked Sendable {
    private let lock = NSLock()
    private var err: Error?
    func set(_ e: Error) { lock.lock(); if err == nil { err = e }; lock.unlock() }
    func get() -> Error? { lock.lock(); defer { lock.unlock() }; return err }
}

guard let stateDir = option("--state") else { fail(ProbeError(message: "--state is required")) }
let name = option("--name") ?? "Probe iPhone"
let noDirect: Bool = {
    guard let i = args.firstIndex(of: "--no-direct") else { return false }
    args.remove(at: i)
    return true
}()
if let s = ProcessInfo.processInfo.environment["ALCOVE_STUN_SERVER"], let colon = s.lastIndex(of: ":"),
   let port = UInt16(s[s.index(after: colon)...]) {
    Signal.stunServer = (String(s[..<colon]), port)
}
if ProcessInfo.processInfo.environment["ALCOVE_RELAY_ONLY"] == "1" {
    Signal.punchDisabled = true
    Signal.relayAfter = 0
    Signal.relayLimit = 0
}

/// code without its direct addresses (--no-direct).
func withoutAddrs(_ code: String) -> String {
    guard noDirect, let r = code.range(of: PairingInvite.prefix) else { return code }
    var b64 = String(code[r.upperBound...]).replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
    while b64.count % 4 != 0 { b64.append("=") }
    guard let raw = Data(base64Encoded: b64), var obj = try? JSONSerialization.jsonObject(with: raw) as? [String: Any] else { return code }
    obj["addrs"] = nil
    let out = try! JSONSerialization.data(withJSONObject: obj).base64EncodedString()
        .replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
    return PairingInvite.prefix + out
}
let stateURL = URL(fileURLWithPath: stateDir)
try? FileManager.default.createDirectory(at: stateURL, withIntermediateDirectories: true)
let identityURL = stateURL.appendingPathComponent("identity.json")
let desktopsURL = stateURL.appendingPathComponent("desktops.json")

func loadIdentity() -> DeviceIdentity {
    if let d = try? Data(contentsOf: identityURL), let s = try? JSONDecoder().decode(StoredIdentity.self, from: d),
       let key = try? Curve25519.Signing.PrivateKey(rawRepresentation: s.key) {
        return DeviceIdentity(deviceID: s.deviceId, deviceName: s.deviceName, signingKey: key)
    }
    let id = DeviceIdentity.generate(name: name)
    let s = StoredIdentity(deviceId: id.deviceID, deviceName: id.deviceName, key: id.signingKey.rawRepresentation)
    try! JSONEncoder().encode(s).write(to: identityURL)
    return id
}

let accountURL = stateURL.appendingPathComponent("account.json")

func loadAccount() throws -> PhoneAccount {
    guard let d = try? Data(contentsOf: accountURL), let a = try? JSONDecoder().decode(PhoneAccount.self, from: d) else {
        throw ProbeError(message: "no account: run account first")
    }
    return a
}

func loadDesktops() -> [TrustedDesktop] {
    guard let d = try? Data(contentsOf: desktopsURL) else { return [] }
    return (try? TrustStore.decode(d)) ?? []
}

func saveDesktops(_ list: [TrustedDesktop]) {
    try! TrustStore.encode(list).write(to: desktopsURL)
}

func connectFirst(_ local: DeviceIdentity) async throws -> RemoteSession {
    var list = loadDesktops()
    guard var desk = list.first else { throw ProbeError(message: "no paired desktop") }
    if noDirect { desk.directAddrs = [] }
    let (updated, session) = try await Connector.connect(desk, local: local)
    list[0] = updated
    saveDesktops(list)
    return session
}

func transportJSON(_ t: TransportKind) -> [String: Any] {
    switch t {
    case .direct(let a): return ["kind": "direct", "addr": a]
    case .relay(let a): return ["kind": "relay", "addr": a]
    case .punched(let a): return ["kind": "punched", "addr": a]
    case .alcoveRelay(let u): return ["kind": "alcove-relay", "addr": u]
    case .demo: return ["kind": "demo"]
    }
}

func settingsJSON(_ snap: RemoteSnapshot) -> [String: Any] {
    let s = snap.settings
    return ["effort": s.reasoningEffort, "runtime": s.defaultRuntime, "compactionOff": s.compactionOff,
            "threshold": s.compactionThreshold, "defaultCredential": s.defaultCredential,
            "credential": snap.currentCredential?.id ?? "", "model": snap.currentModel?.model ?? "",
            "context": snap.currentModel?.context ?? 0, "limit": snap.currentModel?.limit ?? 0]
}

func modelJSON(_ m: ModelChoice) -> [String: Any] {
    ["credential": m.credential, "model": m.model, "efforts": m.efforts ?? [], "window": m.window ?? 0,
     "max": m.max ?? 0, "context": m.context ?? 0, "sizes": m.sizes ?? [], "limit": m.limit,
     "sizeNames": (m.sizes ?? []).map { m.sizeName($0) }]
}

func rowJSON(_ r: TranscriptRow) -> [String: Any] {
    ["kind": r.kind.rawValue, "text": r.text, "toolName": r.toolName, "args": r.args,
     "result": r.result, "isError": r.isError, "done": r.done, "streaming": r.streaming]
}

/// The sessions the desktop's runtimes are running.
func runningSessions(_ snap: RemoteSnapshot) -> Set<String> {
    Set((snap.runningRuntimes ?? []).flatMap(\.running))
}

/// Collects notifications on a queue the probe can wait on.
final class Inbox: @unchecked Sendable {
    private let lock = NSLock()
    private var items: [RemoteNotification] = []
    private var waiter: CheckedContinuation<RemoteNotification?, Never>?
    /// Numbers the waits: a wait's timer ends that wait only, not a later
    /// one (a wait that got a notification early leaves its timer running).
    private var waits = 0

    func push(_ n: RemoteNotification) {
        lock.lock()
        if let w = waiter { waiter = nil; lock.unlock(); w.resume(returning: n); return }
        items.append(n)
        lock.unlock()
    }

    func close() {
        lock.lock()
        let w = waiter; waiter = nil
        lock.unlock()
        w?.resume(returning: nil)
    }

    func next(timeout: TimeInterval) async -> RemoteNotification? {
        await withCheckedContinuation { (c: CheckedContinuation<RemoteNotification?, Never>) in
            lock.lock()
            if !items.isEmpty { let n = items.removeFirst(); lock.unlock(); c.resume(returning: n); return }
            waiter = c
            waits += 1
            let wait = waits
            lock.unlock()
            DispatchQueue.global().asyncAfter(deadline: .now() + timeout) { [weak self] in
                guard let self else { return }
                self.lock.lock()
                guard self.waits == wait, let w = self.waiter else { self.lock.unlock(); return }
                self.waiter = nil
                self.lock.unlock()
                w.resume(returning: nil)
            }
        }
    }
}

guard let command = args.first else { fail(ProbeError(message: "missing command")) }
args.removeFirst()
let local = loadIdentity()

do {
    switch command {
    case "pair":
        guard let code = args.first else { throw ProbeError(message: "pair needs a code") }
        let (desk, session) = try await Connector.pair(code: withoutAddrs(code), local: local)
        var list = loadDesktops().filter { $0.deviceID != desk.deviceID }
        list.append(desk)
        saveDesktops(list)
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "deviceId": desk.deviceID, "deviceName": desk.deviceName,
              "fingerprint": desk.fingerprint, "safetyNumber": desk.safetyNumber,
              "transport": transportJSON(session.transport), "phoneId": local.deviceID,
              "phoneFingerprint": local.fingerprint, "role": snap.role,
              "workspaces": snap.workspaces.map { ["id": $0.id, "name": $0.name] }])

    case "link":
        guard let code = args.first else { throw ProbeError(message: "link needs a code") }
        let (desk, session) = try await Connector.pair(code: withoutAddrs(code), local: local)
        var list = loadDesktops().filter { $0.deviceID != desk.deviceID }
        list.append(desk)
        saveDesktops(list)
        session.close()
        emit(["ok": true, "deviceId": desk.deviceID, "phoneId": local.deviceID, "transport": transportJSON(session.transport)])

    case "account":
        let session = try await connectFirst(local)
        let g = try await session.accountGrant()
        session.close()
        guard let desk = loadDesktops().first else { throw ProbeError(message: "no paired desktop") }
        if let a = PhoneAccount(g, from: desk, local: local) {
            try JSONEncoder().encode(a).write(to: accountURL)
            emit(["ok": true, "granted": true, "account": a.label, "accountKey": a.accountKey])
        } else {
            try? FileManager.default.removeItem(at: accountURL)
            emit(["ok": true, "granted": false, "reason": g.reason ?? ""])
        }

    case "group":
        let a = try loadAccount()
        let members = try await AccountGroup.list(signalURL: a.signalURL ?? "", secrets: a.groupSecrets)
        emit(["ok": true, "members": members.map { ["deviceId": $0.deviceID, "name": $0.name] }])

    case "join":
        guard let id = option("--device") else { throw ProbeError(message: "join needs --device") }
        let a = try loadAccount()
        let members = try await AccountGroup.list(signalURL: a.signalURL ?? "", secrets: a.groupSecrets)
        guard let m = members.first(where: { $0.deviceID == id }) else { throw ProbeError(message: "\(id) is not in the group") }
        let (desk, session) = try await Connector.join(m, account: a, local: local)
        session.close()
        var list = loadDesktops().filter { $0.deviceID != desk.deviceID }
        list.append(desk)
        saveDesktops(list)
        emit(["ok": true, "deviceId": desk.deviceID, "deviceName": desk.deviceName, "transport": transportJSON(session.transport)])

    case "go-direct":
        // With ALCOVE_RELAY_ONLY=1: a relayed session, then a direct one
        // beside it, which carries on after the relayed one is retired.
        let relayed = try await connectFirst(local)
        guard relayed.transport.isRelayed else { throw ProbeError(message: "not relayed: \(relayed.transport)") }
        var desk = loadDesktops()[0]
        if noDirect { desk.directAddrs = [] }
        let direct = try await Connector.connectDirectOnly(local: local, to: desk)
        _ = try await relayed.snapshot()
        relayed.retire(grace: 0)
        while relayed.isOpen { try await Task.sleep(nanoseconds: 20_000_000) }
        let after = try await direct.snapshot()
        direct.close()
        emit(["ok": true, "transport": transportJSON(direct.transport), "role": after.role, "device": after.device.deviceName])
    case "snapshot":
        let session = try await connectFirst(local)
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "transport": transportJSON(session.transport), "role": snap.role,
              "device": snap.device.deviceName,
              "workspaces": snap.workspaces.map { ["id": $0.id, "name": $0.name] },
              "tasks": snap.tasks.mapValues { $0.map { ["id": $0.id, "title": $0.title, "runtime": $0.runtimeKind, "isTerminal": $0.isTerminal, "program": $0.terminal?.program ?? ""] } },
              "terminalSessions": (snap.terminalSessions ?? []).map {
                  ["workspaceId": $0.workspaceId, "sessionId": $0.sessionId, "program": $0.program,
                   "status": $0.status, "alive": $0.alive, "ready": $0.ready,
                   "needsTerminal": $0.needsTerminal ?? false, "why": $0.why ?? "",
                   "unreadable": $0.unreadable ?? "", "cols": $0.cols ?? 0, "rows": $0.rows ?? 0,
                   "hasHistory": $0.hasHistory ?? false]
              },
              "pendingApprovals": (snap.pendingApprovals ?? []).map {
                  ["requestId": $0.request.requestId, "sessionId": $0.request.sessionId,
                   "tool": $0.request.toolName, "reason": $0.request.shownReason]
              },
              "runtimes": (snap.availableRuntimes ?? []).map { ["kind": $0.kind, "ready": $0.ready] },
              "credentials": snap.credentials.map { ["id": $0.id, "label": $0.label] },
              "models": snap.models.map { modelJSON($0) },
              "settings": settingsJSON(snap)])

    case "dirs":
        let path = option("--path")
        let session = try await connectFirst(local)
        let l = try await session.dirs(path: path)
        session.close()
        emit(["ok": true, "path": l.path, "parent": l.parent ?? "", "home": l.home, "truncated": l.truncated ?? false,
              "dirs": l.dirs.map { ["name": $0.name, "path": $0.path, "workspace": $0.workspace ?? ""] },
              "crumbs": l.crumbs.map { ["name": $0.name, "path": $0.path] },
              "places": l.places.map { ["name": $0.name, "path": $0.path] }])

    case "create-project":
        guard let dir = option("--dir") else { throw ProbeError(message: "create-project needs --dir") }
        let name = option("--title") ?? ""
        let session = try await connectFirst(local)
        let w = try await session.createWorkspace(name: name, dir: dir, newFolder: option("--folder"))
        session.close()
        emit(["ok": true, "workspace": ["id": w.id, "name": w.name, "dir": w.dir]])

    case "rename-project":
        guard let id = option("--id"), let name = option("--title") else { throw ProbeError(message: "rename-project needs --id and --title") }
        let session = try await connectFirst(local)
        try await session.renameWorkspace(id: id, name: name)
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "workspaces": snap.workspaces.map { ["id": $0.id, "name": $0.name] }])

    case "remove-project":
        guard let id = option("--id") else { throw ProbeError(message: "remove-project needs --id") }
        let session = try await connectFirst(local)
        try await session.removeWorkspace(id: id)
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "workspaces": snap.workspaces.map { ["id": $0.id, "name": $0.name] }])

    case "settings":
        let effort = option("--effort"), runtime = option("--runtime")
        let compaction = option("--compaction"), threshold = option("--threshold").flatMap { Int($0) }
        var changes: [@Sendable (DesktopSettings) -> DesktopSettings] = []
        if let effort { changes.append { $0.withEffort(effort) } }
        if let runtime { changes.append { $0.withDefaultRuntime(runtime) } }
        if compaction != nil || threshold != nil {
            changes.append { s in
                let cur = s.compactionThreshold == 0 ? DesktopSettings.defaultThreshold : s.compactionThreshold
                return s.withCompaction(off: compaction.map { $0 == "off" } ?? s.compactionOff, threshold: threshold ?? cur)
            }
        }
        let session = try await connectFirst(local)
        if args.contains("--each") {
            // One write per change, all at once, as quick taps on the
            // phone's controls send them.
            try await withThrowingTaskGroup(of: Void.self) { g in
                for c in changes { g.addTask { try await session.updateSettings(c) } }
                try await g.waitForAll()
            }
        } else {
            try await session.updateSettings { s in changes.reduce(s) { $1($0) } }
        }
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "settings": settingsJSON(snap)])

    case "set-model":
        guard let cred = option("--credential"), let model = option("--model") else { throw ProbeError(message: "set-model needs --credential and --model") }
        let session = try await connectFirst(local)
        try await session.setModel(credentialID: cred, model: model)
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "settings": settingsJSON(snap)])

    case "set-context":
        guard let cred = option("--credential"), let model = option("--model"), let tokens = option("--tokens").flatMap({ Int($0) }) else {
            throw ProbeError(message: "set-context needs --credential, --model and --tokens")
        }
        let session = try await connectFirst(local)
        try await session.setContext(credentialID: cred, model: model, tokens: tokens)
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "models": snap.models.map { modelJSON($0) }, "settings": settingsJSON(snap)])

    case "chat":
        guard let ws = option("--workspace"), let text = option("--text") else {
            throw ProbeError(message: "chat needs --workspace and --text")
        }
        let approve = option("--approve") ?? "allowed-once"
        let timeout = Double(option("--timeout") ?? "120") ?? 120
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }

        // Snapshots answered late, as the app may see them: one asked for
        // before the approval came, one while it was open.
        var pending = PendingRequests()
        let markBefore = pending.mark
        let snapBefore = try await session.snapshot()
        var markOpen = 0
        var snapOpen: RemoteSnapshot?
        var keptNew = false
        let sent = try await session.send(workspaceID: ws, sessionID: nil, text: text)
        let live = TranscriptSession(id: sent.sessionId)
        var approvals: [[String: Any]] = []
        var events = 0
        var sawRunning = false
        // Everything heard, to fold again after the saved copy as the app
        // does for a conversation opened after it finished.
        var heard: [(String, JSONValue)] = []
        var runningWhileAsked: Bool?
        let deadline = Date().addingTimeInterval(timeout)
        waitLoop: while Date() < deadline {
            guard let n = await inbox.next(timeout: deadline.timeIntervalSinceNow) else { break }
            switch n {
            case .event(let e):
                events += 1
                heard.append((e.method, e.params))
                live.apply(method: e.method, params: e.params)
                if live.running { sawRunning = true }
                if sawRunning, !live.running, live.status == "idle" { break waitLoop }
            case .approvalNew(let pa) where pa.request.sessionId == sent.sessionId:
                pending.opened(pa)
                if runningWhileAsked == nil {
                    var late = pending
                    late.apply(snapBefore, mark: markBefore)
                    keptNew = late.approvals.contains { $0.id == pa.id }
                    markOpen = pending.mark
                    let snap = try await session.snapshot()
                    snapOpen = snap
                    runningWhileAsked = runningSessions(snap).contains(sent.sessionId)
                }
                try await session.answerApproval(requestID: pa.request.requestId, outcome: approve)
                pending.resolved(pa.id)
                approvals.append(["tool": pa.request.toolName, "reason": pa.request.shownReason,
                                  "workspaceId": pa.workspaceId, "outcome": approve])
            case .approvalResolved(let id):
                pending.resolved(id)
            case .questionNew(let pq) where pq.request.sessionId == sent.sessionId:
                let answers = pq.request.questions.map { q in
                    QuestionAnswer(id: q.id, selected: q.options?.first.map { [$0.label] } ?? [])
                }
                try await session.answerQuestion(requestID: pq.request.requestId, answers: answers)
            default:
                break
            }
        }
        // The desktop saves the transcript in the background when the turn
        // ends; wait for it to show up with the reply.
        var saved: TranscriptResponse?
        for _ in 0..<40 {
            let t = try await session.transcript(workspaceID: ws, taskID: sent.sessionId)
            if t.found, (t.snapshot.entries ?? []).contains(where: { $0.kind == "assistant" }) { saved = t; break }
            try await Task.sleep(nanoseconds: 250_000_000)
        }
        let restored = TranscriptSession(id: sent.sessionId)
        let replayed = TranscriptSession(id: sent.sessionId)
        if let s = saved {
            restored.restore(s.snapshot)
            replayed.restore(s.snapshot)
            for (m, p) in heard { replayed.apply(method: m, params: p) }
        }
        // Reply chunks come from the bridge (session.live) or, from older
        // runtimes, as unsaved events.
        let chunks = heard.filter { m, p in
            m == "session.live" ? p["kind"].string == "chunk" : p["event"]["type"].string == "assistant/live-chunk"
        }.count
        let kinds = Dictionary(heard.map { m, p in (m == "session.event" ? p["event"]["type"].string : m + ":" + p["kind"].string, 1) }, uniquingKeysWith: +)
        let snap = try await session.snapshot()
        session.close()
        // The snapshot from while the approval was open, answered after it
        // was: it must not bring the approval back.
        let asked = snapOpen.map { s in (s.pendingApprovals ?? []).filter { $0.request.sessionId == sent.sessionId }.map(\.id) } ?? []
        var late = pending
        if let s = snapOpen { late.apply(s, mark: markOpen) }
        emit(["ok": true, "sessionId": sent.sessionId, "runtimeId": sent.runtimeId,
              "pendingKeptNew": keptNew, "pendingStaleHadIt": !asked.isEmpty,
              "pendingBroughtBack": late.approvals.contains { asked.contains($0.id) },
              "transport": transportJSON(session.transport), "events": events,
              "finishedIdle": sawRunning && live.status == "idle",
              "approvals": approvals, "live": live.rows.map(rowJSON),
              "saved": restored.rows.map(rowJSON), "savedFound": saved != nil,
              "replayed": replayed.rows.map(rowJSON), "liveChunks": chunks, "heard": kinds,
              "runningWhileAsked": runningWhileAsked ?? false,
              "runningAfter": runningSessions(snap).contains(sent.sessionId),
              "taskListed": (snap.tasks[ws] ?? []).contains { $0.id == sent.sessionId }])

    case "interrupt":
        // A turn whose runtime goes away mid-call: when its approval comes
        // the probe prints "asked" and waits; the test kills the runtime.
        // Then it settles the conversation as the app does: the statuses
        // heard, corrected by a snapshot.
        guard let ws = option("--workspace"), let text = option("--text") else {
            throw ProbeError(message: "interrupt needs --workspace and --text")
        }
        let timeout = Double(option("--timeout") ?? "120") ?? 120
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }
        let sent = try await session.send(workspaceID: ws, sessionID: nil, text: text)
        let sid = sent.sessionId
        let fold = TranscriptSession(id: sid)
        var statuses = SessionStatuses()
        var asked = false, exited = false, stoppedHeard = false, owned = false
        func take(_ e: RuntimeEventPush) {
            statuses.ran(TranscriptSession.sessionOf(e.params), on: e.runtimeID)
            if e.method == "session.status" {
                let s = TranscriptSession.sessionOf(e.params)
                statuses.note(s, e.params["status"].string)
                if exited, s == sid, e.params["status"].string != "running" { stoppedHeard = true }
            }
            fold.apply(method: e.method, params: e.params)
        }
        let deadline = Date().addingTimeInterval(timeout)
        while !exited, Date() < deadline {
            guard let n = await inbox.next(timeout: deadline.timeIntervalSinceNow) else { break }
            switch n {
            case .event(let e):
                take(e)
            case .approvalNew(let pa) where pa.request.sessionId == sid && !asked:
                asked = true
                print("asked")
                fflush(stdout)
            case .runtimeExit(let x):
                exited = asked
                // As the app: only the exited runtime's conversations.
                owned = statuses.runs(sid, on: x.runtimeId)
                if owned { fold.exited() }
            default:
                break
            }
        }
        guard exited else { throw ProbeError(message: asked ? "the runtime did not exit" : "no approval came") }
        // Anything the runtime said on its way out.
        while let n = await inbox.next(timeout: 1) {
            if case .event(let e) = n { take(e) }
        }
        let before = fold.busy
        let mark = statuses.mark
        let snap = try await session.snapshot()
        let stopped = statuses.reconcile(snap, mark: mark)
        if stopped.contains(sid) { fold.stopped() }
        session.close()
        emit(["ok": true, "sessionId": sid, "stoppedHeard": stoppedHeard, "owned": owned, "busyBefore": before,
              "busyAfter": fold.busy, "status": statuses[sid] ?? "", "live": fold.rows.map(rowJSON)])

    case "term-send":
        guard let ws = option("--workspace"), let sid = option("--session"), let text = option("--text") else {
            throw ProbeError(message: "term-send needs --workspace, --session and --text")
        }
        let approve = option("--approve") ?? "allowed-once"
        let choice = option("--choice")
        let expectNeeds = args.contains("--expect-needs-terminal")
        let expectExit = args.contains("--expect-exit")
        let watchOnExit = args.contains("--watch-on-exit")
        var exitWatch: TerminalWatchResponse?
        let timeout = Double(option("--timeout") ?? "30") ?? 30
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }

        let before = try await session.transcript(workspaceID: ws, taskID: sid)
        let beforeSeq = before.found ? before.snapshot.seq : 0

        let sent = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        let fold = TranscriptSession(id: sid)
        if before.found { fold.restore(before.snapshot, alive: true) }
        var approvals: [[String: Any]] = []
        var resolvedApprovals: [String] = []
        var questionsAnswered: [[String: Any]] = []
        var resolvedQuestions: [String] = []
        var updates = 0
        var lastInfo: TerminalSessionInfo?
        var sawRunning = false
        var sawNewReply = false
        let deadline = Date().addingTimeInterval(timeout)
        waitTerm: while Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            switch n {
            case .terminalUpdate(let u) where u.sessionId == sid:
                updates += 1
                lastInfo = u.info
                if u.info.status == "running" { sawRunning = true }
                if let snap = u.snapshot {
                    fold.restore(snap, alive: TranscriptSession.callsLive(alive: u.info.alive, status: u.info.status))
                    if snap.seq > beforeSeq,
                       (snap.entries ?? []).contains(where: { $0.kind == "assistant" && ($0.text ?? "").contains(text) || ($0.text ?? "").contains("再见") }) {
                        sawNewReply = true
                    }
                }
                if expectNeeds, u.info.needsTerminal == true { break waitTerm }
                if expectExit, !u.info.alive {
                    // As the phone opening the raw screen the moment it
                    // hears of the exit: one read, no retry.
                    if watchOnExit { exitWatch = try await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true).value }
                    break waitTerm
                }
                if !expectNeeds, !expectExit, (sawRunning || sawNewReply), u.info.status == "idle", sawNewReply {
                    break waitTerm
                }
            case .approvalNew(let pa) where pa.request.sessionId == sid:
                try await session.answerApproval(requestID: pa.request.requestId, outcome: approve)
                approvals.append(["requestId": pa.request.requestId, "tool": pa.request.toolName,
                                  "reason": pa.request.shownReason, "outcome": approve])
            case .approvalResolved(let id):
                resolvedApprovals.append(id)
            case .questionNew(let pq) where pq.request.sessionId == sid:
                let answers = pq.request.questions.map { q in
                    let pick = choice.map { [$0] } ?? (q.options?.first.map { [$0.label] } ?? [])
                    return QuestionAnswer(id: q.id, selected: pick)
                }
                try await session.answerQuestion(requestID: pq.request.requestId, answers: answers)
                questionsAnswered.append(["requestId": pq.request.requestId, "count": pq.request.questions.count])
            case .questionResolved(let id):
                resolvedQuestions.append(id)
            default:
                break
            }
        }
        let saved = try await session.transcript(workspaceID: ws, taskID: sid)
        let restored = TranscriptSession(id: sid)
        if saved.found { restored.restore(saved.snapshot, alive: TranscriptSession.callsLive(alive: lastInfo?.alive ?? false, status: lastInfo?.status)) }
        session.close()
        var exitScreen = ""
        if let w = exitWatch {
            let screen = TerminalScreen(cols: max(w.cols, 1), rows: max(w.rows, 1))
            if let d = w.data { screen.feed(d) }
            exitScreen = screen.plainText
        }
        emit(["ok": true, "sessionId": sent.sessionId, "runtimeId": sent.runtimeId,
              "exitWatched": exitWatch != nil, "exitWatchAlive": exitWatch?.alive ?? false, "exitWatchText": exitScreen,
              "transport": transportJSON(session.transport),
              "updates": updates, "sawRunning": sawRunning,
              "status": lastInfo?.status ?? "", "alive": lastInfo?.alive ?? false,
              "needsTerminal": lastInfo?.needsTerminal ?? false, "why": lastInfo?.why ?? "",
              "approvals": approvals, "resolvedApprovals": resolvedApprovals,
              "questions": questionsAnswered, "resolvedQuestions": resolvedQuestions,
              "live": fold.rows.map(rowJSON), "saved": restored.rows.map(rowJSON),
              "savedFound": saved.found])

    case "term-cancel":
        guard let ws = option("--workspace"), let sid = option("--session"), let text = option("--text") else {
            throw ProbeError(message: "term-cancel needs --workspace, --session and --text")
        }
        let timeout = Double(option("--timeout") ?? "30") ?? 30
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }
        // With --wait-call, stops only once the turn's call shows, as one
        // stopped between a call and its output.
        let waitCall = args.contains("--wait-call")
        _ = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        // The conversation as the app keeps it: each pushed snapshot
        // restored, each status-only update settled (TaskTranscript).
        let fold = TranscriptSession(id: sid)
        var lastInfo: TerminalSessionInfo?
        var lastSnap: TranscriptSnapshot?
        func take(_ u: TerminalUpdatePush) {
            lastInfo = u.info
            let live = TranscriptSession.callsLive(alive: u.info.alive, status: u.info.status)
            if let snap = u.snapshot {
                lastSnap = snap
                fold.restore(snap, alive: live)
            } else if !live {
                fold.stopped(alive: u.info.alive)
            }
            fold.status = u.info.status
        }
        var cancelled = false
        var sawRunning = false
        var finishedIdle = false
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            if case .terminalUpdate(let u) = n, u.sessionId == sid {
                take(u)
                let called = !waitCall || fold.rows.contains { $0.kind == .tool && !$0.done }
                if u.info.status == "running" && !cancelled && called {
                    sawRunning = true
                    cancelled = try await session.cancel(workspaceID: ws, sessionID: sid)
                } else if sawRunning && u.info.status == "idle" {
                    finishedIdle = true
                    break
                }
            }
        }
        // What the desktop says on the way out of the turn.
        while let n = await inbox.next(timeout: 1) {
            if case .terminalUpdate(let u) = n, u.sessionId == sid { take(u) }
        }
        // Reopened (or the app relaunched): the saved transcript restored as
        // TaskTranscript.finishLoad does.
        let saved = try await session.transcript(workspaceID: ws, taskID: sid)
        let reloaded = TranscriptSession(id: sid)
        let live = TranscriptSession.callsLive(alive: lastInfo?.alive ?? false, status: lastInfo?.status)
        if saved.found { reloaded.restore(saved.snapshot, alive: live) }
        reloaded.status = lastInfo?.status ?? ""
        // The same transcript as a desktop that left the stopped call open
        // sends it: the phone must still not show the turn running, from
        // the turn's end notice after the call even while the session
        // counts as live (legacyBusy), and from the idle status when the
        // notice is not read yet either (staleBusy).
        var legacyBusy = false, staleBusy = false
        if var old = saved.found ? saved.snapshot : lastSnap {
            old.entries = old.entries?.map { d in
                var d = d
                if d.kind == "tool", d.isError == true, (d.result ?? "").contains("中断") {
                    d.done = false; d.isError = false; d.result = nil
                }
                return d
            }
            let legacy = TranscriptSession(id: sid)
            legacy.restore(old, alive: true)
            legacy.status = lastInfo?.status ?? ""
            legacyBusy = legacy.busy
            old.entries = old.entries?.filter { $0.kind != "notice" }
            let stale = TranscriptSession(id: sid)
            stale.restore(old, alive: live)
            stale.status = lastInfo?.status ?? ""
            staleBusy = stale.busy
        }
        session.close()
        emit(["ok": true, "sawRunning": sawRunning, "cancelled": cancelled, "finishedIdle": finishedIdle,
              "status": lastInfo?.status ?? "", "alive": lastInfo?.alive ?? false,
              "busyAfter": fold.busy, "reloadBusy": reloaded.busy, "legacyBusy": legacyBusy, "staleBusy": staleBusy,
              "live": fold.rows.map(rowJSON), "saved": reloaded.rows.map(rowJSON), "savedFound": saved.found])

    case "term-watch":
        guard let ws = option("--workspace"), let sid = option("--session") else {
            throw ProbeError(message: "term-watch needs --workspace and --session")
        }
        let sendText = option("--send")
        let expectSub = option("--expect")
        let timeout = Double(option("--timeout") ?? "20") ?? 20
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }

        let initial = try await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true).value
        let screen = TerminalScreen(cols: max(initial.cols, 1), rows: max(initial.rows, 1))
        if let d = initial.data { screen.feed(d) }
        let initialText = screen.plainText
        var frames = 0
        var lastSeq = initial.seq
        var exitedSeen = false
        if let text = sendText {
            _ = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        }
        if expectSub != nil {
            let deadline = Date().addingTimeInterval(timeout)
            while Date() < deadline {
                if let sub = expectSub, screen.plainText.contains(sub), (sendText == nil || frames > 0) {
                    break
                }
                guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
                if case .terminalFrame(let f) = n, f.sessionId == sid, f.seq > lastSeq {
                    lastSeq = f.seq
                    frames += 1
                    if f.cols > 0 && f.rows > 0 { screen.resize(cols: f.cols, rows: f.rows) }
                    if let d = f.data { screen.feed(d) }
                    if f.exited == true { exitedSeen = true }
                    if let sub = expectSub, screen.plainText.contains(sub) { break }
                }
            }
        }
        _ = try? await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: false).value
        let finalText = screen.plainText
        session.close()
        emit(["ok": true, "transport": transportJSON(session.transport),
              "alive": initial.alive, "cols": initial.cols, "rows": initial.rows,
              "initialSeq": initial.seq, "lastSeq": lastSeq, "frames": frames,
              "exitedSeen": exitedSeen, "initialText": initialText, "finalText": finalText])

    case "term-leave":
        // Leaves the raw screen before its first watch is answered, --count
        // times: each watch goes out with its unwatch right behind it. Then
        // the turn of --text puts output on the terminal; no frame may come.
        guard let ws = option("--workspace"), let sid = option("--session"), let text = option("--text") else {
            throw ProbeError(message: "term-leave needs --workspace, --session and --text")
        }
        let count = Int(option("--count") ?? "20") ?? 20
        let timeout = Double(option("--timeout") ?? "30") ?? 30
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }
        var superseded = 0
        for _ in 0..<count {
            let watching = session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true)
            let leaving = session.watchTerminal(workspaceID: ws, sessionID: sid, watch: false)
            if (try? await watching.value) == nil { superseded += 1 }
            _ = try await leaving.value
        }
        _ = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        var frames = 0
        var replied = false
        var deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            switch n {
            case .terminalFrame(let f) where f.sessionId == sid:
                frames += 1
            case .terminalUpdate(let u) where u.sessionId == sid && !replied:
                if (u.snapshot?.entries ?? []).contains(where: { $0.kind == "assistant" && ($0.text ?? "").contains(text) }) {
                    // A watcher left behind sends a frame every 60ms of
                    // change; give it time to show.
                    replied = true
                    deadline = Date().addingTimeInterval(1)
                }
            default:
                break
            }
        }
        session.close()
        emit(["ok": true, "frames": frames, "replied": replied, "superseded": superseded])

    case "term-reopen":
        // Closes the raw screen and opens it again before either is
        // answered: watch, unwatch, watch, in that order. Then the turn of
        // --text puts output on the terminal; the reopened screen must get
        // frames.
        guard let ws = option("--workspace"), let sid = option("--session"), let text = option("--text") else {
            throw ProbeError(message: "term-reopen needs --workspace, --session and --text")
        }
        let timeout = Double(option("--timeout") ?? "30") ?? 30
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }
        var gate = TerminalFrameGate()
        let first = session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true)
        let leaving = session.watchTerminal(workspaceID: ws, sessionID: sid, watch: false)
        gate.begin()
        let reopened = session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true)
        _ = try? await first.value
        _ = try await leaving.value
        let answer = try await reopened.value
        var frames = 0
        // Frames that came meanwhile were the gate's to keep or drop.
        while let n = await inbox.next(timeout: 0.05) {
            if case .terminalFrame(let f) = n, f.sessionId == sid, gate.frame(f) != nil { frames += 1 }
        }
        frames += gate.answer(answer).count
        _ = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        var replied = false
        var deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            switch n {
            case .terminalFrame(let f) where f.sessionId == sid:
                if gate.frame(f) != nil { frames += 1 }
            case .terminalUpdate(let u) where u.sessionId == sid && !replied:
                if (u.snapshot?.entries ?? []).contains(where: { $0.kind == "assistant" && ($0.text ?? "").contains(text) }) {
                    replied = true
                    deadline = Date().addingTimeInterval(1)
                }
            default:
                break
            }
        }
        _ = try? await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: false).value
        session.close()
        emit(["ok": true, "frames": frames, "replied": replied, "alive": answer.alive])

    case "term-rewatch":
        // Watches while output flows, then watches again (as a reconnect
        // does): frames of the first watch still coming after the second
        // was sent must be dropped, and the second watch's frames shown.
        // --text is a slow turn (慢) that prints for a few seconds.
        guard let ws = option("--workspace"), let sid = option("--session"), let text = option("--text") else {
            throw ProbeError(message: "term-rewatch needs --workspace, --session and --text")
        }
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }
        var gate = TerminalFrameGate()
        gate.begin()
        _ = gate.answer(try await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true).value)
        _ = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        var firstFrames = 0
        var deadline = Date().addingTimeInterval(10)
        while firstFrames < 3, Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            if case .terminalFrame(let f) = n, f.sessionId == sid, gate.frame(f) != nil { firstFrames += 1 }
        }
        // The second watch, answered on its own task while frames keep
        // coming in, as the app takes them.
        final class Answer: @unchecked Sendable {
            let lock = NSLock()
            var result: Result<TerminalWatchResponse, Error>?
        }
        let box = Answer()
        gate.begin()
        let second = session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true)
        Task {
            let r: Result<TerminalWatchResponse, Error>
            do { r = .success(try await second.value) } catch { r = .failure(error) }
            box.lock.withLock { box.result = r }
        }
        var answered = false
        var fresh = 0, waited = 0
        deadline = Date().addingTimeInterval(10)
        while Date() < deadline {
            if !answered {
                if let r = box.lock.withLock({ box.result }) {
                    answered = true
                    waited = gate.answer(try r.get()).count
                    deadline = Date().addingTimeInterval(1.5)
                }
            }
            guard let n = await inbox.next(timeout: 0.02) else { continue }
            if case .terminalFrame(let f) = n, f.sessionId == sid, gate.frame(f) != nil, answered { fresh += 1 }
        }
        // Let the slow turn finish before the next step.
        var replied = false
        deadline = Date().addingTimeInterval(15)
        while !replied, Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            if case .terminalUpdate(let u) = n, u.sessionId == sid,
               (u.snapshot?.entries ?? []).contains(where: { $0.kind == "assistant" && ($0.text ?? "").contains(text) }) {
                replied = true
            }
        }
        _ = try? await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: false).value
        session.close()
        emit(["ok": true, "answered": answered, "firstFrames": firstFrames, "foreign": gate.foreign,
              "waitedFrames": waited, "freshFrames": fresh, "replied": replied])

    case "term-reload":
        // Two loads of a terminal conversation overlap and the older one's
        // answer comes last: it must not put back what the newer replaced.
        // Loads are taken as TaskTranscript takes them (TranscriptLoadGate);
        // the older answer is held here as a slow network would hold it.
        guard let ws = option("--workspace"), let sid = option("--session"), let text = option("--text") else {
            throw ProbeError(message: "term-reload needs --workspace, --session and --text")
        }
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }
        var loads = TranscriptLoadGate()
        let fold = TranscriptSession(id: sid)
        func answer(_ token: Int, _ r: TranscriptResponse) -> Bool {
            guard let replace = loads.answer(token, seq: r.found ? r.snapshot.seq : nil, shown: fold.lastSeq) else { return false }
            if replace, r.found { fold.restore(r.snapshot) }
            return true
        }
        let opened = loads.begin()
        _ = answer(opened, try await session.transcript(workspaceID: ws, taskID: sid))
        let older = loads.begin()
        let olderAnswer = try await session.transcript(workspaceID: ws, taskID: sid)
        _ = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        // The reply comes with a snapshot; the turn's end (idle) may come
        // apart, with the Stop hook.
        var replied = false, idle = false
        let deadline = Date().addingTimeInterval(20)
        while !(replied && idle), Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            if case .terminalUpdate(let u) = n, u.sessionId == sid {
                if (u.snapshot?.entries ?? []).contains(where: { $0.kind == "assistant" && ($0.text ?? "").contains(text) }) {
                    replied = true
                }
                idle = replied && u.info.status == "idle"
            }
        }
        let newer = loads.begin()
        let newerAnswer = try await session.transcript(workspaceID: ws, taskID: sid)
        let newerTaken = answer(newer, newerAnswer)
        let shows = { fold.rows.contains { $0.kind == .assistant && $0.text.contains(text) } }
        let afterNewer = shows()
        let olderTaken = answer(older, olderAnswer)
        session.close()
        emit(["ok": true, "replied": replied, "newerTaken": newerTaken, "olderTaken": olderTaken,
              "afterNewer": afterNewer, "afterOlder": shows(),
              "olderSeq": olderAnswer.snapshot.seq, "newerSeq": newerAnswer.snapshot.seq])

    case "term-reconnect":
        // The phone drops its connection and connects again at once, and
        // watches the raw screen on the new one before the desktop has
        // cleaned up after the old one: that cleanup must leave the new
        // connection's watcher alone, so the screen keeps getting frames.
        guard let ws = option("--workspace"), let sid = option("--session"), let text = option("--text") else {
            throw ProbeError(message: "term-reconnect needs --workspace, --session and --text")
        }
        let settle = Double(option("--settle") ?? "2") ?? 2
        let old = try await connectFirst(local)
        _ = try await old.watchTerminal(workspaceID: ws, sessionID: sid, watch: true).value
        old.close()
        let session = try await connectFirst(local)
        let inbox = Inbox()
        session.onNotification { inbox.push($0) }
        session.onClose { _ in inbox.close() }
        var gate = TerminalFrameGate()
        gate.begin()
        let answerNew = try await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true).value
        var frames = gate.answer(answerNew).count
        // Until the old connection's cleanup has surely run.
        let settleEnd = Date().addingTimeInterval(settle)
        while Date() < settleEnd {
            if let n = await inbox.next(timeout: max(0.05, settleEnd.timeIntervalSinceNow)),
               case .terminalFrame(let f) = n, f.sessionId == sid, gate.frame(f) != nil { frames += 1 }
        }
        let before = frames
        _ = try await session.send(workspaceID: ws, sessionID: sid, text: text)
        var replied = false
        var deadline = Date().addingTimeInterval(20)
        while Date() < deadline {
            guard let n = await inbox.next(timeout: max(0.05, deadline.timeIntervalSinceNow)) else { break }
            switch n {
            case .terminalFrame(let f) where f.sessionId == sid:
                if gate.frame(f) != nil { frames += 1 }
            case .terminalUpdate(let u) where u.sessionId == sid && !replied:
                if (u.snapshot?.entries ?? []).contains(where: { $0.kind == "assistant" && ($0.text ?? "").contains(text) }) {
                    replied = true
                    deadline = Date().addingTimeInterval(1)
                }
            default:
                break
            }
        }
        _ = try? await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: false).value
        session.close()
        emit(["ok": true, "replied": replied, "frames": frames - before, "alive": answerNew.alive])

    case "term-readonly":
        guard let ws = option("--workspace"), let sid = option("--session") else {
            throw ProbeError(message: "term-readonly needs --workspace and --session")
        }
        let approvalID = option("--approval-id")
        let session = try await connectFirst(local)
        let snap = try await session.snapshot()
        let tr = try await session.transcript(workspaceID: ws, taskID: sid)
        let watched = try await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: true).value
        let screen = TerminalScreen(cols: max(watched.cols, 1), rows: max(watched.rows, 1))
        if let d = watched.data { screen.feed(d) }
        _ = try await session.watchTerminal(workspaceID: ws, sessionID: sid, watch: false).value

        func rpcCodeOf(_ op: () async throws -> Void) async -> Int {
            do {
                try await op()
                return 0
            } catch AlcoveError.rpc(let code, _) {
                return code
            } catch {
                return -1
            }
        }
        let sendCode = await rpcCodeOf { _ = try await session.send(workspaceID: ws, sessionID: sid, text: "forbidden") }
        let cancelCode = await rpcCodeOf { _ = try await session.cancel(workspaceID: ws, sessionID: sid) }
        let approveCode = await rpcCodeOf {
            try await session.answerApproval(requestID: approvalID ?? "term-ask-fake", outcome: "allowed-once")
        }
        let questionCode = await rpcCodeOf {
            try await session.answerQuestion(requestID: "term-q-fake", answers: [QuestionAnswer(id: "0", selected: ["x"])])
        }
        let inputCode = await rpcCodeOf {
            try await session.terminalInput(workspaceID: ws, sessionID: sid, data: TerminalKey.enter.bytes)
        }
        let resumeCode = await rpcCodeOf { try await session.resumeTerminal(workspaceID: ws, sessionID: sid) }
        session.close()
        emit(["ok": true, "role": snap.role, "transcriptFound": tr.found,
              "watchText": screen.plainText, "sendCode": sendCode,
              "cancelCode": cancelCode, "approveCode": approveCode, "questionCode": questionCode,
              "inputCode": inputCode, "resumeCode": resumeCode])

    case "term-input":
        // Types into a terminal session as the phone's terminal view does:
        // --text (line breaks become Enter), then --key (escape, tab, enter,
        // up, ...) and --ctrl (a letter), each repeatable in that order, all
        // through one TerminalInputQueue so they arrive in order.
        guard let ws = option("--workspace"), let sid = option("--session") else {
            throw ProbeError(message: "term-input needs --workspace and --session")
        }
        var chunks: [Data] = options("--text").map { TerminalKey.text($0) }
        for name in options("--key") {
            guard let k = TerminalKey(rawValue: name) else { throw ProbeError(message: "unknown key \(name)") }
            chunks.append(k.bytes)
        }
        for c in options("--ctrl") {
            guard let ch = c.first, let d = TerminalKey.control(ch) else { throw ProbeError(message: "no Ctrl-\(c)") }
            chunks.append(d)
        }
        let session = try await connectFirst(local)
        let failed = FailureBox()
        let queue = TerminalInputQueue(send: { data in
            try await session.terminalInput(workspaceID: ws, sessionID: sid, data: data)
        }, onError: { failed.set($0) })
        for c in chunks { await queue.enqueue(c) }
        await queue.flush()
        session.close()
        if let e = failed.get() { throw e }
        emit(["ok": true, "chunks": chunks.count])

    case "term-encode":
        // Prints the bytes (hex) the phone sends for keys, under the modes
        // a frame stream sets (--feed, escapes as \e): --key NAME[+ctrl+alt+shift],
        // --char C[+ctrl+alt], --paste TEXT. No desktop needed.
        let screen = TerminalScreen()
        for f in options("--feed") { screen.feed(Data(f.replacingOccurrences(of: "\\e", with: "\u{1b}").utf8)) }
        let modes = screen.keyModes
        func mods(_ parts: ArraySlice<Substring>) -> TerminalModifiers {
            var m: TerminalModifiers = []
            for p in parts {
                switch p { case "ctrl": m.insert(.ctrl); case "alt": m.insert(.alt); case "shift": m.insert(.shift); default: break }
            }
            return m
        }
        var out: [String] = []
        for k in options("--key") {
            let parts = k.split(separator: "+")
            guard let key = TerminalKey(rawValue: String(parts[0])) else { throw ProbeError(message: "unknown key \(k)") }
            out.append(key.encode(mods(parts.dropFirst()), modes).map { String(format: "%02x", $0) }.joined())
        }
        for c in options("--char") {
            let parts = c.split(separator: "+")
            guard let ch = parts.first?.first else { continue }
            out.append(TerminalKey.character(ch, mods(parts.dropFirst()), modes).map { String(format: "%02x", $0) }.joined())
        }
        for t in options("--paste") {
            out.append(TerminalKey.paste(t, modes).map { String(format: "%02x", $0) }.joined())
        }
        emit(["ok": true, "hex": out, "appCursorKeys": modes.appCursorKeys,
              "bracketedPaste": modes.bracketedPaste, "kittyFlags": modes.kittyFlags])

    case "term-resume":
        // Opens again an exited terminal session, then waits (--timeout)
        // for the snapshot to list it alive.
        guard let ws = option("--workspace"), let sid = option("--session") else {
            throw ProbeError(message: "term-resume needs --workspace and --session")
        }
        let timeout = Double(option("--timeout") ?? "20") ?? 20
        let session = try await connectFirst(local)
        try await session.resumeTerminal(workspaceID: ws, sessionID: sid)
        var alive = false
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            let snap = try await session.snapshot()
            if snap.terminalSessions?.contains(where: { $0.sessionId == sid && $0.alive }) == true {
                alive = true
                break
            }
            try await Task.sleep(for: .milliseconds(200))
        }
        session.close()
        emit(["ok": true, "alive": alive])

    default:
        throw ProbeError(message: "unknown command \(command)")
    }
} catch let e as ProbeError {
    fail(AlcoveError.protocolError(e.message))
} catch {
    fail(error)
}
