import XCTest
@testable import AlcoveKit

final class AlertStoreTests: XCTestCase {
    private var folder: URL!
    private var store: AlertStore { AlertStore(folder: folder) }

    override func setUp() { folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString) }
    override func tearDown() { try? FileManager.default.removeItem(at: folder) }

    func testPayload() throws {
        let t = try XCTUnwrap(AlertTarget(userInfo: ["aps": [:], "alcove": ["d": "D", "w": "W", "s": "chat-1", "k": "approval", "r": "R", "n": 2]]))
        XCTAssertEqual(t, AlertTarget(desktop: "D", workspace: "W", session: "chat-1", request: "R", kind: .approval, waiting: 2))
        XCTAssertEqual(AlertTarget(userInfo: t.userInfo), t)
        XCTAssertNil(AlertTarget(userInfo: ["aps": [:]]), "an older computer")
        XCTAssertNil(AlertTarget(userInfo: ["alcove": ["s": "x"]]))
        let odd = try XCTUnwrap(AlertTarget(userInfo: ["alcove": ["d": "D", "s": "a b", "w": 3, "k": "later", "n": -5] as [String: Any]]))
        XCTAssertEqual(odd, AlertTarget(desktop: "D", kind: .other, waiting: 0))
    }

    func testTitleAndButtons() {
        let approval = AlertTarget(desktop: "D", workspace: "W", session: "s", request: "r", kind: .approval)
        XCTAssertNil(store.title(approval))
        XCTAssertEqual(store.category(approval), "ALCOVE_APPROVAL")
        var names = AlertNames(name: "Mac", sessions: ["s": .init(title: "Fix"), "term": .init(title: "sh", closed: true)], bots: ["b": "Ada"])
        store.save(names, of: "D")
        XCTAssertEqual(store.title(approval), "Mac · Fix")
        XCTAssertEqual(store.title(AlertTarget(desktop: "D", session: "new")), "Mac")
        XCTAssertEqual(store.title(AlertTarget(desktop: "D", bot: "b")), "Mac · Ada")
        let done = AlertTarget(desktop: "D", workspace: "W", session: "s", kind: .done)
        XCTAssertEqual(store.category(done), "ALCOVE_DONE")
        XCTAssertEqual(store.category(AlertTarget(desktop: "D", workspace: "W", session: "term", kind: .done)), AlertAction.plain)
        XCTAssertEqual(store.category(AlertTarget(desktop: "D", kind: .done)), AlertAction.plain)
        XCTAssertEqual(store.category(AlertTarget(desktop: "D", session: "s", kind: .approval)), AlertAction.plain)
        names.readOnly = true
        store.save(names, of: "D")
        XCTAssertEqual(store.category(approval), AlertAction.plain)
        XCTAssertEqual(store.category(done), AlertAction.plain)
    }

    func testCountsOverComputers() {
        XCTAssertNil(store.waiting)
        store.save(AlertCount(requests: 1, other: 2, at: Date(timeIntervalSince1970: 100)), of: "a")
        store.pushed(AlertTarget(desktop: "b", waiting: 3), at: Date(timeIntervalSince1970: 200))
        XCTAssertEqual(store.waiting, AlertCount(requests: 4, other: 2, at: Date(timeIntervalSince1970: 100)))
        store.pushed(AlertTarget(desktop: "a", waiting: 0), at: Date(timeIntervalSince1970: 300))
        XCTAssertEqual(store.waiting?.total, 5)
        store.pushed(AlertTarget(desktop: "a"))
        XCTAssertEqual(store.waiting?.total, 5)
        store.keep(only: ["a"])
        XCTAssertEqual(store.waiting?.total, 2)
        store.forget("a")
        XCTAssertNil(store.waiting)
    }
}
