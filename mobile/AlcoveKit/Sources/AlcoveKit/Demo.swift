import CryptoKit
import Foundation

/// The demo computer, for App Review and anyone without a desktop: this
/// code, scanned or pasted on the pairing page, pairs with a computer
/// simulated inside the app. Nothing goes over the network, so a reviewer
/// never gets a shell on a real machine.
public enum DemoDesktop {
    public static let code = "alcove-demo:v1:apple-review"
    public static let deviceID = "alcove-demo"
    public static let name = "演示电脑"
    /// A placeholder: nothing ever handshakes with it, but the trust record
    /// and its fingerprints want 32 bytes.
    static let publicKey = Data((0..<32).map { UInt8(0xA0 &+ $0) })

    public static func isCode(_ s: String) -> Bool {
        s.trimmingCharacters(in: .whitespacesAndNewlines) == code
    }

    /// One host for the app's lifetime: the app reconnects on every return
    /// to the foreground, and what the reviewer did should still be there.
    static let shared = DemoHost()

    static func pair(local: DeviceIdentity) -> (TrustedDesktop, RemoteSession) {
        let now = Date()
        let desk = TrustedDesktop(
            deviceID: deviceID, deviceName: name, publicKey: publicKey,
            fingerprint: Fingerprints.fingerprint(publicKey),
            safetyNumber: Fingerprints.safetyNumber(local.publicKey, publicKey),
            directAddrs: [], relayAddr: nil, signalURL: nil, pairedAt: now, lastSeen: now)
        return (desk, open(local: local))
    }

    static func open(local: DeviceIdentity, host: DemoHost = shared) -> RemoteSession {
        let peer = RemotePeer(
            deviceID: deviceID, deviceName: name, publicKey: publicKey,
            fingerprint: Fingerprints.fingerprint(publicKey),
            safetyNumber: Fingerprints.safetyNumber(local.publicKey, publicKey),
            directAddrs: [])
        return RemoteSession(peer: peer, transport: .demo, rpc: RPCConnection(channel: DemoChannel(host: host)))
    }
}

extension TrustedDesktop {
    /// The demo computer (DemoDesktop), not a real desktop.
    public var isDemo: Bool { deviceID == DemoDesktop.deviceID }
}

/// The phone's end of a connection to the demo host, in place of the E2EE
/// channel: lines written go to the host, lines the host writes come back
/// from receive().
final class DemoChannel: MessageChannel, @unchecked Sendable {
    private let host: DemoHost
    private let lock = NSLock()
    private var inbox: [Data] = []
    private var waiter: CheckedContinuation<Data, Error>?
    private var closed = false
    private var partial = Data()

    init(host: DemoHost) {
        self.host = host
        host.attach(self)
    }

    func send(_ p: Data) throws {
        var lines: [Data] = []
        lock.lock()
        if closed { lock.unlock(); throw AlcoveError.closed }
        partial.append(p)
        while let nl = partial.firstIndex(of: 0x0A) {
            lines.append(partial.subdata(in: partial.startIndex..<nl))
            partial = partial.subdata(in: (nl + 1)..<partial.endIndex)
        }
        lock.unlock()
        for l in lines where !l.isEmpty { host.receive(l, from: self) }
    }

    /// A line from the host, newline included.
    func deliver(_ line: Data) {
        lock.lock()
        if closed { lock.unlock(); return }
        if let w = waiter {
            waiter = nil
            lock.unlock()
            w.resume(returning: line)
            return
        }
        inbox.append(line)
        lock.unlock()
    }

    func receive() async throws -> Data {
        try await withCheckedThrowingContinuation { c in
            lock.lock()
            if !inbox.isEmpty {
                let d = inbox.removeFirst()
                lock.unlock()
                c.resume(returning: d)
            } else if closed {
                lock.unlock()
                c.resume(throwing: AlcoveError.closed)
            } else {
                waiter = c
                lock.unlock()
            }
        }
    }

    func close() {
        lock.lock()
        if closed { lock.unlock(); return }
        closed = true
        inbox = []
        let w = waiter
        waiter = nil
        lock.unlock()
        w?.resume(throwing: AlcoveError.closed)
        host.detach(self)
    }
}

/// The simulated desktop: answers alcove-remote/1 requests from canned
/// state and pushes the notifications a real desktop would, so the app runs
/// unchanged. Everything runs on one serial queue.
final class DemoHost: @unchecked Sendable {
    /// Scales every delay of a streamed reply (tests run faster).
    let pace: Double
    private let q = DispatchQueue(label: "alcove.demo")
    private var current: DemoChannel?

    private struct Conv {
        var ws: String
        var meta: TaskMeta
        var entries: [TranscriptEntryData]
        var seq: Int
        var turn: Int
        var context = 0
        /// Bumped to drop the scheduled steps of a reply (cancel, stop).
        var token = 0
        var streaming = false
    }

    private struct Shell {
        var alive = true
        var screen = Data()
        var seq: UInt64 = 0
        var watch: UInt64 = 0
        var watching = false
        var line = ""
        /// 0 outside an escape sequence, 1 after ESC, 2 inside CSI/SS3.
        var escape = 0
    }

    private var workspaces: [Workspace] = []
    private var convs: [String: Conv] = [:]
    #if DEBUG
    private var demoActionDone = false
    private let botFixture = ProcessInfo.processInfo.arguments.contains("-BotWorkflowDemo")
    #endif
    private var approvals: [PendingApproval] = []
    private var questions: [PendingQuestion] = []
    private var settings: JSONValue = .null
    private var credentials: [CredentialInfo] = []
    private var models: [ModelChoice] = []
    private var reviews: [String: [ReviewComment]] = [:]
    private var extraDirs: Set<String> = []
    private var shell = Shell()
    private var nextID = 0
    /// What each messageId got as its answer.
    private var sent: [String: TaskSendResponse] = [:]

    static let home = "/Users/demo"
    static let scratch = "ws-home"
    static let sample = "ws-sample"
    static let site = "ws-site"
    static let shellSession = "term-demo-shell"
    static let approvalID = "demo-approval-1"
    static let questionID = "demo-question-1"
    static let cols = 80
    static let rows = 24

    init(pace: Double = 1) {
        self.pace = pace
        seed()
    }

    // MARK: channel plumbing

    func attach(_ ch: DemoChannel) { q.async { self.current = ch } }

    func detach(_ ch: DemoChannel) { q.async { if self.current === ch { self.current = nil } } }

    func receive(_ line: Data, from ch: DemoChannel) {
        q.async { self.handle(line, ch) }
    }

    private struct Response<R: Encodable>: Encodable {
        var jsonrpc = "2.0"
        var id: JSONValue
        var result: R
    }

    private struct ErrorResponse: Encodable {
        struct Body: Encodable { var code: Int; var message: String }
        var jsonrpc = "2.0"
        var id: JSONValue
        var error: Body
    }

    private struct Push<P: Encodable>: Encodable {
        var jsonrpc = "2.0"
        var method: String
        var params: P
    }

    private struct Request<P: Decodable>: Decodable { var params: P }

    private func write<T: Encodable>(_ v: T, to ch: DemoChannel?) {
        guard let ch, var b = try? GoJSON.encoder.encode(v) else { return }
        b.append(0x0A)
        ch.deliver(b)
    }

    private func notify<P: Encodable>(_ method: String, _ params: P) {
        write(Push(method: method, params: params), to: current)
    }

    private func after(_ seconds: Double, _ f: @escaping () -> Void) {
        q.asyncAfter(deadline: .now() + seconds * pace, execute: f)
    }

    private func newID(_ prefix: String) -> String {
        nextID += 1
        return "\(prefix)-\(nextID)"
    }

    // MARK: requests

    private func handle(_ line: Data, _ ch: DemoChannel) {
        guard let root = JSONValue.parse(line) else { return }
        let id = root["id"]
        // The app sends no notifications; a line without an id needs no answer.
        guard let method = root["method"].stringValue, !id.isNull else { return }
        func params<P: Decodable>(_: P.Type) throws -> P {
            try GoJSON.decoder.decode(Request<P>.self, from: line).params
        }
        func ok<R: Encodable>(_ r: R) { write(Response(id: id, result: r), to: ch) }
        func fail(_ code: Int, _ message: String) {
            write(ErrorResponse(id: id, error: .init(code: code, message: message)), to: ch)
        }
        let empty = RPCConnection.Empty()
        do {
            switch method {
            #if DEBUG
            case RemoteMethod.botHistory where botFixture:
                let reply = BotMessage(id: "proposal", from: "bot", text: """
                ## 方案对比
                | 维度 | A 稳重办事门户 | B 亲和引导办事 | C 数据智能大厅 |
                |---|---|---|---|
                | 配色 | **深蓝**与白色 | 青绿与米白 | 靛蓝与浅灰 |
                | 首屏 | 常用入口和待办 | 逐步引导 | 统计与趋势 |
                """)
                let card = BotMessageCard(kind: "choice", question: "选择方案", options: ["采用 A", "采用 B"])
                var choice = BotMessage(id: "choice", from: "bot")
                choice.card = card
                var action = BotMessage(id: "confirm", from: "bot")
                if demoActionDone {
                    action.text = "已确认方案"
                } else {
                    action.card = BotMessageCard(actions: [.init(id: "confirm-choice", label: "确认方案")])
                }
                ok(BotHistoryResponse(botId: "helper", messages: [reply, choice, action]))
            case RemoteMethod.botAction where botFixture:
                struct Click: Decodable { var botId: String; var messageId: String; var action: String }
                let click = try params(Click.self)
                guard click.botId == "helper", click.messageId == "confirm", click.action == "confirm-choice" else {
                    return fail(-32602, "Invalid action")
                }
                demoActionDone = true
                ok(empty)
            case RemoteMethod.botSend where botFixture:
                ok(empty)
            #endif
            case RemoteMethod.botHistory, RemoteMethod.botSend, RemoteMethod.botAction:
                // Index's own conversation: read-only here, like the demo's
                // other answers, so the butler's page opens as on a desktop.
                struct B: Decodable { var botId: String }
                guard try params(B.self).botId == butlerBotID, method == RemoteMethod.botHistory else {
                    return fail(-32602, "演示电脑的 Index 不处理消息")
                }
                ok(BotHistoryResponse(botId: butlerBotID, messages: [
                    BotMessage(id: "butler-1", from: "bot", text: "我是 Index。在演示电脑上，把要做的事告诉我就行。", ts: Date()),
                ]))
            case RemoteMethod.snapshot:
                ok(snapshot())
            case RemoteMethod.transcriptGet:
                struct P: Decodable { var workspaceId: String; var taskId: String; var limit, before: Int?; var etag: String? }
                let p = try params(P.self)
                ok(Self.page(transcript(p.taskId), limit: p.limit, before: p.before, etag: p.etag))
            case RemoteMethod.taskSend:
                struct P: Decodable { var workspaceId: String; var sessionId: String?; var text: String; var runtimeKind: String?; var permission: String?; var messageId: String? }
                let p = try params(P.self)
                if let id = p.messageId, let first = sent[id] { return ok(first) }
                guard let r = send(p.workspaceId, p.sessionId, p.text, p.runtimeKind, p.permission) else {
                    return fail(-32602, "找不到这个项目或会话")
                }
                if let id = p.messageId { sent[id] = r }
                ok(r)
            case RemoteMethod.taskCancel:
                struct P: Decodable { var workspaceId: String; var sessionId: String }
                struct R: Encodable { var cancelled: Bool }
                let p = try params(P.self)
                ok(R(cancelled: cancel(p.sessionId)))
            case RemoteMethod.approvalAnswer:
                struct P: Decodable { var requestId: String; var outcome: String }
                let p = try params(P.self)
                guard approvals.contains(where: { $0.id == p.requestId }) else { return fail(-32602, "这个请求已经处理过了") }
                ok(empty)
                answerApproval(p.requestId, allowed: p.outcome == "allowed-once")
            case RemoteMethod.questionAnswer:
                struct P: Decodable { var requestId: String; var answers: [QuestionAnswer] }
                let p = try params(P.self)
                guard questions.contains(where: { $0.id == p.requestId }) else { return fail(-32602, "这个问题已经回答过了") }
                ok(empty)
                answerQuestion(p.requestId, p.answers)
            case RemoteMethod.runtimeStop:
                struct P: Decodable { var key: RuntimeKey }
                let p = try params(P.self)
                ok(empty)
                stopRuntime(cwd: p.key.Cwd)
            case RemoteMethod.workspaceCreate:
                struct P: Decodable { var name: String; var dir: String; var newFolder: String? }
                let p = try params(P.self)
                ok(createWorkspace(p.name, p.dir, p.newFolder))
            case RemoteMethod.workspaceRename:
                struct P: Decodable { var id: String; var name: String }
                let p = try params(P.self)
                if let i = workspaces.firstIndex(where: { $0.id == p.id }) { workspaces[i].name = p.name }
                ok(empty)
                notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "workspaces"))
            case RemoteMethod.workspaceRemove:
                struct P: Decodable { var id: String }
                let p = try params(P.self)
                if p.id == Self.scratch { return fail(-32602, "默认文件夹不能移除") }
                ok(empty)
                removeWorkspace(p.id)
            case RemoteMethod.dirs:
                struct P: Decodable { var path: String? }
                let p = try params(P.self)
                ok(dirs(p.path))
            case RemoteMethod.settingsSave:
                let p = try params(JSONValue.self)
                if p.isObject { settings = p }
                ok(empty)
                notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "settings"))
            case RemoteMethod.credentialSetModel:
                struct P: Decodable { var id: String; var model: String }
                let p = try params(P.self)
                setModel(p.id, p.model)
                ok(empty)
            case RemoteMethod.credentialSetContext:
                struct P: Decodable { var id: String; var model: String; var context: Int }
                let p = try params(P.self)
                if let i = models.firstIndex(where: { $0.credential == p.id && $0.model == p.model }) { models[i].context = p.context }
                ok(empty)
            case RemoteMethod.taskAction:
                // The demo has no panel tasks; a stale button does nothing.
                ok(empty)
            case RemoteMethod.diffGet:
                struct P: Decodable { var workspaceId: String?; var taskId: String? }
                let p = try params(P.self)
                ok(diff(p.taskId ?? ""))
            case RemoteMethod.reviewList:
                struct P: Decodable { var taskId: String? }
                struct R: Encodable { var comments: [ReviewComment] }
                let p = try params(P.self)
                ok(R(comments: reviews[p.taskId ?? ""] ?? []))
            case RemoteMethod.reviewSend:
                struct P: Decodable { var workspaceId: String?; var taskId: String?; var add: [ReviewComment] }
                struct R: Encodable { var comments: [ReviewComment] }
                let p = try params(P.self)
                ok(R(comments: sendReview(p.taskId ?? "", p.add)))
            case RemoteMethod.taskPermissionSet:
                struct P: Decodable { var workspaceId: String; var taskId: String; var permission: String }
                let p = try params(P.self)
                convs[p.taskId]?.meta.permission = p.permission == Permission.workspace ? nil : p.permission
                ok(empty)
            case RemoteMethod.terminalWatch:
                struct P: Decodable { var workspaceId: String; var sessionId: String; var watch: Bool }
                let p = try params(P.self)
                guard p.sessionId == Self.shellSession else { return fail(-32602, "找不到这个终端会话") }
                ok(watch(p.watch))
            case RemoteMethod.terminalInput:
                struct P: Decodable { var workspaceId: String; var sessionId: String; var data: Data }
                let p = try params(P.self)
                guard p.sessionId == Self.shellSession else { return fail(-32602, "找不到这个终端会话") }
                ok(empty)
                typed(p.data)
            case RemoteMethod.terminalResume:
                ok(empty)
                resumeShell()
            case "mesh.accountGrant":
                ok(AccountGrant(granted: false, reason: "演示电脑不能把账号交给手机"))
            default:
                fail(-32601, "method not found")
            }
        } catch {
            fail(-32602, "invalid params")
        }
    }

    // MARK: snapshot

    private struct Snapshot: Encodable {
        var device: DeviceInfo
        var role = "controller"
        var scratchId: String
        var workspaces: [Workspace]
        var tasks: [String: [TaskMeta]]
        var bots: [BotSummary] = []
        var pendingApprovals: [PendingApproval]
        var pendingQuestions: [PendingQuestion]
        var runningRuntimes: [RuntimeInfo]
        var availableRuntimes: [RuntimeProvider]
        var soul: AgentSoul
        var credentials: [CredentialInfo]
        var models: [ModelChoice]
        var settings: JSONValue
        var panelTasks: [PanelTask]
        var terminalSessions: [TerminalSessionInfo]
        var sendOnce = true
        var capturedAt: Date
        var assistant: Bool?
    }

    private func snapshot() -> Snapshot {
        var tasks: [String: [TaskMeta]] = [:]
        for w in workspaces { tasks[w.id] = [] }
        for c in convs.values { tasks[c.ws, default: []].append(c.meta) }
        var result = Snapshot(
            device: DeviceInfo(deviceId: DemoDesktop.deviceID, deviceName: DemoDesktop.name, alcoveVersion: "演示版",
                               goos: "darwin", goarch: "arm64", fingerprint: Fingerprints.fingerprint(DemoDesktop.publicKey)),
            scratchId: Self.scratch,
            workspaces: workspaces,
            tasks: tasks,
            pendingApprovals: approvals,
            pendingQuestions: questions,
            runningRuntimes: runtimes(),
            availableRuntimes: [
                RuntimeProvider(kind: Permission.indexKind, title: "内置执行者", builtin: true, ready: true),
                RuntimeProvider(kind: "claude-code", title: "Claude Code", builtin: true, ready: true),
            ],
            soul: AgentSoul(name: "Index"),
            credentials: credentials,
            models: models,
            settings: settings,
            panelTasks: [],
            terminalSessions: [shellInfo()],
            capturedAt: Date())
        // The demo computer has the butler, as a desktop with the daily
        // assistant does; the demo of a desktop without her leaves it out.
        if !ProcessInfo.processInfo.arguments.contains("-NoButlerDemo") { result.assistant = true }
        #if DEBUG
        if botFixture {
            result.bots = [BotSummary(id: "helper", name: "项目助手", source: "self", home: DemoDesktop.deviceID, status: "online")]
            if let i = result.tasks[Self.sample]?.firstIndex(where: { $0.id == "chat-demo-approve" }) {
                result.tasks[Self.sample]?[i].botId = "helper"
            }
        }
        #endif
        return result
    }

    private func runtimeID(_ ws: String) -> String { "rt-\(ws)" }

    /// One runtime per workspace with a conversation mid-turn or waiting on
    /// the user, as the desktop keeps it.
    private func runtimes() -> [RuntimeInfo] {
        workspaces.compactMap { w -> RuntimeInfo? in
            let running = convs.filter { $0.value.ws == w.id && busy($0.key) }.map(\.key).sorted()
            guard !running.isEmpty else { return nil }
            let v = JSONValue(any: ["Profile": "", "Cwd": w.dir, "Kind": Permission.indexKind, "Worktree": "",
                                    "ID": runtimeID(w.id), "Pinned": false, "Busy": true, "Running": running] as [String: Any])
            guard let b = try? GoJSON.encoder.encode(v) else { return nil }
            return try? GoJSON.decoder.decode(RuntimeInfo.self, from: b)
        }
    }

    private func busy(_ sid: String) -> Bool {
        convs[sid]?.streaming == true
            || approvals.contains { $0.request.sessionId == sid }
            || questions.contains { $0.request.sessionId == sid }
    }

    private func transcript(_ sid: String) -> TranscriptResponse {
        guard let c = convs[sid], sid != Self.shellSession else {
            return TranscriptResponse(snapshot: TranscriptSnapshot(seq: 0, entries: []), found: false)
        }
        return TranscriptResponse(snapshot: TranscriptSnapshot(title: c.meta.title, seq: c.seq, context: c.context, entries: c.entries), found: true)
    }

    /// The part of r asked for, as the desktop cuts it.
    static func page(_ r: TranscriptResponse, limit: Int?, before: Int?, etag: String?) -> TranscriptResponse {
        guard r.found, limit != nil || etag != nil else { return r }
        var all = r.snapshot.entries ?? []
        for i in all.indices where all[i].uid == nil { all[i].uid = "demo#\(i + 1)" } // the demo only adds
        let end = min(max(before ?? all.count, 0), all.count)
        let start = max(0, end - (limit ?? all.count))
        var out = r
        out.snapshot.entries = Array(all[start..<end])
        out.paged = true
        out.start = start
        out.total = all.count
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys // the same content, the same bytes
        let body = (try? encoder.encode(out)) ?? Data()
        let tag = SHA256.hash(data: body).prefix(8).map { String(format: "%02x", $0) }.joined()
        out.etag = tag
        if tag == etag {
            out.unchanged = true
            out.snapshot = TranscriptSnapshot(seq: r.snapshot.seq)
        }
        return out
    }

    // MARK: conversations

    /// A canned tool call of a reply.
    private struct Tool {
        var id: String
        var name: String
        var args: String
        var result: String
    }

    private func send(_ ws: String, _ sid: String?, _ text: String, _ kind: String?, _ permission: String?) -> TaskSendResponse? {
        guard workspaces.contains(where: { $0.id == ws }) else { return nil }
        let session: String
        if let sid, !sid.isEmpty {
            guard let c = convs[sid] else { return nil }
            if sid == Self.shellSession {
                typed(Data((text + "\r").utf8))
                return TaskSendResponse(workspaceId: c.ws, sessionId: sid, runtimeId: "")
            }
            session = sid
            // A message to a conversation waiting on a card answers it.
            for a in approvals where a.request.sessionId == sid { resolve(a.id, approval: true) }
            for x in questions where x.request.sessionId == sid { resolve(x.id, approval: false) }
            stopTurn(sid, notice: false)
        } else {
            session = newID("chat-demo")
            let k = (kind ?? "").isEmpty ? Permission.indexKind : kind!
            let p = (permission ?? "").isEmpty || permission == Permission.workspace ? nil : permission
            convs[session] = Conv(ws: ws, meta: TaskMeta(id: session, title: "", source: "remote", runtime: k,
                                                         createdAt: Date(), updatedAt: Date(), permission: p),
                                  entries: [], seq: 0, turn: 0)
        }
        let response = TaskSendResponse(workspaceId: ws, sessionId: session, runtimeId: runtimeID(ws))
        // After the reply, as the desktop does: the runtime takes the message.
        q.async {
            let short = text.count > 24 ? String(text.prefix(24)) + "…" : text
            let ls = ws == Self.scratch ? "Desktop\nDocuments\nProjects" : "README.md\npackage.json\nsrc\ntests"
            self.runTurn(session, user: text,
                         intro: "收到，我先看一下这里有哪些文件。",
                         tool: Tool(id: self.newID("call"), name: "bash", args: #"{"command":"ls"}"#, result: ls),
                         answer: "这是演示电脑上的模拟回复，你刚才说的是「\(short)」。\n\n在真实的 Alcove 里，Index 会在你自己的电脑上读写这个项目的文件、运行命令；遇到需要你同意的操作，会先在手机上问你，等你处理的事都在「待办」里。")
        }
        return response
    }

    private func sessionParams(_ sid: String, _ more: [String: Any]) -> JSONValue {
        var d = more
        d["sessionId"] = sid
        return JSONValue(any: d)
    }

    private struct EventPush: Encodable {
        struct Event: Encodable {
            var Method: String
            var Params: JSONValue
        }
        var workspaceId: String
        var runtimeId: String
        var event: Event
    }

    private func push(_ sid: String, _ method: String, _ params: JSONValue) {
        guard let c = convs[sid] else { return }
        notify(RemoteMethod.notifyEvent, EventPush(workspaceId: c.ws, runtimeId: runtimeID(c.ws), event: .init(Method: method, Params: params)))
    }

    /// A persisted session event: it takes the conversation's next seq.
    private func event(_ sid: String, _ type: String, _ data: [String: Any]) {
        guard convs[sid] != nil else { return }
        convs[sid]!.seq += 1
        let seq = convs[sid]!.seq
        push(sid, "session.event", sessionParams(sid, ["event": ["type": type, "seq": seq, "data": data] as [String: Any]]))
    }

    private func status(_ sid: String, _ st: String) {
        push(sid, "session.status", sessionParams(sid, ["status": st]))
    }

    private static func text(_ t: String) -> [String: Any] { ["type": "text", "text": t] }

    /// Runs one turn: the user's message (if any), a short intro with a
    /// tool call, then the answer streamed in chunks, with the events a dsh
    /// runtime sends and the saved transcript kept in step with them.
    private func runTurn(_ sid: String, user: String?, intro: String?, tool: Tool?, answer: String) {
        guard var c = convs[sid] else { return }
        c.token += 1
        c.turn += 1
        c.streaming = true
        c.meta.updatedAt = Date()
        convs[sid] = c
        let token = c.token, turn = c.turn
        if let user {
            convs[sid]!.entries.append(TranscriptEntryData(kind: "user", text: user))
            event(sid, "user/message", ["source": ["kind": "user"], "content": [Self.text(user)]])
        }
        status(sid, "running")
        if c.meta.title.isEmpty, let user {
            let title = String(user.prefix(20))
            convs[sid]!.meta.title = title
            event(sid, "session/title", ["title": title])
        }

        var steps: [() -> Void] = []
        var step = 0
        func stream(_ s: String, _ step: Int) {
            for piece in Self.chunks(s) {
                steps.append { [unowned self] in
                    self.push(sid, "session.event", self.sessionParams(sid, ["event": [
                        "type": "assistant/live-chunk",
                        "data": ["turn": turn, "step": step, "chunk": ["type": "text-delta", "index": 0, "text": piece]],
                    ] as [String: Any]]))
                }
            }
        }
        if let intro {
            stream(intro, step)
            let s = step
            steps.append { [unowned self] in
                var content: [[String: Any]] = [Self.text(intro)]
                if let tool { content.append(["type": "tool-call", "id": tool.id, "name": tool.name, "arguments": tool.args]) }
                self.convs[sid]?.entries.append(TranscriptEntryData(kind: "assistant", text: intro))
                if let tool { self.convs[sid]?.entries.append(TranscriptEntryData(kind: "tool", toolName: tool.name, args: tool.args, done: false)) }
                self.event(sid, "assistant/message", ["turn": turn, "step": s, "message": ["role": "assistant", "content": content]])
            }
            step += 1
        } else if let tool {
            steps.append { [unowned self] in
                self.convs[sid]?.entries.append(TranscriptEntryData(kind: "tool", toolName: tool.name, args: tool.args, done: false))
                self.event(sid, "tool/call", ["callId": tool.id, "name": tool.name, "arguments": tool.args])
            }
        }
        if let tool {
            steps.append { [unowned self] in
                if let i = self.convs[sid]?.entries.lastIndex(where: { $0.kind == "tool" && $0.done == false }) {
                    self.convs[sid]!.entries[i].result = tool.result
                    self.convs[sid]!.entries[i].done = true
                    self.convs[sid]!.entries[i].isError = false
                }
                self.event(sid, "tool/result", ["message": ["toolCallId": tool.id, "content": [Self.text(tool.result)], "isError": false] as [String: Any]])
            }
        }
        stream(answer, step)
        let last = step
        steps.append { [unowned self] in
            let input = 1800 + (self.convs[sid]?.context ?? 0)
            let output = answer.count * 2
            self.convs[sid]?.entries.append(TranscriptEntryData(kind: "assistant", text: answer))
            self.convs[sid]?.context = input + output
            self.event(sid, "assistant/message", ["turn": turn, "step": last,
                                                  "message": ["role": "assistant", "content": [Self.text(answer)]],
                                                  "usage": ["inputTokens": input, "outputTokens": output]])
            self.event(sid, "turn/end", ["reason": ["kind": "completed"]])
            self.convs[sid]?.streaming = false
            self.convs[sid]?.meta.updatedAt = Date()
            self.status(sid, "idle")
            self.notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "task"))
        }
        var at = 0.4
        for f in steps {
            after(at) { [weak self] in
                guard let self, self.convs[sid]?.token == token else { return }
                f()
            }
            at += 0.05
        }
    }

    private static func chunks(_ s: String) -> [String] {
        var out: [String] = []
        var cur = ""
        for ch in s {
            cur.append(ch)
            if cur.count >= 4 { out.append(cur); cur = "" }
        }
        if !cur.isEmpty { out.append(cur) }
        return out
    }

    /// Drops what a turn still had scheduled; with notice, ends it as the
    /// user stopping it.
    private func stopTurn(_ sid: String, notice: Bool) {
        guard let c = convs[sid] else { return }
        convs[sid]!.token += 1
        guard c.streaming else { return }
        convs[sid]!.streaming = false
        if let i = convs[sid]!.entries.lastIndex(where: { $0.kind == "tool" && $0.done == false }) {
            convs[sid]!.entries[i].done = true
            convs[sid]!.entries[i].isError = true
            convs[sid]!.entries[i].result = "没有结果（这一轮已中断）"
        }
        if notice {
            convs[sid]!.entries.append(TranscriptEntryData(kind: "notice", text: "你停下了这一轮", isError: false))
            event(sid, "turn/end", ["reason": ["kind": "aborted", "reason": ["kind": "user"]]])
            status(sid, "idle")
        }
    }

    private func cancel(_ sid: String) -> Bool {
        let was = busy(sid)
        for a in approvals where a.request.sessionId == sid { resolve(a.id, approval: true) }
        for x in questions where x.request.sessionId == sid { resolve(x.id, approval: false) }
        if convs[sid]?.streaming == true {
            stopTurn(sid, notice: true)
        } else if was {
            convs[sid]?.entries.append(TranscriptEntryData(kind: "notice", text: "你停下了这一轮", isError: false))
            event(sid, "turn/end", ["reason": ["kind": "aborted", "reason": ["kind": "user"]]])
            status(sid, "idle")
        }
        if was { notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "task")) }
        return was
    }

    private func resolve(_ id: String, approval: Bool) {
        if approval {
            approvals.removeAll { $0.id == id }
            notify(RemoteMethod.notifyApprovalResolved, ResolvedPush(requestId: id))
        } else {
            questions.removeAll { $0.id == id }
            notify(RemoteMethod.notifyQuestionResolved, ResolvedPush(requestId: id))
        }
    }

    private func answerApproval(_ id: String, allowed: Bool) {
        guard let a = approvals.first(where: { $0.id == id }) else { return }
        resolve(id, approval: true)
        notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "approval"))
        let sid = a.request.sessionId
        if allowed {
            runTurn(sid, user: nil, intro: nil,
                    tool: Tool(id: a.request.callId ?? newID("call"), name: "bash", args: #"{"command":"npm test"}"#,
                               result: "> sample-app@1.0.0 test\n> vitest run\n\n ✓ tests/login.test.ts (6)\n ✓ tests/utils.test.ts (6)\n\n Test Files  2 passed (2)\n      Tests  12 passed (12)"),
                    answer: "测试全部通过（12 个）。现在邮箱校验要求 @ 前后都有内容、域名里有点号，带 + 号的邮箱也能通过。改动在 src/login.ts，可以在这个会话的菜单里查看改动。")
        } else {
            runTurn(sid, user: nil, intro: nil, tool: nil,
                    answer: "好的，这次先不运行测试。改动已经保存在 src/login.ts，你可以之后在电脑上自己运行 npm test 确认。")
        }
    }

    private func answerQuestion(_ id: String, _ answers: [QuestionAnswer]) {
        guard let x = questions.first(where: { $0.id == id }) else { return }
        resolve(id, approval: false)
        notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "question"))
        let picked = answers.flatMap { $0.selected + ($0.custom.map { [$0] } ?? []) }.joined(separator: "、")
        let choice = picked.isEmpty ? "你的选择" : "「\(picked)」"
        runTurn(x.request.sessionId, user: nil, intro: nil, tool: nil,
                answer: "好的，就按\(choice)来。我会把主色、背景和文字颜色一起调整，保证对比度足够，代码块在深色下也看得清。（这是演示电脑，不会真的修改文件。）")
    }

    private func stopRuntime(cwd: String) {
        guard let w = workspaces.first(where: { $0.dir == cwd }) else { return }
        for sid in convs.keys where convs[sid]?.ws == w.id && busy(sid) {
            _ = cancel(sid)
        }
        struct Exit: Encodable { var key: RuntimeKey; var runtimeId: String }
        notify(RemoteMethod.notifyRuntimeExit, Exit(key: RuntimeKey(profile: "", cwd: w.dir, kind: Permission.indexKind, worktree: ""), runtimeId: runtimeID(w.id)))
        notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "runtime"))
    }

    // MARK: projects, settings, diffs

    private func createWorkspace(_ name: String, _ dir: String, _ newFolder: String?) -> Workspace {
        var path = dir
        if let f = newFolder?.trimmingCharacters(in: .whitespaces), !f.isEmpty {
            path = (dir.hasSuffix("/") ? dir : dir + "/") + f
            extraDirs.insert(path)
        }
        let w = Workspace(id: newID("ws"), name: name, dir: path, createdAt: Date())
        workspaces.append(w)
        notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "workspaces"))
        return w
    }

    private func removeWorkspace(_ id: String) {
        for (sid, c) in convs where c.ws == id {
            for a in approvals where a.request.sessionId == sid { resolve(a.id, approval: true) }
            for x in questions where x.request.sessionId == sid { resolve(x.id, approval: false) }
            convs[sid] = nil
        }
        workspaces.removeAll { $0.id == id }
        notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "workspaces"))
    }

    private struct Dirs: Encodable {
        var path: String
        var parent: String?
        var home: String
        var dirs: [DirEntry]
        var crumbs: [DirEntry]
        var places: [DirEntry]
    }

    /// A small made-up home folder, plus the folders projects were made in.
    private func dirs(_ path: String?) -> Dirs {
        var p = (path ?? "").isEmpty ? Self.home : path!
        if p == "~" { p = Self.home }
        if p.count > 1, p.hasSuffix("/") { p.removeLast() }
        var known: [String: [String]] = [
            "/": ["Users"],
            "/Users": ["demo"],
            Self.home: ["Desktop", "Documents", "Projects"],
            Self.home + "/Projects": ["my-site", "notes", "sample-app"],
            Self.home + "/Projects/sample-app": ["src", "tests"],
            Self.home + "/Projects/my-site": ["posts", "styles"],
        ]
        for d in extraDirs.union(workspaces.map(\.dir)) {
            let parent = (d as NSString).deletingLastPathComponent
            let name = (d as NSString).lastPathComponent
            if !(known[parent] ?? []).contains(name) { known[parent, default: []].append(name) }
        }
        func join(_ a: String, _ b: String) -> String { a == "/" ? "/" + b : a + "/" + b }
        func entry(_ path: String, _ name: String) -> DirEntry {
            DirEntry(name: name, path: path, workspace: workspaces.first { $0.dir == path }?.name)
        }
        let children = (known[p] ?? []).sorted().map { entry(join(p, $0), $0) }
        var crumbs: [DirEntry] = []
        if p.hasPrefix(Self.home) {
            crumbs.append(DirEntry(name: "~", path: Self.home))
            var at = Self.home
            for part in p.dropFirst(Self.home.count).split(separator: "/") {
                at = join(at, String(part))
                crumbs.append(DirEntry(name: String(part), path: at))
            }
        } else {
            crumbs.append(DirEntry(name: "/", path: "/"))
            var at = "/"
            for part in p.split(separator: "/") {
                at = join(at, String(part))
                crumbs.append(DirEntry(name: String(part), path: at))
            }
        }
        return Dirs(path: p, parent: p == "/" ? nil : (p as NSString).deletingLastPathComponent,
                    home: Self.home, dirs: children, crumbs: crumbs,
                    places: [DirEntry(name: "Projects", path: Self.home + "/Projects")])
    }

    private func setModel(_ credential: String, _ model: String) {
        if case .object(var o) = settings {
            o["defaultCredential"] = .string(credential)
            settings = .object(o)
        }
        if let i = credentials.firstIndex(where: { $0.id == credential }) { credentials[i].model = model }
        for i in models.indices where models[i].credential == credential {
            models[i].current = models[i].model == model
        }
    }

    private func diff(_ task: String) -> TaskDiff {
        switch task {
        case "chat-demo-readme":
            return TaskDiff(files: [DiffFile(path: "README.md", status: "modified", added: 9, removed: 3, text: """
                @@ -1,6 +1,12 @@
                 # sample-app

                -安装：先装 node 然后 npm i 然后复制 .env.example 再 npm run dev
                -（node 版本要新一点）
                -有问题看 docs
                +## 安装
                +
                +1. 准备环境：安装 Node.js 18 或更高版本
                +2. 安装依赖：`npm install`
                +3. 配置：`cp .env.example .env`，按注释填好
                +4. 启动：`npm run dev`，然后打开 http://localhost:3000
                +
                +遇到问题先看 docs/FAQ.md。
                +
                 ## 许可
                 MIT
                """)], baseShort: "3f2a91c", uncommitted: true)
        case "chat-demo-approve":
            return TaskDiff(files: [DiffFile(path: "src/login.ts", status: "modified", added: 4, removed: 1, text: """
                @@ -8,7 +8,10 @@ import { showError } from "./ui"

                -const EMAIL = /@/
                +// Something before the @, a domain with a dot after it; "+" tags allowed.
                +const EMAIL = /^[^\\s@]+@[^\\s@]+\\.[^\\s@]+$/
                +
                +export const isEmail = (s: string) => EMAIL.test(s.trim())

                 export function validate(form: LoginForm) {
                -  if (!EMAIL.test(form.email)) return showError("邮箱格式不对")
                +  if (!isEmail(form.email)) return showError("邮箱格式不对")
                """)], baseShort: "3f2a91c", uncommitted: true)
        default:
            return TaskDiff(files: [], baseShort: "3f2a91c", uncommitted: false)
        }
    }

    private func sendReview(_ task: String, _ add: [ReviewComment]) -> [ReviewComment] {
        var all = reviews[task] ?? []
        let now = Date()
        for var c in add {
            if c.id.isEmpty { c.id = newID("rc") }
            c.sentAt = now
            all.append(c)
        }
        reviews[task] = all
        if !add.isEmpty, convs[task] != nil {
            let lines = add.map { c in "- \(c.file):\(c.from == c.to ? "\(c.from)" : "\(c.from)-\(c.to)") \(c.text)" }
            runTurn(task, user: "请按这些评论修改：\n" + lines.joined(separator: "\n"), intro: nil, tool: nil,
                    answer: "收到 \(add.count) 条评论，已经按你说的改好了。（这是演示电脑，改动只是模拟的。）")
        }
        return all
    }

    // MARK: the shell

    private func shellInfo() -> TerminalSessionInfo {
        TerminalSessionInfo(workspaceId: Self.sample, sessionId: Self.shellSession, program: "shell",
                            status: shell.alive ? "idle" : "exited", alive: shell.alive, ready: true,
                            needsTerminal: false, cols: Self.cols, rows: Self.rows, hasHistory: true)
    }

    private static let prompt = "\u{1b}[32mdemo@alcove\u{1b}[0m:\u{1b}[34m~/sample-app\u{1b}[0m$ "

    private func watch(_ on: Bool) -> TerminalWatchResponse {
        if on {
            shell.watch += 1
            shell.watching = true
        } else {
            shell.watching = false
        }
        return TerminalWatchResponse(workspaceId: Self.sample, sessionId: Self.shellSession, alive: shell.alive,
                                     cols: Self.cols, rows: Self.rows, data: shell.screen, seq: shell.seq, watch: shell.watch)
    }

    /// Writes to the screen and pushes it as a Mirror frame to the watch.
    private func output(_ s: String, exited: Bool = false) {
        guard !s.isEmpty || exited else { return }
        let bytes = Data(s.utf8)
        // A long session starts over on a cleared screen rather than keep
        // every byte for the next watch.
        if shell.screen.count > 256 << 10 { shell.screen = Data("\u{1b}[H\u{1b}[2J".utf8) }
        shell.screen.append(bytes)
        shell.seq += 1
        guard shell.watching else { return }
        notify(RemoteMethod.notifyTerminalFrame, TerminalFramePush(
            workspaceId: Self.sample, sessionId: Self.shellSession, cols: Self.cols, rows: Self.rows,
            data: bytes, seq: shell.seq, exited: exited ? true : nil, watch: shell.watch))
    }

    private func typed(_ data: Data) {
        guard shell.alive else { return }
        var out = ""
        for u in String(decoding: data, as: UTF8.self).unicodeScalars {
            switch shell.escape {
            case 1:
                shell.escape = (u == "[" || u == "O") ? 2 : 0
                continue
            case 2:
                if (0x40...0x7E).contains(u.value) { shell.escape = 0 }
                continue
            default:
                break
            }
            switch u.value {
            case 0x1B:
                shell.escape = 1
            case 0x0D, 0x0A:
                out += "\r\n"
                let cmd = shell.line
                shell.line = ""
                let (text, exit) = run(cmd)
                out += text
                if exit {
                    output(out)
                    exitShell()
                    return
                }
                out += Self.prompt
            case 0x7F, 0x08:
                if let c = shell.line.popLast() {
                    let wide = c.unicodeScalars.first.map { $0.value >= 0x1100 } ?? false
                    out += wide ? "\u{8}\u{8}  \u{8}\u{8}" : "\u{8} \u{8}"
                }
            case 0x03:
                out += "^C\r\n" + Self.prompt
                shell.line = ""
            case 0x04:
                if shell.line.isEmpty {
                    out += "\r\n"
                    output(out)
                    exitShell()
                    return
                }
            case 0..<0x20:
                break
            default:
                shell.line.unicodeScalars.append(u)
                out.unicodeScalars.append(u)
            }
        }
        output(out)
    }

    /// The made-up result of a command line, and whether it exits the shell.
    private func run(_ line: String) -> (String, Bool) {
        let cmd = line.trimmingCharacters(in: .whitespaces)
        let words = cmd.split(separator: " ").map(String.init)
        func lines(_ ls: [String]) -> String { ls.map { $0 + "\r\n" }.joined() }
        guard let first = words.first else { return ("", false) }
        switch first {
        case "help":
            return (lines([
                "这是演示电脑上模拟的终端，命令不会真的运行。可以试试：",
                "  ls  pwd  whoami  date  echo <文字>  cat README.md",
                "  git status  git log  npm test  clear  exit",
            ]), false)
        case "ls":
            return (lines(["README.md  package.json  src  tests"]), false)
        case "pwd":
            return (lines([Self.home + "/Projects/sample-app"]), false)
        case "whoami":
            return (lines(["demo"]), false)
        case "date":
            let f = DateFormatter()
            f.locale = Locale(identifier: "zh_CN")
            f.dateFormat = "yyyy年M月d日 EEEE HH:mm:ss"
            return (lines([f.string(from: Date())]), false)
        case "echo":
            return (lines([words.dropFirst().joined(separator: " ")]), false)
        case "cat":
            guard words.count > 1 else { return ("", false) }
            if words[1] == "README.md" {
                return (lines(["# sample-app", "", "## 安装", "", "1. 准备环境：安装 Node.js 18 或更高版本",
                               "2. 安装依赖：`npm install`", "3. 配置：`cp .env.example .env`", "4. 启动：`npm run dev`"]), false)
            }
            return (lines(["cat: \(words[1]): No such file or directory"]), false)
        case "git":
            switch words.dropFirst().first {
            case "status":
                return (lines(["On branch main", "Changes not staged for commit:",
                               "\t\u{1b}[31mmodified:   README.md\u{1b}[0m",
                               "\t\u{1b}[31mmodified:   src/login.ts\u{1b}[0m"]), false)
            case "log":
                return (lines(["\u{1b}[33m3f2a91c\u{1b}[0m 添加登录页", "\u{1b}[33m8b04d17\u{1b}[0m 初始化项目"]), false)
            default:
                return (lines(["演示终端只支持 git status 和 git log"]), false)
            }
        case "npm":
            if words.dropFirst().first == "test" {
                return (lines(["", "> sample-app@1.0.0 test", "> vitest run", "",
                               " \u{1b}[32m✓\u{1b}[0m tests/login.test.ts (6)", " \u{1b}[32m✓\u{1b}[0m tests/utils.test.ts (6)", "",
                               "      Tests  \u{1b}[32m12 passed\u{1b}[0m (12)"]), false)
            }
            return (lines(["演示终端只支持 npm test"]), false)
        case "clear":
            return ("\u{1b}[H\u{1b}[2J", false)
        case "exit", "logout":
            return (lines(["logout"]), true)
        default:
            return (lines(["zsh: command not found: \(first)", "（这是演示终端，输入 help 查看能用的命令）"]), false)
        }
    }

    private func exitShell() {
        shell.alive = false
        shell.line = ""
        shell.escape = 0
        output("", exited: true)
        notify(RemoteMethod.notifyTerminalUpdate, TerminalUpdatePush(workspaceId: Self.sample, sessionId: Self.shellSession, info: shellInfo()))
    }

    private func resumeShell() {
        guard !shell.alive else { return }
        shell.alive = true
        output("\r\n" + Self.prompt)
        notify(RemoteMethod.notifyTerminalUpdate, TerminalUpdatePush(workspaceId: Self.sample, sessionId: Self.shellSession, info: shellInfo()))
        notify(RemoteMethod.notifyStateChanged, StateChangedPush(reason: "terminal"))
    }

    // MARK: the canned desktop

    private func seed() {
        let now = Date()
        func ago(_ minutes: Double) -> Date { now.addingTimeInterval(-minutes * 60) }
        workspaces = [
            Workspace(id: Self.scratch, name: "最近会话", dir: Self.home, createdAt: ago(60 * 24 * 30)),
            Workspace(id: Self.sample, name: "示例项目", dir: Self.home + "/Projects/sample-app", createdAt: ago(60 * 24 * 7)),
            Workspace(id: Self.site, name: "个人网站", dir: Self.home + "/Projects/my-site", createdAt: ago(60 * 24 * 3)),
        ]
        settings = JSONValue(any: [
            "defaultCredential": "cred-demo",
            "reasoningEffort": "",
            "defaultRuntime": "",
            "defaultPermission": Permission.workspace,
            "compaction": ["off": false, "threshold": 0],
            "remote": ["punch": false],
        ] as [String: Any])
        credentials = [CredentialInfo(id: "cred-demo", label: "演示模型服务", provider: "deepseek", model: "deepseek-chat")]
        models = [
            ModelChoice(credential: "cred-demo", model: "deepseek-chat", window: 128_000, max: 128_000, context: 0, sizes: [0, 64_000], current: true),
            ModelChoice(credential: "cred-demo", model: "deepseek-reasoner", efforts: ["low", "medium", "high"], window: 128_000, max: 128_000, context: 0, sizes: [0, 64_000], current: false),
        ]

        func conv(_ id: String, _ ws: String, _ title: String, runtime: String = Permission.indexKind, at: Date, _ entries: [TranscriptEntryData]) {
            convs[id] = Conv(ws: ws, meta: TaskMeta(id: id, title: title, source: "remote", runtime: runtime, createdAt: at.addingTimeInterval(-300), updatedAt: at),
                             entries: entries, seq: entries.count * 3, turn: entries.filter { $0.kind == "user" }.count, context: 2400 * entries.count)
        }
        func user(_ t: String) -> TranscriptEntryData { TranscriptEntryData(kind: "user", text: t) }
        func said(_ t: String) -> TranscriptEntryData { TranscriptEntryData(kind: "assistant", text: t) }
        func tool(_ name: String, _ args: String, _ result: String) -> TranscriptEntryData {
            TranscriptEntryData(kind: "tool", toolName: name, args: args, result: result, isError: false, done: true)
        }

        #if DEBUG
        if ProcessInfo.processInfo.arguments.contains("-demo-long-chat") {
            conv("chat-demo-long", Self.sample, "很长的会话", at: ago(1), (1...50).flatMap { i in
                [user("第 \(i) 个问题"), tool("bash", #"{"command":"echo \#(i)"}"#, "\(i)"),
                 tool("bash", #"{"command":"ls"}"#, "README.md\nsrc"), said("第 \(i) 个问题的回答。\n\n- 第一点\n- 第二点")]
            })
        }
        #endif
        conv("chat-demo-welcome", Self.scratch, "这台演示电脑能做什么", at: ago(2), [
            user("你好，这台演示电脑上能做什么？"),
            said("""
                你好！这是 AlcoveGO 的演示电脑，所有内容都在手机里模拟，没有连接任何真实电脑。

                可以试试这些：
                1. 在这里给我发一条消息，我会实时回复；
                2. 打开「待办」，处理一个等你确认的命令和一个等你回答的问题；
                3. 在「项目」›「示例项目」里打开「终端」，输入 help 试试；
                4. 打开「整理 README 的安装步骤」，查看改动并留下评论。
                """),
        ])
        conv("chat-demo-approve", Self.sample, "修复登录页的邮箱校验", at: ago(1), [
            user("登录页输入 a@b 这种邮箱也能通过校验，帮我修一下。"),
            said("我先看看现在的校验逻辑。"),
            tool("read_file", #"{"path":"src/login.ts"}"#, "const EMAIL = /@/  // 只检查了有没有 @"),
            tool("edit", #"{"path":"src/login.ts"}"#, "已修改 src/login.ts（+4 −1）"),
            said("改好了：现在要求 @ 前后都有内容，并且域名里有点号。我想运行一下测试，确认没有影响别的功能。"),
        ])
        conv("chat-demo-ui", Self.sample, "每周访问量交互报告", at: ago(150), [
            user("展示最近四周的访问量，允许切换明细并指定分析重点。"),
            said("""
                ```ui
                <script>
                const weeks = ["第一周", "第二周", "第三周", "第四周"]
                const visits = [120, 145, 160, 215]
                const [focus, setFocus] = useState("")
                </script>

                ## 每周访问量

                第四周 **215 次**，比第三周多 {215 - 160} 次。

                <Tabs>
                  <Tab label="趋势"><Chart type="bar" labels={weeks} values={visits} unit=" 次" height={180} /></Tab>
                  <Tab label="数据表"><Table columns={["周次", "访问量"]} rows={weeks.map((w, i) => [w, visits[i]])} /></Tab>
                </Tabs>

                <Input label="分析重点" placeholder="例如，第四周的增长原因" value={focus} onChange={setFocus} />
                <Button tone="primary" onClick={() => ask(`请继续分析每周访问量，重点是：${focus || "增长原因"}`)}>继续分析</Button>
                ```
                """),
        ])
        conv("chat-demo-figures", Self.sample, "查看访问量和发布流程", at: ago(240), [
            user("按周对比访问量，画出发布流程，再做一个交互示例。"),
            tool("read_file", #"{"path":"统计.csv"}"#, "120,145,160,215"),
            said("""
                ```chart
                {"type":"bar","title":"每周访问量","labels":["第一周","第二周","第三周","第四周"],"values":[120,145,160,215]}
                ```

                ```mermaid
                flowchart TD
                A[提交] --> B{测试}
                B -->|通过| C[发布]
                B -->|失败| D[修复]
                ```

                ```html
                <button onclick="this.textContent='已发布'">模拟发布</button>
                ```
                """),
        ])
        conv("chat-demo-readme", Self.sample, "整理 README 的安装步骤", at: ago(180), [
            user("README 里的安装步骤太乱了，帮我整理一下。"),
            said("好的，我先读一下现在的 README。"),
            tool("read_file", #"{"path":"README.md"}"#, "# sample-app\n\n安装：先装 node 然后 npm i 然后复制 .env.example 再 npm run dev"),
            tool("edit", #"{"path":"README.md"}"#, "已修改 README.md（+9 −3）"),
            said("整理好了：安装拆成「准备环境」「安装依赖」「配置」「启动」四步，每步一条命令，还补上了 Node.js 版本要求（18 以上）。"),
        ])
        conv("chat-demo-question", Self.site, "给个人网站换一套配色", at: ago(5), [
            user("网站的配色有点过时了，帮我换一套。"),
            said("可以。我先看看现在的样式文件。"),
            tool("read_file", #"{"path":"styles/theme.css"}"#, ":root {\n  --bg: #ffffff;\n  --text: #333333;\n  --accent: #0066cc;\n}"),
            said("现在是很基础的蓝白配色。动手之前想先确认一下你的偏好。"),
        ])
        conv("chat-demo-blog", Self.site, "写一篇周末徒步的博客草稿", runtime: "claude-code", at: ago(60 * 26), [
            user("帮我写一篇周末徒步的博客草稿，轻松一点。"),
            tool("write_file", #"{"path":"posts/weekend-hike.md"}"#, "已创建 posts/weekend-hike.md"),
            said("草稿放在 posts/weekend-hike.md 了，开头是这样的：\n\n**周末，去山里走走**\n\n周六早上七点，闹钟还没响我就醒了。背上水和两个饭团，坐第一班车出城……\n\n要不要再加几张照片的位置？"),
        ])
        convs[Self.shellSession] = Conv(ws: Self.sample, meta: TaskMeta(
            id: Self.shellSession, title: "终端", source: "remote", runtime: "terminal",
            terminal: TerminalMeta(program: "shell"), createdAt: ago(40), updatedAt: ago(20)),
            entries: [], seq: 0, turn: 0)

        approvals = [PendingApproval(workspaceId: Self.sample, runtimeId: runtimeID(Self.sample), request: ApprovalRequest(
            requestId: Self.approvalID, sessionId: "chat-demo-approve", toolName: "bash", callId: "call-demo-test",
            reason: "运行测试，确认修改没有影响别的功能：npm test"))]
        questions = [PendingQuestion(workspaceId: Self.site, runtimeId: runtimeID(Self.site), request: QuestionRequest(
            requestId: Self.questionID, sessionId: "chat-demo-question", callId: "call-demo-ask", questions: [
                Question(id: "palette", question: "你想要哪种配色？", header: "配色",
                         options: [
                            QuestionOption(label: "深色", description: "深灰背景，亮色文字，适合夜间阅读"),
                            QuestionOption(label: "浅色", description: "米白背景，柔和的强调色"),
                            QuestionOption(label: "跟随系统", description: "两套都做，按系统设置切换"),
                         ], multiSelect: false),
            ]))]

        shell.screen = Data(("\u{1b}[1m演示电脑的终端\u{1b}[0m（模拟的，命令不会真的运行）\r\n输入 help 看看能做什么。\r\n\r\n"
            + Self.prompt + "git status\r\n" + run("git status").0 + Self.prompt).utf8)
    }
}
