import XCTest
@testable import AlcoveKit

final class MobileToolsTests: XCTestCase {
    func testQueueIsolationOrderingAndRestore() throws {
        let a = ChatAddress(desktop: "one", workspace: "w", session: "s")
        let b = ChatAddress(desktop: "two", workspace: "w", session: "s")
        let c = ChatAddress(desktop: "one", workspace: "w", session: "other")
        var store = MessageOutbox()
        var draft = ChatDraft("first")
        try draft.add(ChatFile(name: "a.png", data: Data([0, 1, 2])))
        store.save(draft, at: a)
        store.enqueue(draft, at: a)
        store.enqueue(ChatDraft("later"), at: a)
        store.enqueue(ChatDraft("second"), at: c)
        store.save(draft, at: b)
        XCTAssertNil(store.drafts[a])
        XCTAssertNil(store.next(for: b.desktop))
        let first = try XCTUnwrap(store.next(for: a.desktop))
        store.pause(first.id, true)
        XCTAssertEqual(store.next(for: a.desktop)?.address, c)
        var restored = try MessageOutbox.restore(from: PropertyListEncoder().encode(store))
        XCTAssertNil(restored.next(for: a.desktop))
        restored.pause(first.id, false)
        XCTAssertEqual(restored.next(for: a.desktop)?.draft, draft)
        restored.remove(first.id)
        XCTAssertNil(restored.next(for: a.desktop))
        restored.forget(a.desktop)
        XCTAssertTrue(restored.queue.isEmpty)
        XCTAssertEqual(restored.drafts[b], draft)
    }

    func testAttachmentLimits() throws {
        var draft = ChatDraft()
        XCTAssertThrowsError(try draft.add(ChatFile(name: "../a", data: Data())))
        try draft.add(ChatFile(name: "a", data: Data(count: 8 << 20)))
        XCTAssertThrowsError(try draft.add(ChatFile(name: "b", data: Data([1]))))
        XCTAssertEqual(draft.files.count, 1)
    }

    func testGitStatusPreservesBothColumns() throws {
        let json = #"{"branch":"main","files":[{"path":"a","status":"MM"},{"path":"b","status":"??"},{"path":"c","status":"A "}]}"#
        let status = try JSONDecoder().decode(GitStatus.self, from: Data(json.utf8))
        XCTAssertEqual(status.files.filter(\.staged).map(\.path), ["a", "c"])
        XCTAssertEqual(status.files.filter(\.unstaged).map(\.path), ["a", "b"])
    }
}

private final class MobileTestChannel: MessageChannel {
    private let responses = AsyncStream<Data>.makeStream()

    func receive() async throws -> Data {
        for await response in responses.stream { return response }
        throw AlcoveError.closed
    }

    func send(_ data: Data) throws {
        let request = try XCTUnwrap(JSONValue.parse(data))
        let params = request["params"]
        let result: Any
        switch request["method"].string {
        case "remote.files.write":
            XCTAssertEqual(params["revision"].string, "old")
            XCTAssertEqual(params["text"].stringValue, "")
            result = ["revision": "new"]
        case "remote.task.sendFiles":
            XCTAssertEqual(params["mode"].string, "queue")
            XCTAssertEqual(params["attachments"].array.first?["data"].string, "AAEC")
            result = ["workspaceId": "w", "sessionId": "s", "runtimeId": "r"]
        case "remote.pr.list":
            result = ["prs": [["number": 4, "title": "Fix", "body": "", "url": "",
                               "isDraft": false, "headRefName": "fix", "baseRefName": "main",
                               "headRefOid": String(repeating: "a", count: 40)]]]
        case "remote.pr.merge":
            XCTAssertTrue(params["confirmed"].bool)
            XCTAssertEqual(params["head"].string, String(repeating: "a", count: 40))
            XCTAssertEqual(params["strategy"].string, "squash")
            XCTAssertEqual(params["number"].int, 4)
            result = ["ok": true]
        case "remote.terminal.start":
            XCTAssertEqual(params["program"].string, "shell")
            result = ["sessionId": "term-1"]
        default:
            XCTFail(request["method"].string)
            throw AlcoveError.closed
        }
        XCTAssertEqual(params["workspaceId"].string, "w")
        var response = try JSONSerialization.data(withJSONObject: ["id": request["id"].int, "result": result])
        response.append(10)
        responses.continuation.yield(response)
    }

    func close() { responses.continuation.finish() }
}

extension MobileToolsTests {
    func testMobileRPC() async throws {
        let peer = RemotePeer(deviceID: "host", deviceName: "Computer", publicKey: Data(),
                              fingerprint: "", safetyNumber: "", directAddrs: [])
        let session = RemoteSession(peer: peer, transport: .demo, rpc: RPCConnection(channel: MobileTestChannel()))
        defer { session.close() }
        let revision = try await session.saveFile("w", path: "a", revision: "old", text: "")
        XCTAssertEqual(revision, "new")
        let message = ChatDraft(files: [ChatFile(name: "a", data: Data([0, 1, 2]))])
        let address = ChatAddress(desktop: "host", workspace: "w", session: "s")
        let reply = try await session.deliver(message, to: address, queued: true)
        XCTAssertEqual(reply.sessionId, "s")
        let prs = try await session.pullRequests("w")
        try await session.merge("w", confirmedPR: XCTUnwrap(prs.first), strategy: "squash")
        let shell = try await session.startShell("w")
        XCTAssertEqual(shell, "term-1")
    }
}
