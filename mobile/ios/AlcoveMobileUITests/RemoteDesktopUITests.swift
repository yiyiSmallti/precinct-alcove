import XCTest

/// Offline regression tests. The debug scene encodes and decodes a sample
/// desktop without asking for a pairing code or controlling a computer.
final class RemoteDesktopUITests: XCTestCase {
    @MainActor
    private func launch(_ scene: String) -> XCUIApplication {
        continueAfterFailure = false
        XCUIDevice.shared.orientation = .portrait
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-remoteDesktopDemo", scene,
                               "-remoteDesktop.gesturesSeen", "YES"]
        app.launch()
        if scene != "waiting" { XCTAssertTrue(app.buttons["连接状态"].waitForExistence(timeout: 12)) }
        return app
    }

    @MainActor
    func testControlsSurviveIdleAndRotation() async throws {
        let app = launch("streaming")
        defer { XCUIDevice.shared.orientation = .portrait }
        let exit = app.buttons["desktop-close"]
        // Longer than the previous four-second auto-hide interval.
        try await Task.sleep(for: .seconds(5))
        XCTAssertTrue(exit.isHittable)
        XCTAssertTrue(app.buttons["desktop-mode"].isHittable)
        app.buttons["desktop-display"].tap()
        for name in ["主显示器", "显示器 2"] {
            let row = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", name)).firstMatch
            XCTAssertTrue(row.waitForExistence(timeout: 5))
        }
        app.buttons["关闭"].firstMatch.tap()
        app.buttons["键盘"].tap()
        let hide = app.buttons["desktop-hide-keys"]
        XCTAssertTrue(hide.waitForExistence(timeout: 5))
        XCUIDevice.shared.orientation = .landscapeLeft
        // Rotation replaces the top row with a side bar. Wait for the
        // destination controls to take over from the outgoing views.
        XCTAssertTrue(exit.wait(for: \.isHittable, toEqual: true, timeout: 3))
        XCTAssertTrue(hide.isHittable)
        XCTAssertGreaterThan(exit.frame.midX, app.frame.midX)
        hide.tap()
        XCTAssertTrue(hide.waitForNonExistence(timeout: 5))
        XCTAssertTrue(exit.wait(for: \.isHittable, toEqual: true, timeout: 3))
    }

    @MainActor
    func testWaitingNeverInvitesBlindClicks() {
        let app = launch("waiting")
        let retry = app.buttons["desktop-retry-picture"]
        XCTAssertTrue(retry.waitForExistence(timeout: 12))
        XCTAssertTrue(retry.isHittable)
        XCTAssertTrue(app.buttons["desktop-close"].isHittable)
        XCTAssertFalse(app.buttons["desktop-mode"].exists)
        XCTAssertFalse(app.buttons["键盘"].exists)
    }

    @MainActor
    func testViewOnlyHidesInputControls() {
        let app = launch("viewonly")
        XCTAssertTrue(app.buttons["desktop-close"].isHittable)
        XCTAssertFalse(app.buttons["desktop-mode"].exists)
        XCTAssertFalse(app.buttons["键盘"].exists)
    }
}
