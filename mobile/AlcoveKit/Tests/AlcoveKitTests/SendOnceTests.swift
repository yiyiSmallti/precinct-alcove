import XCTest
@testable import AlcoveKit

final class SendOnceTests: XCTestCase {
    private let key = Data(repeating: 1, count: 32)
    private var address: ChatAddress { ChatAddress(desktop: "d", publicKey: key, workspace: "w", session: "s") }

    private func next(_ box: MessageOutbox, once: Bool) -> UUID? { box.next(for: "d", publicKey: key, sendOnce: once)?.id }

    func testCutOffMessageGoesAgainOnlyWhereItCannotArriveTwice() {
        var box = MessageOutbox()
        box.enqueue(ChatDraft("a"), at: address, defaultPermission: Permission.ask)
        let id = box.queue[0].id
        XCTAssertEqual(next(box, once: false), id)

        box.sending(id, once: true)
        box.failed(id, refused: false)
        XCTAssertEqual(next(box, once: true), id, "same id, so it can go again")

        box.failed(id, refused: true)
        XCTAssertNil(next(box, once: true), "a refusal waits for a tap")
        box.pause(id, false)
        box.sending(id, once: false)
        box.failed(id, refused: false)
        XCTAssertNil(next(box, once: false))
        XCTAssertNil(next(box, once: true), "the computer was updated since: it does not know the first try")
        box.pause(id, false)
        box.sending(id, once: true)
        box.failed(id, refused: false)
        XCTAssertNil(next(box, once: true))
    }

    func testRestoredMessagesFollowTheSameRule() async throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: folder) }
        let url = folder.appendingPathComponent("messages.plist")
        let archive = MailArchive(url: url)
        var box = try await archive.load()
        func at(_ s: String) -> ChatAddress { ChatAddress(desktop: "d", publicKey: key, workspace: "w", session: s) }
        for s in ["waiting", "once", "plain", "refused"] { box.enqueue(ChatDraft(s), at: at(s), defaultPermission: Permission.ask) }
        try await archive.write(box, revision: 1)
        let ids = box.queue.map(\.id)
        box.sending(ids[1], once: true)
        box.sending(ids[2], once: false)
        box.failed(ids[3], refused: true)
        try await archive.write(box, revision: 2)
        var restored = try await MailArchive(url: url).load()
        XCTAssertEqual(restored.queue.map(\.attempt), [.waiting, .once, .plain, .refused])
        XCTAssertNil(next(restored, once: false), "as before, a restored message waits for a tap")
        XCTAssertEqual(next(restored, once: true), ids[0])
        restored.remove(ids[0])
        XCTAssertEqual(next(restored, once: true), ids[1])
        restored.remove(ids[1])
        XCTAssertNil(next(restored, once: true))
    }

    /// Queued by a version that sent no messageId: it may have arrived.
    func testOlderMessagesWaitForATap() throws {
        var box = MessageOutbox()
        box.enqueue(ChatDraft("a"), at: address, defaultPermission: Permission.ask)
        var message = box.queue[0]
        message.attempt = nil
        XCTAssertNil(next(MessageOutbox(restoring: [message], drafts: [:]), once: true))
    }

    func testRefusedOrCutOff() {
        XCTAssertTrue(MessageOutbox.refused(AlcoveError.rpc(code: -32602, message: "x")))
        XCTAssertTrue(MessageOutbox.refused(AlcoveError.refused("x")))
        for e in [AlcoveError.closed, .timeout("x"), .notConnected] { XCTAssertFalse(MessageOutbox.refused(e)) }
        XCTAssertFalse(MessageOutbox.refused(URLError(.networkConnectionLost)))
    }

    func testRepeatIsAnsweredWithTheFirst() async throws {
        let session = DemoDesktop.open(local: DeviceIdentity.generate(name: "p"))
        defer { session.close() }
        let snap = try await session.snapshot()
        XCTAssertTrue(snap.sendOnce)
        let id = UUID()
        let a = try await session.send(workspaceID: DemoHost.sample, sessionID: nil, text: "hi", messageID: id)
        let b = try await session.send(workspaceID: DemoHost.sample, sessionID: nil, text: "hi", messageID: id)
        XCTAssertEqual(a, b)
        let after = try await session.snapshot()
        XCTAssertEqual(after.tasks[DemoHost.sample]?.count, (snap.tasks[DemoHost.sample]?.count ?? 0) + 1)
        let old = try GoJSON.decoder.decode(RemoteSnapshot.self, from: Data(#"{"device":{"deviceId":"d","deviceName":"m"}}"#.utf8))
        XCTAssertFalse(old.sendOnce)
    }
}
