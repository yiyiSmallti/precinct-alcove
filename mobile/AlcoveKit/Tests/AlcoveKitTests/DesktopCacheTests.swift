import XCTest
@testable import AlcoveKit

final class DesktopCacheTests: XCTestCase {
    private var folder: URL!
    private let key = Data(repeating: 1, count: 32)

    override func setUp() { folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString) }
    override func tearDown() { try? FileManager.default.removeItem(at: folder) }

    private func desktop(_ id: String, key: Data? = nil) -> TrustedDesktop {
        TrustedDesktop(deviceID: id, deviceName: "Mac", publicKey: key ?? self.key, fingerprint: "", safetyNumber: "",
                       directAddrs: [], pairedAt: Date())
    }

    private func snapshot(title: String = "Fix the build") throws -> RemoteSnapshot {
        try GoJSON.decoder.decode(RemoteSnapshot.self, from: Data("""
        {"device":{"deviceId":"d","deviceName":"Mac"},"role":"full","scratchId":"home",
         "workspaces":[{"id":"home","name":"home","dir":"/h"},{"id":"w","name":"Site","dir":"/h/site"}],
         "tasks":{"home":null,"w":[{"id":"t","title":"\(title)","runtime":"terminal","permission":"ask",
            "terminal":{"program":"claude","exited":true},"worktree":{"name":"x","path":"/secret/path","branch":"fix"}}]},
         "pendingApprovals":[{"workspaceId":"w","runtimeId":"r","request":{"requestId":"q","sessionId":"t","toolName":"bash","reason":"SECRET-REASON"}}],
         "availableRuntimes":[{"kind":"index","title":"Index","ready":true},{"kind":"codex","title":"Codex","ready":false}],
         "soul":{"name":"Ada"},"credentials":[{"id":"c","label":"SECRET-LABEL","provider":"p"}],
         "taskAlerts":[{"id":"a","at":1,"message":"SECRET-ALERT"}],
         "settings":{"defaultPermission":"ask","defaultRuntime":"codex","remote":{"signalUrl":"SECRET-URL"}}}
        """.utf8))
    }

    private var files: [URL] { (try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)) ?? [] }

    func testProjectsComeBackAfterARelaunch() throws {
        let at = Date()
        DesktopCache(folder: folder).save(try snapshot(), of: desktop("d"), at: at)
        // Another instance, as after a relaunch; the write may still run.
        let cache = DesktopCache(folder: folder)
        let written = expectation(for: NSPredicate { _, _ in !self.files.isEmpty }, evaluatedWith: nil)
        wait(for: [written], timeout: 5)
        let saved = try XCTUnwrap(cache.load(desktop("d")))
        XCTAssertEqual(saved.savedAt.timeIntervalSince(at), 0, accuracy: 0.01)
        let s = saved.snapshot(of: desktop("d"))
        XCTAssertEqual(s.workspaces.map(\.name), ["home", "Site"])
        XCTAssertEqual(s.scratchId, "home")
        XCTAssertEqual(s.settings.defaultPermission, "ask")
        XCTAssertEqual(s.settings.defaultRuntime, "codex")
        XCTAssertEqual(s.soul?.name, "Ada")
        XCTAssertEqual(s.availableRuntimes?.map(\.kind), ["index"])
        XCTAssertEqual(s.availableRuntimes?.first?.displayTitle, "内置执行者")
        XCTAssertFalse(s.readOnly)
        let task = try XCTUnwrap(s.tasks["w"]?.first)
        XCTAssertEqual(task.title, "Fix the build")
        XCTAssertTrue(task.isTerminal)
        XCTAssertEqual(task.terminal?.exited, true)
        XCTAssertEqual(task.worktree?.branch, "fix")
    }

    func testOnlyWhatBrowsingNeedsIsKept() throws {
        let cache = DesktopCache(folder: folder)
        cache.save(try snapshot(), of: desktop("d"))
        XCTAssertNotNil(cache.load(desktop("d")))
        let raw = try Data(contentsOf: try XCTUnwrap(files.first))
        for secret in ["SECRET", "/secret/path"] { XCTAssertNil(raw.range(of: Data(secret.utf8)), secret) }
        XCTAssertFalse(try XCTUnwrap(files.first).lastPathComponent.contains("d."))
    }

    func testAnotherKeyIsAnotherComputer() throws {
        let cache = DesktopCache(folder: folder)
        cache.save(try snapshot(), of: desktop("d"))
        XCTAssertNil(cache.load(desktop("d", key: Data(repeating: 2, count: 32))))
        XCTAssertTrue(files.isEmpty, "what another computer left is deleted")
        XCTAssertNil(cache.load(desktop("d")))
    }

    func testForgettingDeletesEvenWhatIsBeingWritten() throws {
        let cache = DesktopCache(folder: folder)
        cache.save(try snapshot(), of: desktop("a"))
        cache.save(try snapshot(), of: desktop("b"))
        cache.forget("a")
        XCTAssertNil(cache.load(desktop("a")))
        XCTAssertNotNil(cache.load(desktop("b")))
        cache.keep(only: [])
        XCTAssertNil(cache.load(desktop("b")))
    }

    func testDemoAndDamagedFiles() throws {
        let cache = DesktopCache(folder: folder)
        cache.save(try snapshot(), of: desktop(DemoDesktop.deviceID))
        XCTAssertNil(cache.load(desktop(DemoDesktop.deviceID)))
        cache.save(try snapshot(), of: desktop("d"))
        XCTAssertNotNil(cache.load(desktop("d")))
        try Data("x".utf8).write(to: try XCTUnwrap(files.first))
        XCTAssertNil(cache.load(desktop("d")))
        cache.save(try snapshot(), of: desktop("d"))
        XCTAssertNotNil(cache.load(desktop("d")))
    }

    /// A message written offline keeps the permission shown then.
    func testQueuedOfflineMessagePinsThePermission() throws {
        let cache = DesktopCache(folder: folder)
        cache.save(try snapshot(), of: desktop("d"))
        let s = try XCTUnwrap(cache.load(desktop("d"))).snapshot(of: desktop("d"))
        var box = MessageOutbox()
        box.enqueue(ChatDraft("hi"), at: ChatAddress(desktop: "d", publicKey: key, workspace: "w", session: nil),
                    defaultPermission: s.settings.defaultPermission)
        XCTAssertEqual(box.next(for: "d", publicKey: key)?.destination?.permission, "ask")
        XCTAssertNil(box.next(for: "d", publicKey: Data(repeating: 2, count: 32)))
    }
}
