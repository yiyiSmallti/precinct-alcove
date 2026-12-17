import XCTest
@testable import AlcoveKit

final class MobileToolsTests: XCTestCase {
    func testQueueIsolationOrderingAndRestore() throws {
        let a = ChatAddress(desktop: "one", publicKey: Data([1]), workspace: "w", session: "s")
        let b = ChatAddress(desktop: "two", publicKey: Data([1]), workspace: "w", session: "s")
        let c = ChatAddress(desktop: "one", publicKey: Data([1]), workspace: "w", session: "other")
        var store = MessageOutbox()
        var draft = ChatDraft("first")
        try draft.add(ChatFile(name: "a.png", data: Data([0, 1, 2])))
        store.save(draft, at: a)
        store.enqueue(draft, at: a, defaultPermission: Permission.ask)
        store.enqueue(ChatDraft("later"), at: a, defaultPermission: Permission.ask)
        store.enqueue(ChatDraft("second"), at: c, defaultPermission: Permission.ask)
        store.save(draft, at: b)
        XCTAssertNil(store.drafts[a])
        XCTAssertNil(store.next(for: b.desktop, publicKey: Data([1])))
        let first = try XCTUnwrap(store.next(for: a.desktop, publicKey: Data([1])))
        store.pause(first.id, true)
        XCTAssertEqual(store.next(for: a.desktop, publicKey: Data([1]))?.address, c)
        var restored = try MessageOutbox.restore(from: PropertyListEncoder().encode(store))
        XCTAssertNil(restored.next(for: a.desktop, publicKey: Data([1])))
        restored.pause(first.id, false)
        XCTAssertEqual(restored.next(for: a.desktop, publicKey: Data([1]))?.draft, draft)
        restored.remove(first.id)
        XCTAssertNil(restored.next(for: a.desktop, publicKey: Data([1])))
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
            if params["sessionId"].string.isEmpty { XCTAssertEqual(params["permission"].string, Permission.ask) }
            XCTAssertEqual(params["attachments"].array.first?["data"].string, "AAEC")
            result = ["workspaceId": "w", "sessionId": "s", "runtimeId": "r"]
        case "remote.pr.list":
            result = ["checksBase": true, "prs": [["number": 4, "title": "Fix", "body": "", "url": "",
                               "isDraft": false, "headRefName": "fix", "baseRefName": "main",
                               "headRefOid": String(repeating: "a", count: 40)]]]
        case "remote.git.commit":
            XCTAssertEqual(params["branch"].string, "main")
            XCTAssertEqual(params["revision"].string, "v1")
            result = ["ok": true]
        case "remote.pr.merge":
            XCTAssertEqual(params["base"].string, "main")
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
        let peer = RemotePeer(deviceID: "host", deviceName: "Computer", publicKey: Data([1]),
                              fingerprint: "", safetyNumber: "", directAddrs: [])
        let session = RemoteSession(peer: peer, transport: .demo, rpc: RPCConnection(channel: MobileTestChannel()))
        defer { session.close() }
        let revision = try await session.saveFile("w", path: "a", revision: "old", text: "")
        XCTAssertEqual(revision, "new")
        let message = ChatDraft(files: [ChatFile(name: "a", data: Data([0, 1, 2]))])
        let address = ChatAddress(desktop: "host", publicKey: Data([1]), workspace: "w", session: "s")
        let reply = try await session.deliver(message, to: address, queued: true)
        XCTAssertEqual(reply.sessionId, "s")
        let new = ChatAddress(desktop: "host", publicKey: peer.publicKey, workspace: "w", session: nil)
        var box = MessageOutbox()
        box.enqueue(message, at: new, defaultPermission: Permission.ask)
        let frozen = try XCTUnwrap(box.queue.first?.destination)
        _ = try await session.deliver(message, to: frozen, queued: true)
        for invalid in [new, ChatAddress(desktop: "host", publicKey: Data([2]), workspace: "w", session: "s")] {
            do {
                _ = try await session.deliver(message, to: invalid, queued: true)
                XCTFail("unverified delivery")
            } catch AlcoveError.refused { }
        }
        let status = try JSONDecoder().decode(GitStatus.self, from: Data(#"{"branch":"main","revision":"v1","files":[]}"#.utf8))
        try await session.commit("w", message: "ok", reviewed: status)
        let prs = try await session.pullRequests("w")
        try await session.merge("w", confirmedPR: XCTUnwrap(prs.first), strategy: "squash")
        let shell = try await session.startShell("w")
        XCTAssertEqual(shell, "term-1")
    }
}
