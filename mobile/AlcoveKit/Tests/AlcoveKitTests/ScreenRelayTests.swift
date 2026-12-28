import XCTest
@testable import AlcoveKit

final class ScreenRelayTests: XCTestCase {
    func testOfferValidation() throws {
        let ticket = String(repeating: "af", count: 16)
        let address = "203.0.113.12:25001"
        XCTAssertTrue(ScreenRelayOffer(address: address, ticket: ticket).valid)
        for invalid in ["10.0.0.1:80", "127.0.0.1:443", "100.80.1.2:80", "example.org:443",
                        "192.168.1.1:80", "198.18.0.2:443", "169.254.169.254:80", "[::1]:80", "203.0.113.1:0"] {
            XCTAssertFalse(ScreenRelayOffer(address: invalid, ticket: ticket).valid, invalid)
        }
        for invalid in ["", String(ticket.dropFirst()), ticket + "0", String(repeating: "x", count: 32)] {
            XCTAssertFalse(ScreenRelayOffer(address: address, ticket: invalid).valid)
        }
    }

    func testLegacyList() throws {
        let json = #"{"supported":true,"displays":[],"permissions":{"screenRecording":true,"accessibility":true}}"#
        XCTAssertNil(try JSONDecoder().decode(ScreenListResponse.self, from: Data(json.utf8)).screenRelay)
    }
}

extension ScreenRelayTests {
    func testInteractiveProfileAndOrdinaryRelayBlock() async throws {
        let request = ScreenStartRequest.interactive(displayID: 7)
        XCTAssertEqual(request.fps, 60)
        XCTAssertEqual(request.bitrateKbps, 4000)
        XCTAssertEqual(request.maxWidth, 1920)
        XCTAssertEqual(request.localCursor, false)
        let peer = RemotePeer(deviceID: "pc", deviceName: "pc", publicKey: Data(),
                              fingerprint: "", safetyNumber: "", directAddrs: [])
        for kind in [TransportKind.alcoveRelay("service"), .relay("generic"), .direct("lan"), .punched("webrtc")] {
            let control = RemoteSession(peer: peer, transport: kind, rpc: RPCConnection(channel: NoScreenChannel()))
            defer { control.close() }
            XCTAssertEqual(control.canStreamScreen, kind.isDirectOrPunched)
            guard kind.isRelayed else { continue }
            control.postScreenInput(.init(kind: "move"))
            control.postScreenStop()
            do {
                _ = try await control.screenStart(request)
                XCTFail("started video on the control relay")
            } catch AlcoveError.refused { }
            do {
                try await control.screenInput(.init(kind: "leftDown"))
                XCTFail("sent input on the control relay")
            } catch AlcoveError.refused { }
            do {
                try await control.focusScreenWindow(17)
                XCTFail("switched windows on the control relay")
            } catch AlcoveError.refused { }
        }
        let fast = RemoteSession(peer: peer, transport: .relay("screen"),
                                 rpc: RPCConnection(channel: NoScreenChannel()), isScreenRelay: true)
        defer { fast.close() }
        XCTAssertTrue(fast.canStreamScreen)
    }
}

private final class NoScreenChannel: MessageChannel {
    func receive() async throws -> Data { throw AlcoveError.closed }
    func send(_ p: Data) throws { XCTFail("unexpected write") }
    func close() {}
}
