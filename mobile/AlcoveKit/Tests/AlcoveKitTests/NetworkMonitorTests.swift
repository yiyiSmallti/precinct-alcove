import XCTest
@testable import AlcoveKit

final class NetworkMonitorTests: XCTestCase {
    func testInitialSnapshotIsBaselineOnly() {
        var tracker = NetworkPathTracker()
        let wifi = NetworkPathSnapshot(satisfied: true, interfaceKind: .wifi, interfaceName: "en0", usesVPN: false)
        XCTAssertEqual(tracker.update(wifi), .none)
        XCTAssertEqual(tracker.current, wifi)
        // Duplicate update on the same interface produces no change.
        XCTAssertEqual(tracker.update(wifi), .none)
    }

    func testWifiToCellularDirectSwitch() {
        var tracker = NetworkPathTracker()
        let wifi = NetworkPathSnapshot(satisfied: true, interfaceKind: .wifi, interfaceName: "en0", usesVPN: false)
        let cellular = NetworkPathSnapshot(satisfied: true, interfaceKind: .cellular, interfaceName: "pdp_ip0", usesVPN: false)

        XCTAssertEqual(tracker.update(wifi), .none)
        XCTAssertEqual(tracker.update(cellular), .switched(cellular))
        XCTAssertEqual(tracker.update(cellular), .none)
        XCTAssertEqual(tracker.update(wifi), .switched(wifi))
    }

    func testWifiToUnsatisfiedToCellularAndBackToWifi() {
        var tracker = NetworkPathTracker()
        let wifi = NetworkPathSnapshot(satisfied: true, interfaceKind: .wifi, interfaceName: "en0", usesVPN: false)
        let offline = NetworkPathSnapshot(satisfied: false, interfaceKind: .none, interfaceName: nil, usesVPN: false)
        let cellular = NetworkPathSnapshot(satisfied: true, interfaceKind: .cellular, interfaceName: "pdp_ip0", usesVPN: false)

        XCTAssertEqual(tracker.update(wifi), .none)
        XCTAssertEqual(tracker.update(offline), .lost)
        // Repeated unsatisfied updates stay quiet.
        XCTAssertEqual(tracker.update(offline), .none)
        XCTAssertEqual(tracker.update(cellular), .switched(cellular))
        // Switching Wi-Fi A -> offline -> Wi-Fi B still triggers a switch on return.
        XCTAssertEqual(tracker.update(offline), .lost)
        XCTAssertEqual(tracker.update(wifi), .switched(wifi))
    }

    func testVPNToggleTriggersSwitch() {
        var tracker = NetworkPathTracker()
        let plainWifi = NetworkPathSnapshot(satisfied: true, interfaceKind: .wifi, interfaceName: "en0", usesVPN: false)
        let vpnWifi = NetworkPathSnapshot(satisfied: true, interfaceKind: .wifi, interfaceName: "en0", usesVPN: true)

        XCTAssertEqual(tracker.update(plainWifi), .none)
        XCTAssertEqual(tracker.update(vpnWifi), .switched(vpnWifi))
        XCTAssertEqual(tracker.update(plainWifi), .switched(plainWifi))
    }

    func testUnknownScreenMethodErrorDescription() {
        let err = AlcoveError.rpc(code: -32601, message: "unknown remote method \"remote.screen.list\"")
        XCTAssertEqual(err.localizedDescription, "电脑上的 Alcove 版本过旧，不支持远程桌面，请更新电脑端")
    }
}
