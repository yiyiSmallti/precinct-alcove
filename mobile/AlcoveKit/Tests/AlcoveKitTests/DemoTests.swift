import Foundation
import XCTest
@testable import AlcoveKit

/// Notifications a session received, for the tests to wait on.
private final class Heard: @unchecked Sendable {
    private let lock = NSLock()
    private var all: [RemoteNotification] = []

    init(_ s: RemoteSession) {
        s.onNotification { [weak self] n in
            guard let self else { return }
            self.lock.lock(); self.all.append(n); self.lock.unlock()
        }
    }

    var notifications: [RemoteNotification] {
        lock.lock(); defer { lock.unlock() }
        return all
    }

    /// The session's runtime events folded as the app folds them.
    func fold(_ sid: String) -> TranscriptSession {
        let t = TranscriptSession(id: sid)
        for case .event(let e) in notifications { t.apply(method: e.method, params: e.params) }
        return t
    }
}

private func eventually(_ what: String, timeout: TimeInterval = 10, _ ok: () -> Bool) async throws {
    let end = Date().addingTimeInterval(timeout)
    while !ok() {
        if Date() > end { XCTFail("timed out waiting for \(what)"); return }
        try await Task.sleep(nanoseconds: 20_000_000)
    }
}

final class DemoTests: XCTestCase {
    private let me = DeviceIdentity.generate(name: "测试手机")

    /// A demo session on a host of its own, with replies sped up.
    private func session() -> RemoteSession { DemoDesktop.open(local: me, host: DemoHost(pace: 0.05)) }

    func testPairWithDemoCode() async throws {
        let (desk, s) = try await Connector.pair(code: "  \(DemoDesktop.code)\n", local: me)
        defer { s.close() }
        XCTAssertTrue(desk.isDemo)
        XCTAssertEqual(desk.deviceID, "alcove-demo")
        XCTAssertEqual(desk.deviceName, "演示电脑")
        XCTAssertEqual(desk.publicKey.count, 32)
        XCTAssertTrue(desk.directAddrs.isEmpty)
        XCTAssertNil(desk.relayAddr)
        XCTAssertNil(desk.signalURL)
        XCTAssertEqual(s.transport, .demo)
        XCTAssertEqual(s.transport.label, "演示模式（本机模拟，没有连接真实电脑）")
        let got1 = try await s.snapshot().device.deviceName
        XCTAssertEqual(got1, "演示电脑")

        // Kept and connected again, as after a relaunch.
        let (again, s2) = try await Connector.connect(desk, local: me)
        defer { s2.close() }
        XCTAssertTrue(again.isDemo)
        XCTAssertEqual(s2.transport, .demo)
        let got2 = try await s2.snapshot().workspaces.isEmpty
        XCTAssertFalse(got2)

        XCTAssertFalse(DemoDesktop.isCode("alcove-demo:v1:apple-revie"))
    }

    func testSnapshot() async throws {
        let s = session()
        defer { s.close() }
        let snap = try await s.snapshot()
        XCTAssertEqual(snap.device.deviceName, "演示电脑")
        XCTAssertEqual(snap.role, "controller")
        XCTAssertFalse(snap.readOnly)
        let names = snap.workspaces.map(\.name)
        XCTAssertTrue(names.contains("示例项目"))
        XCTAssertTrue(names.contains("个人网站"))
        XCTAssertEqual(snap.pendingApprovals?.count, 1)
        XCTAssertEqual(snap.pendingQuestions?.count, 1)
        XCTAssertEqual(snap.terminalSessions?.first?.program, "shell")
        XCTAssertNotNil(snap.currentModel)
        XCTAssertFalse(snap.settings.punch)
        XCTAssertTrue(snap.panelTasks.isEmpty)
        XCTAssertNotNil(snap.scratchId)
        // The conversations waiting on a card show as running.
        let running = Set((snap.runningRuntimes ?? []).flatMap(\.running))
        XCTAssertEqual(running, ["chat-demo-approve", "chat-demo-question"])

        let all = snap.tasks.values.flatMap { $0 }
        XCTAssertGreaterThanOrEqual(all.count, 5)
        for t in all where !t.isTerminal {
            let ws = snap.tasks.first { $0.value.contains(t) }!.key
            let r = try await s.transcript(workspaceID: ws, taskID: t.id)
            XCTAssertTrue(r.found, t.id)
            XCTAssertFalse(r.snapshot.entries?.isEmpty ?? true, t.id)
        }
    }

    func testSendStreamsReply() async throws {
        let s = session()
        defer { s.close() }
        let heard = Heard(s)
        let ws = try await s.snapshot().scratchId!
        let r = try await s.send(workspaceID: ws, sessionID: nil, text: "帮我看看这个项目")
        XCTAssertTrue(r.sessionId.hasPrefix("chat-"))
        try await eventually("the reply to finish") {
            let f = heard.fold(r.sessionId)
            return f.status == "idle" && f.rows.last?.kind == .assistant && f.rows.last?.streaming == false
        }
        let live = heard.fold(r.sessionId)
        XCTAssertEqual(live.rows.map(\.kind), [.user, .assistant, .tool, .assistant])
        XCTAssertEqual(live.rows.first?.text, "帮我看看这个项目")
        XCTAssertEqual(live.title, "帮我看看这个项目")
        XCTAssertTrue(live.rows[2].done)
        // Chunks streamed before the final message.
        let chunks = heard.notifications.filter {
            if case .event(let e) = $0 { return e.params["event"]["type"].string == "assistant/live-chunk" }
            return false
        }
        XCTAssertGreaterThan(chunks.count, 5)

        // The saved copy matches what streamed, and new events go past it.
        let saved = try await s.transcript(workspaceID: ws, taskID: r.sessionId)
        XCTAssertTrue(saved.found)
        let restored = TranscriptSession(id: r.sessionId)
        restored.restore(saved.snapshot)
        XCTAssertEqual(restored.rows.map(\.kind), live.rows.map(\.kind))
        XCTAssertEqual(restored.rows.map(\.text), live.rows.map(\.text))
        XCTAssertEqual(saved.snapshot.seq, live.lastSeq)

        let snap = try await s.snapshot()
        XCTAssertEqual(snap.tasks[ws]?.first { $0.id == r.sessionId }?.title, "帮我看看这个项目")
        XCTAssertFalse((snap.runningRuntimes ?? []).flatMap(\.running).contains(r.sessionId))
    }

    func testAnswerApproval() async throws {
        let s = session()
        defer { s.close() }
        let heard = Heard(s)
        let snap = try await s.snapshot()
        let a = try XCTUnwrap(snap.pendingApprovals?.first)
        let before = try await s.transcript(workspaceID: a.workspaceId, taskID: a.request.sessionId)
        try await s.answerApproval(requestID: a.id, outcome: "allowed-once")
        try await eventually("the approval to resolve and the turn to end") {
            let n = heard.notifications
            let resolved = n.contains { if case .approvalResolved(let id) = $0 { return id == a.id }; return false }
            let changed = n.contains { if case .stateChanged = $0 { return true }; return false }
            return resolved && changed && heard.fold(a.request.sessionId).status == "idle"
        }
        let got3 = try await s.snapshot().pendingApprovals?.count
        XCTAssertEqual(got3, 0)

        // The app restores the saved copy, then folds what came after it.
        let t = TranscriptSession(id: a.request.sessionId)
        t.restore(before.snapshot)
        for case .event(let e) in heard.notifications { t.apply(method: e.method, params: e.params) }
        let tail = t.rows.suffix(2)
        XCTAssertEqual(tail.first?.kind, .tool)
        XCTAssertTrue(tail.first?.result.contains("12 passed") ?? false)
        XCTAssertEqual(tail.last?.kind, .assistant)

        do {
            try await s.answerApproval(requestID: a.id, outcome: "allowed-once")
            XCTFail("answered twice")
        } catch AlcoveError.rpc(code: _, message: _) {}
    }

    func testAnswerQuestion() async throws {
        let s = session()
        defer { s.close() }
        let heard = Heard(s)
        let snap = try await s.snapshot()
        let q = try XCTUnwrap(snap.pendingQuestions?.first)
        try await s.answerQuestion(requestID: q.id, answers: [QuestionAnswer(id: q.request.questions[0].id, selected: ["深色"])])
        try await eventually("the question's reply") {
            let resolved = heard.notifications.contains { if case .questionResolved(let id) = $0 { return id == q.id }; return false }
            return resolved && heard.fold(q.request.sessionId).rows.last?.text.contains("深色") == true
        }
        let got4 = try await s.snapshot().pendingQuestions?.count
        XCTAssertEqual(got4, 0)
    }

    func testTerminalEchoes() async throws {
        let s = session()
        defer { s.close() }
        let heard = Heard(s)
        let snap = try await s.snapshot()
        let info = try XCTUnwrap(snap.terminalSessions?.first)
        let w = try await s.watchTerminal(workspaceID: info.workspaceId, sessionID: info.sessionId, watch: true).value
        XCTAssertTrue(w.alive)
        let screen = TerminalScreen(cols: w.cols, rows: w.rows)
        screen.feed(w.data ?? Data())
        XCTAssertTrue(screen.plainText.contains("demo@alcove"))

        try await s.terminalInput(workspaceID: info.workspaceId, sessionID: info.sessionId, data: Data("ls\r".utf8))
        try await s.terminalInput(workspaceID: info.workspaceId, sessionID: info.sessionId, data: Data("echo 你好x\u{7f}\r".utf8))
        var gate = TerminalFrameGate()
        gate.begin()
        _ = gate.answer(w)
        try await eventually("the echoed output") {
            for case .terminalFrame(let f) in heard.notifications {
                if let f = gate.frame(f) { screen.feed(f.data ?? Data()) }
            }
            return screen.plainText.contains("README.md") && screen.plainText.contains("\n你好\n")
        }
        XCTAssertEqual(gate.foreign, 0)

        try await s.terminalInput(workspaceID: info.workspaceId, sessionID: info.sessionId, data: Data("exit\r".utf8))
        try await eventually("the shell to exit") {
            heard.notifications.contains { if case .terminalUpdate(let u) = $0 { return !u.info.alive }; return false }
        }
        try await s.resumeTerminal(workspaceID: info.workspaceId, sessionID: info.sessionId)
        let got5 = try await s.snapshot().terminalSessions?.first?.alive
        XCTAssertEqual(got5, true)
    }

    func testOtherMethodsAnswer() async throws {
        let s = session()
        defer { s.close() }
        let home = try await s.dirs(path: nil)
        XCTAssertEqual(home.path, DemoHost.home)
        XCTAssertFalse(home.dirs.isEmpty)
        let projects = try await s.dirs(path: DemoHost.home + "/Projects")
        XCTAssertEqual(projects.dirs.first { $0.name == "sample-app" }?.workspace, "示例项目")

        let w = try await s.createWorkspace(name: "新项目", dir: DemoHost.home + "/Projects", newFolder: "new-app")
        XCTAssertEqual(w.dir, DemoHost.home + "/Projects/new-app")
        try await s.renameWorkspace(id: w.id, name: "改名后")
        let got6 = try await s.snapshot().workspaces.contains { $0.name == "改名后" }
        XCTAssertTrue(got6)
        try await s.removeWorkspace(id: w.id)
        let got7 = try await s.snapshot().workspaces.contains { $0.id == w.id }
        XCTAssertFalse(got7)

        try await s.updateSettings { $0.withEffort("high") }
        let got8 = try await s.snapshot().settings.reasoningEffort
        XCTAssertEqual(got8, "high")
        try await s.setModel(credentialID: "cred-demo", model: "deepseek-reasoner")
        let got9 = try await s.snapshot().currentModel?.model
        XCTAssertEqual(got9, "deepseek-reasoner")
        try await s.setContext(credentialID: "cred-demo", model: "deepseek-reasoner", tokens: 64_000)

        let d = try await s.diff(workspaceID: DemoHost.sample, taskID: "chat-demo-readme")
        XCTAssertEqual(d.files?.first?.path, "README.md")
        let got10 = try await s.reviewList(workspaceID: DemoHost.sample, taskID: "chat-demo-readme").isEmpty
        XCTAssertTrue(got10)
        let sent = try await s.reviewSend(workspaceID: DemoHost.sample, taskID: "chat-demo-readme",
                                          add: [ReviewComment(file: "README.md", from: 5, to: 5, lines: ["+1."], text: "写清楚一点")])
        XCTAssertEqual(sent.count, 1)
        XCTAssertNotNil(sent.first?.sentAt)

        try await s.setPermission(workspaceID: DemoHost.sample, taskID: "chat-demo-readme", permission: Permission.ask)
        try await s.taskAction(plugin: "index", id: "x", action: "start")
        let grant = try await s.accountGrant()
        XCTAssertFalse(grant.granted)

        let snap = try await s.snapshot()
        let rt = try XCTUnwrap(snap.runningRuntimes?.first)
        try await s.stopRuntime(rt.key)
        let got11 = try await s.cancel(workspaceID: DemoHost.site, sessionID: "chat-demo-question")
        XCTAssertTrue(got11)

        do {
            _ = try await s.rpc.call("remote.nope", Optional<RPCConnection.Empty>.none, as: RPCConnection.Empty.self)
            XCTFail("an unknown method answered")
        } catch AlcoveError.rpc(code: let code, message: _) {
            XCTAssertEqual(code, -32601)
        }
    }
}
