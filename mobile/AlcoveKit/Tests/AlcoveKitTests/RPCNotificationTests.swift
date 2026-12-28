import Foundation
import XCTest
@testable import AlcoveKit

private final class NotificationChannel: MessageChannel, @unchecked Sendable {
    private let lock = NSLock()
    private(set) var sent: [Data] = []

    func receive() async throws -> Data {
        // Keep RemoteSession open until the test closes its reader.
        try await Task.sleep(for: .seconds(30))
        throw AlcoveError.closed
    }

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

extension RPCNotificationTests {
    func testRepeatedClicksStayAvailableWithCumulativePulses() throws {
        var watch = ScreenInputWatch()
        watch.reset(enabled: true)
        for click in 0..<12 {
            let at = Double(click)
            for kind in ["move", "leftDown", "leftUp"] {
                XCTAssertTrue(watch.allows(.init(kind: kind), at: at))
                _ = watch.number(kind, at: at)
            }
            // Miss a pulse. The next cumulative acknowledgement catches up.
            if click == 3 { continue }
            let ack = (click + 1) * 2
            let line = #"{"params":{"seq":8,"inputAck":\#(ack),"keyLayout":"general"}}"#
            guard case .screenPulse(let pulse) = RemoteNotification.decode(method: RemoteMethod.notifyScreenPulse, line: Data(line.utf8))
            else { return XCTFail("missing screen pulse") }
            watch.acknowledge(try XCTUnwrap(pulse.inputAck), at: at + 0.25)
            XCTAssertFalse(watch.pending)
        }
        XCTAssertFalse(watch.stalled(at: 20))
    }

    func testOrderedInputAndFrameFeedback() throws {
        let channel = NotificationChannel()
        let rpc = RPCConnection(channel: channel)
        let peer = RemotePeer(deviceID: "pc", deviceName: "pc", publicKey: Data(),
                              fingerprint: "", safetyNumber: "", directAddrs: [])
        let session = RemoteSession(peer: peer, transport: .relay(""), rpc: rpc, isScreenRelay: true)
        defer { session.close() }
        XCTAssertEqual(ScreenStartRequest.interactive(displayID: nil).frameFeedback, true)
        let video = #"{"params":{"seq":9,"ptsUs":45,"probeID":7,"roundTripMs":80,"data":"AQ=="}}"#
        let simple = #"{"params":{"seq":10,"ptsUs":46,"data":"AQ=="}}"#
        rpc.onNotification?(RemoteMethod.notifyScreenVideo, Data(video.utf8))
        rpc.onNotification?(RemoteMethod.notifyScreenVideo, Data(simple.utf8))
        for kind in ["leftDown", "leftDrag", "leftUp"] {
            session.postScreenInput(.init(kind: kind), orderedNotifications: true)
        }
        let messages = try channel.sent.map { try XCTUnwrap(JSONSerialization.jsonObject(with: $0) as? [String: Any]) }
        XCTAssertTrue(messages.allSatisfy { $0["id"] == nil && $0["method"] as? String == RemoteMethod.screenInput })
        let params = try messages.map { try XCTUnwrap($0["params"] as? [String: Any]) }
        XCTAssertEqual(params.compactMap { $0["kind"] as? String }, ["frameAck", "leftDown", "leftDrag", "leftUp"])
        XCTAssertEqual(params.first?["probeID"] as? Int, 7)
        session.postScreenInput(.init(kind: "leftDown"))
        let legacy = try XCTUnwrap(JSONSerialization.jsonObject(with: XCTUnwrap(channel.sent.last)) as? [String: Any])
        XCTAssertNotNil(legacy["id"])
    }
}
