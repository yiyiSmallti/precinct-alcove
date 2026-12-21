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
