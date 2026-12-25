import XCTest
@testable import AlcoveKit

final class RuntimeNamesTests: XCTestCase {
    private func provider(_ kind: String, _ title: String, ready: Bool = true) -> RuntimeProvider {
        RuntimeProvider(kind: kind, title: title, builtin: nil, plugin: nil, ready: ready, readOnly: nil)
    }

    private func bot(_ id: String, _ source: String) -> BotSummary {
        BotSummary(id: id, name: id, signature: nil, avatar: nil, source: source, home: "d",
                   homeName: nil, status: "online", busy: nil, busyOn: nil, assign: nil)
    }

    func testBuiltinExecutorKind() {
        for kind in ["index", "INDEX", "dsh", "", "index-native"] {
            XCTAssertTrue(Permission.isBuiltinExecutor(kind), kind)
            XCTAssertEqual(Permission.executorKey(kind), Permission.indexKind, kind)
        }
        XCTAssertFalse(Permission.isBuiltinExecutor("codex"))
        XCTAssertFalse(Permission.isBuiltinExecutor("claude-code"))
        XCTAssertEqual(Permission.executorKey("claude-code"), "claude")
    }

    func testBuiltinTitleComesFromKindNotDesktopTitle() {
        // An older desktop still titles the provider "Index"; the phone
        // names the runtime by its kind instead.
        XCTAssertEqual(provider("index", "Index").displayTitle, "内置执行者")
        XCTAssertEqual(provider("dsh", "Index").displayTitle, "内置执行者")
        XCTAssertEqual(provider("index", "Built-in").displayTitle, "内置执行者")
        XCTAssertEqual(provider("codex", "Codex").displayTitle, "Codex")
    }

    func testLocalAgentBotHiddenOnlyWhenExecutorIsOffered() {
        let claude = bot("claude", "local-agent")
        XCTAssertTrue(claude.hiddenInContactList(providers: [provider("claude-code", "Claude Code")]))
        XCTAssertFalse(claude.hiddenInContactList(providers: [provider("claude-code", "Claude Code", ready: false)]))
        XCTAssertFalse(claude.hiddenInContactList(providers: []))
        XCTAssertTrue(bot("codex", "local-agent").hiddenInContactList(providers: [provider("codex", "Codex")]))
        // A bot the user made, even with a CLI's id, is not a local-agent entry.
        XCTAssertFalse(bot("helper", "self").hiddenInContactList(providers: [provider("codex", "Codex")]))
    }
}
