@testable import AlcoveKit
import Foundation
import XCTest

final class PushSubscriptionPlanTests: XCTestCase {
    private func desktop(_ id: String) -> TrustedDesktop {
        TrustedDesktop(deviceID: id, deviceName: id, publicKey: Data(),
                       fingerprint: "", safetyNumber: "", directAddrs: [],
                       relayAddr: nil, signalURL: nil, pairedAt: Date(), lastSeen: nil)
    }

    func testGlobalOptInIncludesEveryPairedRealDesktop() {
        let desks = [desktop("host-a"), desktop(DemoDesktop.deviceID), desktop("host-b")]
        XCTAssertEqual(PushSubscriptionPlan.targets(desks, enabled: true, pendingRevocations: []).map(\.id),
                       ["host-a", "host-b"])
    }

    func testGlobalOptOutOnlyRetriesRevocationOnPairedRealDesktops() {
        let desks = [desktop("host-a"), desktop(DemoDesktop.deviceID), desktop("host-b")]
        XCTAssertTrue(PushSubscriptionPlan.targets(desks, enabled: false, pendingRevocations: []).isEmpty)
        XCTAssertEqual(PushSubscriptionPlan.targets(
            desks, enabled: false, pendingRevocations: ["host-b", DemoDesktop.deviceID, "forgotten"]
        ).map(\.id), ["host-b"])
    }
}
