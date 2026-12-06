// alcove-mobile-probe runs the phone's client code (AlcoveKit) from the
// command line, so e2e/mobile_test.go can drive it against a real Alcove
// core. It keeps the phone's identity and trusted desktops in --state and
// prints one JSON object per command on stdout.
//
//   alcove-mobile-probe --state DIR [--name NAME] pair CODE
//   alcove-mobile-probe --state DIR snapshot
//   alcove-mobile-probe --state DIR chat --workspace ID --text TEXT [--approve OUTCOME] [--timeout SECONDS]
//   alcove-mobile-probe --state DIR dirs [--path PATH]
//   alcove-mobile-probe --state DIR create-project --dir DIR [--title NAME] [--folder NAME]
//   alcove-mobile-probe --state DIR rename-project --id ID --title NAME
//   alcove-mobile-probe --state DIR remove-project --id ID
//   alcove-mobile-probe --state DIR settings [--effort E] [--runtime KIND] [--compaction on|off] [--threshold N]
//   alcove-mobile-probe --state DIR set-model --credential ID --model MODEL
//   alcove-mobile-probe --state DIR set-context --credential ID --model MODEL --tokens N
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

guard let stateDir = option("--state") else { fail(ProbeError(message: "--state is required")) }
let name = option("--name") ?? "Probe iPhone"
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

func loadDesktops() -> [TrustedDesktop] {
    guard let d = try? Data(contentsOf: desktopsURL) else { return [] }
    return (try? TrustStore.decode(d)) ?? []
}

func saveDesktops(_ list: [TrustedDesktop]) {
    try! TrustStore.encode(list).write(to: desktopsURL)
}

func connectFirst(_ local: DeviceIdentity) async throws -> RemoteSession {
    var list = loadDesktops()
    guard let desk = list.first else { throw ProbeError(message: "no paired desktop") }
    let (updated, session) = try await Connector.connect(desk, local: local)
    list[0] = updated
    saveDesktops(list)
    return session
}

func transportJSON(_ t: TransportKind) -> [String: Any] {
    switch t {
    case .direct(let a): return ["kind": "direct", "addr": a]
    case .relay(let a): return ["kind": "relay", "addr": a]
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
            lock.unlock()
            DispatchQueue.global().asyncAfter(deadline: .now() + timeout) { [weak self] in
                guard let self else { return }
                self.lock.lock()
                let w = self.waiter; self.waiter = nil
                self.lock.unlock()
                w?.resume(returning: nil)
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
        let (desk, session) = try await Connector.pair(code: code, local: local)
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

    case "snapshot":
        let session = try await connectFirst(local)
        let snap = try await session.snapshot()
        session.close()
        emit(["ok": true, "transport": transportJSON(session.transport), "role": snap.role,
              "device": snap.device.deviceName,
              "workspaces": snap.workspaces.map { ["id": $0.id, "name": $0.name] },
              "tasks": snap.tasks.mapValues { $0.map { ["id": $0.id, "title": $0.title, "runtime": $0.runtimeKind] } },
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
              "dirs": l.dirs.map { ["name": $0.name, "path": $0.path, "workspace": $0.workspace ?? ""] }])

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
        let session = try await connectFirst(local)
        try await session.updateSettings { s in
            var s = s
            if let effort { s = s.withEffort(effort) }
            if let runtime { s = s.withDefaultRuntime(runtime) }
            if compaction != nil || threshold != nil {
                let cur = s.compactionThreshold == 0 ? DesktopSettings.defaultThreshold : s.compactionThreshold
                s = s.withCompaction(off: compaction.map { $0 == "off" } ?? s.compactionOff, threshold: threshold ?? cur)
            }
            return s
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
                if runningWhileAsked == nil {
                    let snap = try await session.snapshot()
                    runningWhileAsked = runningSessions(snap).contains(sent.sessionId)
                }
                try await session.answerApproval(requestID: pa.request.requestId, outcome: approve)
                approvals.append(["tool": pa.request.toolName, "reason": pa.request.shownReason,
                                  "workspaceId": pa.workspaceId, "outcome": approve])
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
        emit(["ok": true, "sessionId": sent.sessionId, "runtimeId": sent.runtimeId,
              "transport": transportJSON(session.transport), "events": events,
              "finishedIdle": sawRunning && live.status == "idle",
              "approvals": approvals, "live": live.rows.map(rowJSON),
              "saved": restored.rows.map(rowJSON), "savedFound": saved != nil,
              "replayed": replayed.rows.map(rowJSON), "liveChunks": chunks, "heard": kinds,
              "runningWhileAsked": runningWhileAsked ?? false,
              "runningAfter": runningSessions(snap).contains(sent.sessionId),
              "taskListed": (snap.tasks[ws] ?? []).contains { $0.id == sent.sessionId }])

    default:
        throw ProbeError(message: "unknown command \(command)")
    }
} catch let e as ProbeError {
    fail(AlcoveError.protocolError(e.message))
} catch {
    fail(error)
}
