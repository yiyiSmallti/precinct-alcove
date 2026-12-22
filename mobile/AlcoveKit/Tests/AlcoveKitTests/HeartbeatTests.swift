import XCTest
@testable import AlcoveKit

/// A computer that takes everything and answers nothing.
private final class SilentChannel: MessageChannel, @unchecked Sendable {
    let incoming: AsyncStream<Data>
    let feed: AsyncStream<Data>.Continuation
    init() { (incoming, feed) = AsyncStream.makeStream() }
    func receive() async throws -> Data {
        for await d in incoming { return d }
        throw AlcoveError.closed
    }
    func send(_ p: Data) throws {}
    func close() { feed.finish() }
}

final class HeartbeatTests: XCTestCase {
    private func session(_ channel: SilentChannel) -> RemoteSession {
        RemoteSession(peer: RemotePeer(deviceID: "d", deviceName: "D", publicKey: Data([1]), fingerprint: "", safetyNumber: "", directAddrs: []),
                      transport: .direct("demo"), rpc: RPCConnection(channel: channel))
    }

    func testSilenceIsADeadConnection() async {
        let s = session(SilentChannel())
        defer { s.close() }
        let alive = await s.ping(timeout: 0.1)
        XCTAssertFalse(alive)
    }

    /// Attachments take longer than a ping waits on a slow uplink. Closing
    /// then would cut them off and leave the message marked as maybe sent.
    func testAnUploadHoldsTheHeartbeatUntilItTimesOut() async {
        let s = session(SilentChannel())
        defer { s.close() }
        let upload = s.rpc.send("remote.task.sendFiles", String(repeating: "x", count: 200_000), timeout: 0.6)
        let during = await s.ping(timeout: 0.1)
        XCTAssertTrue(during)
        _ = try? await upload.line
        let after = await s.ping(timeout: 0.1)
        XCTAssertFalse(after)
    }

    func testPartOfALongReplyIsASignOfLife() async {
        let channel = SilentChannel()
        let s = session(channel)
        defer { s.close() }
        async let alive = s.ping(timeout: 0.5)
        try? await Task.sleep(for: .milliseconds(100))
        channel.feed.yield(Data(#"{"jsonrpc":"2.0","id":7,"result":"aaaa"#.utf8))
        let heard = await alive
        XCTAssertTrue(heard)
    }
}
