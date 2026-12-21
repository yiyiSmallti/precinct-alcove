import Foundation
import XCTest
@testable import AlcoveKit

private final class NotificationChannel: MessageChannel, @unchecked Sendable {
    private let lock = NSLock()
    private(set) var sent: [Data] = []

    func receive() async throws -> Data { throw AlcoveError.closed }

    func send(_ p: Data) throws {
        lock.lock()
        sent.append(p)
        lock.unlock()
    }

    func close() {}
}

final class RPCNotificationTests: XCTestCase {
    func testNotificationHasNoRequestIDOrReplyBookkeeping() throws {
        let channel = NotificationChannel()
        let rpc = RPCConnection(channel: channel)
        rpc.notify(RemoteMethod.screenInput, ScreenInputRequest(kind: "move", x: 0.25, y: 0.5))

        let data = try XCTUnwrap(channel.sent.first)
        let root = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(root["method"] as? String, RemoteMethod.screenInput)
        XCTAssertNil(root["id"])
        XCTAssertNotNil(root["params"])
        XCTAssertTrue(rpc.isIdle)
    }

    func testInputRequestCanBeSentWithoutRetainingAReply() throws {
        let channel = NotificationChannel()
        let rpc = RPCConnection(channel: channel)
        rpc.sendNoReply(RemoteMethod.screenInput, ScreenInputRequest(kind: "leftDown", x: 0.25, y: 0.5))

        let data = try XCTUnwrap(channel.sent.first)
        let root = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(root["method"] as? String, RemoteMethod.screenInput)
        XCTAssertNotNil(root["id"])
        XCTAssertNotNil(root["params"])
        XCTAssertTrue(rpc.isIdle)
    }
}
