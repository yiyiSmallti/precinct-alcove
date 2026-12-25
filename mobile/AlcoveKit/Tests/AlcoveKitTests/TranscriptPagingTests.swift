import XCTest
@testable import AlcoveKit

final class TranscriptPagingTests: XCTestCase {
    private func entry(_ i: Int) -> TranscriptEntryData {
        switch i % 4 {
        case 0: return TranscriptEntryData(kind: "user", text: "q\(i)")
        case 1, 2: return TranscriptEntryData(kind: "tool", callId: "c\(i)", toolName: "bash", args: "a\(i)", result: "r\(i)", done: true)
        default: return TranscriptEntryData(kind: "assistant", text: "a\(i)")
        }
    }

    private func page(_ r: Range<Int>, seq: Int = 100) -> TranscriptSnapshot {
        TranscriptSnapshot(title: "t", seq: seq, entries: r.map(entry))
    }

    private func event(_ type: String, _ seq: Int, _ data: [String: Any]) -> JSONValue {
        JSONValue(any: ["sessionId": "s", "event": ["type": type, "seq": seq, "data": data] as [String: Any]] as [String: Any])
    }

    private func result(_ call: String, _ text: String, _ seq: Int) -> JSONValue {
        event("tool/result", seq, ["message": ["toolCallId": call, "content": [["type": "text", "text": text]]] as [String: Any]])
    }

    private func say(_ text: String, _ seq: Int) -> JSONValue {
        event("user/message", seq, ["source": ["kind": "user"], "content": [["type": "text", "text": text]]])
    }

    func testEarlierPageKeepsTheRowsShown() {
        let s = TranscriptSession(id: "s")
        s.restore(page(140..<200), at: 140)
        s.apply(method: "session.event", params: say("new", 101))
        let shown = s.rows
        XCTAssertEqual(s.start, 140)

        // A page that does not end where the rows begin is not taken.
        XCTAssertFalse(s.prepend(page(70..<130), at: 70))
        XCTAssertEqual(s.rows, shown)

        XCTAssertTrue(s.prepend(page(80..<140), at: 80))
        XCTAssertEqual(Array(s.rows.suffix(shown.count)), shown)
        XCTAssertTrue(s.prepend(page(0..<80), at: 0))
        XCTAssertEqual(s.start, 0)
        XCTAssertEqual(s.rows.count, 201)
        XCTAssertEqual(Set(s.rows.map(\.id)).count, 201)
        XCTAssertEqual(s.rows.map(\.id), s.rows.map(\.id).sorted())
        XCTAssertEqual(Array(s.rows.suffix(shown.count)), shown)
        s.apply(method: "session.event", params: say("newer", 102))
        XCTAssertGreaterThan(s.rows[201].id, s.rows[200].id)
    }

    private func numbered(_ r: [Int]) -> TranscriptSnapshot {
        TranscriptSnapshot(seq: 100, entries: r.map { var e = entry($0); e.uid = "s#\($0)"; return e })
    }

    /// The desktop removed or gained entries before those shown: their
    /// places moved, their uids did not.
    func testEarlierPageJoinsByUIDWhenPlacesMoved() {
        for (at, page, start) in [(79, Array(80...140), 79), // as asked
                                  (76, Array(80...140), 76), // 3 removed before the page
                                  (82, Array(83...143), 82)] { // or after: it reaches into what is shown
            let s = TranscriptSession(id: "s")
            s.restore(numbered(Array(140..<200)), at: 140)
            let shown = s.rows
            XCTAssertTrue(s.prepend(numbered(page), at: at))
            XCTAssertEqual(s.start, start)
            XCTAssertEqual(s.rows.map(\.text), numbered(Array(page[0]..<200)).entries!.map { $0.text ?? "" })
            XCTAssertEqual(Array(s.rows.suffix(60)), shown)
            XCTAssertEqual(Set(s.rows.map(\.id)).count, s.rows.count)
            XCTAssertEqual(s.rows.map(\.id), s.rows.map(\.id).sorted())
        }
        let s = TranscriptSession(id: "s")
        s.restore(numbered(Array(140..<200)), at: 140)
        XCTAssertFalse(s.prepend(numbered(Array(60..<121)), at: 80), "its first entry is gone")
        XCTAssertEqual(s.rows.count, 60)
        XCTAssertEqual(s.saved(limit: 1).snapshot.entries?.first?.uid, "s#199")
    }

    /// Reloaded after a reconnect with entries the phone never heard of, and
    /// without some it made of streamed text.
    func testReloadKeepsTheIDsOfTheSameRows() {
        let s = TranscriptSession(id: "s")
        s.restore(page(140..<200), at: 140)
        s.apply(method: "session.live", params: JSONValue(any: ["sessionId": "s", "kind": "chunk", "turn": 1, "step": 1, "attempt": "x",
            "chunk": ["type": "reasoning-delta", "index": 0, "text": "hm"]] as [String: Any]))
        s.apply(method: "session.event", params: say("new", 101))
        let before = Dictionary(uniqueKeysWithValues: s.rows.map { ($0.text + $0.args, $0.id) })
        var next = page(141..<200, seq: 105)
        next.entries! += [TranscriptEntryData(kind: "user", text: "new"), TranscriptEntryData(kind: "assistant", text: "missed")]
        s.restore(next, at: 141)
        for r in s.rows where r.text != "missed" { XCTAssertEqual(r.id, before[r.text + r.args], r.text) }
        let ids = s.rows.map(\.id)
        XCTAssertEqual(ids, ids.sorted())
        XCTAssertEqual(Set(ids).count, ids.count)
        XCTAssertTrue(s.prepend(page(81..<141), at: 81))
        XCTAssertEqual(Set(s.rows.map(\.id)).count, s.rows.count)
    }

    func testResultOfACallOnAnEarlierPage() {
        let s = TranscriptSession(id: "s")
        s.restore(page(4..<8), alive: true, at: 4)
        let shown = s.rows
        XCTAssertFalse(s.apply(method: "session.event", params: result("c2", "late", 101)))
        XCTAssertFalse(s.apply(method: "session.live", params: JSONValue(any: ["sessionId": "s", "kind": "tool-output", "callId": "c2", "text": "out"])))
        XCTAssertEqual(s.rows, shown, "no nameless call")
        var older = page(0..<4)
        older.entries![2].done = false
        older.entries![2].result = nil
        XCTAssertTrue(s.prepend(older, at: 0, alive: true))
        XCTAssertEqual(s.rows[2].result, "late")
        XCTAssertFalse(s.rows[2].isError)
        XCTAssertTrue(s.rows[2].done)
    }

    func testResultOfARestoredCallFindsIt() {
        let s = TranscriptSession(id: "s")
        var snap = page(4..<7)
        snap.entries![2].done = false
        s.restore(snap, alive: true, at: 4)
        XCTAssertTrue(s.apply(method: "session.event", params: result("c6", "done", 101)))
        XCTAssertEqual(s.rows.count, 3)
        XCTAssertEqual(s.rows[2].result, "done")
        XCTAssertFalse(s.busy)
    }

    /// What was buffered before the page came is folded after it, and says
    /// nothing twice.
    func testBufferedEventsOfTheSavedPageAreNotShownTwice() {
        let s = TranscriptSession(id: "s")
        s.restore(page(140..<200), at: 140)
        let shown = s.rows
        s.apply(method: "session.live", params: JSONValue(any: ["sessionId": "s", "kind": "tool-output", "callId": "c198", "text": "out"]))
        s.apply(method: "session.event", params: event("tool/call", 98, ["callId": "c198", "name": "bash", "arguments": "a198"]))
        s.apply(method: "session.event", params: result("c198", "r198", 99))
        s.apply(method: "session.event", params: result("c2", "r2", 40))
        XCTAssertEqual(s.rows, shown)
    }

    func testUnfinishedCallOnAnEarlierPageEndsWithItsTurn() {
        let s = TranscriptSession(id: "s")
        s.restore(page(4..<8), alive: true, at: 4)
        var older = page(0..<4)
        older.entries![1].done = false
        s.prepend(older, at: 0, alive: true)
        XCTAssertTrue(s.rows[1].done, "a later turn began")
    }

    func testSavedCopyRestoresTheSame() {
        let s = TranscriptSession(id: "s")
        s.restore(page(140..<200), at: 140)
        s.apply(method: "session.event", params: say("new", 101))
        let (snap, at) = s.saved(limit: 30)
        XCTAssertEqual(at, 171)
        XCTAssertEqual(snap.seq, 101)
        let again = TranscriptSession(id: "s")
        again.restore(snap, at: at)
        XCTAssertEqual(again.rows.map(\.text), Array(s.rows.suffix(30)).map(\.text))
        XCTAssertTrue(again.prepend(page(111..<171), at: 111), "its earlier entries can still be loaded")
        XCTAssertTrue(again.apply(method: "session.event", params: result("c198", "x", 102)))
        XCTAssertEqual(again.rows.count, 90, "calls keep their ids in the copy")
    }

    func testDemoAnswersPagesAndOldDesktopsSendAll() throws {
        let all = TranscriptResponse(snapshot: page(0..<130), found: true)
        XCTAssertEqual(all.first, 0)
        XCTAssertNil(DemoHost.page(all, limit: nil, before: nil, etag: nil).paged)
        let newest = DemoHost.page(all, limit: 60, before: nil, etag: nil)
        XCTAssertEqual(newest.first, 70)
        XCTAssertEqual(newest.total, 130)
        XCTAssertEqual(newest.snapshot.entries?.count, 60)
        let last = DemoHost.page(all, limit: 60, before: 10, etag: nil)
        XCTAssertEqual(last.first, 0)
        XCTAssertEqual(last.snapshot.entries?.count, 10)
        let same = DemoHost.page(all, limit: 60, before: nil, etag: newest.etag)
        XCTAssertEqual(same.unchanged, true)
        XCTAssertNil(same.snapshot.entries)
        let old = try GoJSON.decoder.decode(TranscriptResponse.self, from: Data(#"{"snapshot":{"seq":3,"entries":[{"kind":"user","text":"a"}]},"found":true}"#.utf8))
        XCTAssertEqual(old.first, 0)
        XCTAssertNil(old.etag)
    }

    func testShelfKeepsWhatIsHeldOrMustStay() {
        final class Item { let busy: Bool; init(_ busy: Bool = false) { self.busy = busy } }
        var shelf = RecentShelf<Item>(limit: 2)
        shelf.use(Item(true), id: "busy")
        let onScreen = Item()
        shelf.use(onScreen, id: "screen")
        for i in 0..<5 { shelf.use(Item(), id: "\(i)"); shelf.trim { $0.busy } }
        XCTAssertNotNil(shelf["busy"])
        XCTAssertTrue(shelf["screen"] === onScreen)
        XCTAssertNil(shelf["2"])
        XCTAssertNotNil(shelf["4"])
        XCTAssertEqual(shelf.all.count, 3)
        shelf.remove { $0.busy }
        XCTAssertNil(shelf["busy"])
        shelf.removeAll()
        XCTAssertNil(shelf["screen"])
    }
}
