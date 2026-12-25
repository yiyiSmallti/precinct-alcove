import XCTest
@testable import AlcoveKit

/// Index's own conversation on the desktop: the snapshot says whether the
/// desktop has it, and the demo answers for it as a desktop does.
final class ButlerTests: XCTestCase {
    private func snapshot(_ extra: String) throws -> RemoteSnapshot {
        try GoJSON.decoder.decode(RemoteSnapshot.self, from: Data("""
        {"device":{"deviceId":"d","deviceName":"Mac"},"role":"full","workspaces":[],"tasks":{}\(extra)}
        """.utf8))
    }

    /// An older desktop, or one without the assistant, leaves the fields
    /// out: the phone shows no butler and sends nothing to one.
    func testOlderDesktopHasNoButler() throws {
        let s = try snapshot("")
        XCTAssertFalse(s.assistant)
        XCTAssertTrue(s.assistantSessions.isEmpty)
    }

    func testDesktopWithButler() throws {
        let s = try snapshot(#", "assistant": true, "assistantSessions": ["task-a", "task-b"]"#)
        XCTAssertTrue(s.assistant)
        XCTAssertEqual(s.assistantSessions, ["task-a", "task-b"])
        // Round-tripped as the desktop wrote it, so what is saved and read
        // back again keeps saying so.
        let raw = try GoJSON.encoder.encode(s)
        let back = try GoJSON.decoder.decode(RemoteSnapshot.self, from: raw)
        XCTAssertTrue(back.assistant)
        XCTAssertEqual(back.assistantSessions, ["task-a", "task-b"])
        let text = String(decoding: raw, as: UTF8.self)
        XCTAssertTrue(text.contains("\"assistant\":true"))
        // The flag alone leaves the session list out.
        let bare = try GoJSON.encoder.encode(snapshot(#", "assistant": true"#))
        XCTAssertFalse(String(decoding: bare, as: UTF8.self).contains("assistantSessions"))
    }

    /// Only the flag, no sessions: the list stays empty, not nil-bearing.
    func testButlerBotIDIsTheRuntimesKind() {
        XCTAssertEqual(butlerBotID, Permission.indexKind)
    }

    private func session() -> RemoteSession { DemoDesktop.open(local: DeviceIdentity.generate(name: "测试手机"), host: DemoHost(pace: 0.05)) }

    /// The demo computer has the butler, and her conversation opens with a
    /// history under her botId; the demo does not take messages for her.
    func testDemoOffersButlerConversation() async throws {
        let s = session()
        defer { s.close() }
        let snap = try await s.snapshot()
        XCTAssertTrue(snap.assistant)
        let h = try await s.botHistory(botID: butlerBotID)
        XCTAssertEqual(h.botId, butlerBotID)
        XCTAssertFalse(h.messages.isEmpty)
        XCTAssertEqual(h.messages.first?.from, "bot")
        do {
            try await s.botSend(botID: butlerBotID, text: "你好")
            XCTFail("the demo took a message for the butler")
        } catch AlcoveError.rpc(code: let code, message: _) {
            XCTAssertEqual(code, -32602)
        }
    }
}

/// Where 消息's own composer sends, and what it says: decided in one place
/// for every page that draws it.
final class ComposerTargetTests: XCTestCase {
    /// A desktop with Index's conversation: the composer writes to her, by
    /// the name the desktop gives her, and shows none of a task's options.
    func testButlerWhenDesktopHasHer() {
        let t = ComposerTarget.of(assistant: true, butlerName: "阿青", executorName: "内置执行者")
        XCTAssertEqual(t, .butler("阿青"))
        XCTAssertTrue(t.isButler)
        XCTAssertFalse(t.showsTaskOptions)
        XCTAssertEqual(t.placeholder, "给 阿青 发消息…")
    }

    /// A desktop without her (older, or the assistant not installed): the
    /// composer starts a task on the built-in executor, named as that, and
    /// offers the task's options. Nothing points at an Index who is not.
    func testTaskWhenDesktopHasNoButler() {
        let t = ComposerTarget.of(assistant: false, butlerName: "阿青", executorName: "内置执行者")
        XCTAssertEqual(t, .task("内置执行者"))
        XCTAssertFalse(t.isButler)
        XCTAssertTrue(t.showsTaskOptions)
        XCTAssertEqual(t.placeholder, "给 内置执行者 发消息…")
        XCTAssertFalse(t.placeholder.contains("阿青"))
    }

    /// A message sent with only files has no text: the bubble names them.
    func testFilesAreShownWhenTextIsEmpty() {
        let png = BotMessage(id: "a", from: "me", text: nil, files: ["截图.png"])
        XCTAssertEqual(png.shownText, "图片：截图.png")
        let two = BotMessage(id: "b", from: "me", text: "", files: ["a.pdf", "b.md"])
        XCTAssertEqual(two.shownText, "文件：a.pdf、文件：b.md")
        // With text, the names follow it.
        let both = BotMessage(id: "c", from: "me", text: "看看这个", files: ["笔记.md"])
        XCTAssertEqual(both.shownText, "看看这个 · 文件：笔记.md")
        // Without files, the text as it is.
        XCTAssertEqual(BotMessage(id: "d", from: "bot", text: "你好", files: nil).shownText, "你好")
        XCTAssertEqual(BotMessage(id: "e", from: "bot", text: "  ", files: nil).shownText, "")
    }

    /// The names come over the wire as the desktop sends them.
    func testFilesDecodedFromWire() throws {
        let msgs = try GoJSON.decoder.decode(BotHistoryResponse.self, from: Data(
            #"{"botId":"index","messages":[{"id":"f","from":"me","files":["x.png"],"ts":"2026-05-20T00:00:00Z"}]}"#.utf8)).messages
        XCTAssertEqual(msgs.first?.files, ["x.png"])
        XCTAssertEqual(msgs.first?.shownText, "图片：x.png")
    }
}
