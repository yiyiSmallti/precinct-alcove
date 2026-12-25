import XCTest
@testable import AlcoveKit

final class ConversationCacheTests: XCTestCase {
    private var folder: URL!
    private let key = Data(repeating: 1, count: 32)

    override func setUp() { folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString) }
    override func tearDown() { try? FileManager.default.removeItem(at: folder) }

    private func desktop(_ id: String, key: Data? = nil) -> TrustedDesktop {
        TrustedDesktop(deviceID: id, deviceName: "Mac", publicKey: key ?? self.key, fingerprint: "", safetyNumber: "", directAddrs: [], pairedAt: Date())
    }

    private func conversation(_ session: String, entries: Int = 3, text: String = "x", start: Int = 10) -> SavedConversation {
        SavedConversation(publicKey: key, savedAt: Date(), workspace: "w", session: session,
                          snapshot: TranscriptSnapshot(title: "T", seq: 9, entries: (0..<entries).map { TranscriptEntryData(kind: "user", text: "\($0)" + text) }),
                          start: start, etag: "e")
    }

    private var files: [String] {
        (FileManager.default.enumerator(atPath: folder.path)?.allObjects as? [String] ?? []).filter { $0.hasSuffix(".chat") }
    }

    func testRoundTripBoundToTheKeyAndTheProject() throws {
        let cache = ConversationCache(folder: folder)
        cache.save(conversation("s"), of: desktop("d"))
        let saved = try XCTUnwrap(cache.load(desktop("d"), workspace: "w", session: "s"))
        XCTAssertEqual(saved.start, 10)
        XCTAssertEqual(saved.etag, "e")
        XCTAssertEqual(saved.snapshot.entries?.count, 3)
        XCTAssertNil(cache.load(desktop("other"), workspace: "w", session: "s"))
        XCTAssertNil(cache.load(desktop("d", key: Data(repeating: 2, count: 32)), workspace: "w", session: "s"))
        XCTAssertEqual(files, [], "a copy of another key is deleted")
        // The demo computer and a record without a key are never saved.
        cache.save(conversation("s"), of: desktop(DemoDesktop.deviceID))
        cache.save(conversation("s"), of: desktop("d", key: Data()))
        XCTAssertNil(cache.load(desktop("d"), workspace: "w", session: "s"))
        XCTAssertEqual(files, [])
    }

    func testBounds() throws {
        var limits = ConversationCache.Limits()
        limits.conversations = 2
        limits.entries = 4
        limits.field = 100
        limits.conversation = 2000
        let cache = ConversationCache(folder: folder, limits: limits)
        cache.save(conversation("long", entries: 10), of: desktop("d"))
        let long = try XCTUnwrap(cache.load(desktop("d"), workspace: "w", session: "long"))
        XCTAssertEqual(long.snapshot.entries?.map(\.text), ["6x", "7x", "8x", "9x"])
        XCTAssertEqual(long.start, 16)
        XCTAssertNil(long.etag, "a shortened copy is not the computer's answer")

        cache.save(conversation("wide", entries: 1, text: String(repeating: "字", count: 5000)), of: desktop("d"))
        let wide = try XCTUnwrap(cache.load(desktop("d"), workspace: "w", session: "wide"))
        XCTAssertLessThan(try XCTUnwrap(wide.snapshot.entries?.first?.text).utf8.count, 110)
        XCTAssertNil(wide.etag)

        Thread.sleep(forTimeInterval: 0.02)
        cache.save(conversation("third"), of: desktop("e"))
        XCTAssertNotNil(cache.load(desktop("e"), workspace: "w", session: "third"))
        XCTAssertEqual(files.count, 2)
        XCTAssertNil(cache.load(desktop("d"), workspace: "w", session: "long"), "the one saved longest ago goes")
    }

    func testForgetting() {
        let cache = ConversationCache(folder: folder)
        for d in ["a", "b"] { for s in ["1", "2"] { cache.save(conversation(s), of: desktop(d)) } }
        cache.keep(only: ["1"], of: "a")
        XCTAssertNil(cache.load(desktop("a"), workspace: "w", session: "2"))
        XCTAssertNotNil(cache.load(desktop("a"), workspace: "w", session: "1"))
        cache.forget("a")
        XCTAssertNil(cache.load(desktop("a"), workspace: "w", session: "1"))
        XCTAssertNotNil(cache.load(desktop("b"), workspace: "w", session: "2"))
        cache.keep(onlyDesktops: ["a"])
        XCTAssertNil(cache.load(desktop("b"), workspace: "w", session: "2"))
        cache.save(conversation("1"), of: desktop("a"))
        cache.removeAll()
        XCTAssertEqual(files, [])
    }
}
