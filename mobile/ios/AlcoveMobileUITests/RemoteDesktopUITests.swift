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
    private func capture(_ name: String) {
        // A snapshot of the application can keep the pre-rotation bounds.
        let shot = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        shot.name = name
        shot.lifetime = .keepAlways
        add(shot)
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
        XCTAssertEqual(app.buttons["desktop-zoom"].label, "放大铺满")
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
        capture("Landscape keyboard")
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
        XCTAssertFalse(app.buttons["desktop-shortcuts"].exists)
        XCTAssertFalse(app.buttons["左键"].exists)
    }

    @MainActor
    func testTrackpadActionsAndZoomWithoutOpeningKeyboard() {
        let app = launch("trackpad")
        defer { XCUIDevice.shared.orientation = .portrait }
        let zoom = app.buttons["desktop-zoom"]
        XCTAssertTrue(zoom.wait(for: \.label, toEqual: "放大铺满", timeout: 5))
        capture("Whole desktop")
        for label in ["左键", "双击", "右键", "Esc", "Tab", "复制", "粘贴"] {
            let button = app.buttons[label]
            XCTAssertTrue(button.isHittable, label)
            button.tap()
        }
        XCTAssertFalse(app.buttons["desktop-hide-keys"].exists)
        zoom.tap()
        XCTAssertTrue(zoom.wait(for: \.label, toEqual: "显示整个屏幕", timeout: 5))
        capture("Zoomed desktop")
        zoom.tap()
        XCTAssertTrue(zoom.wait(for: \.label, toEqual: "放大铺满", timeout: 5))
        let menu = app.buttons["desktop-shortcuts"]
        menu.tap()
        let redo = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "重做")).firstMatch
        XCTAssertTrue(redo.waitForExistence(timeout: 4))
        capture("Shortcuts")
        redo.tap()
        app.buttons["键盘"].tap()
        let hide = app.buttons["desktop-hide-keys"]
        XCTAssertTrue(hide.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["左键"].exists)
        hide.tap()
        XCTAssertTrue(app.buttons["左键"].waitForExistence(timeout: 5))
        XCTAssertTrue(zoom.wait(for: \.label, toEqual: "放大铺满", timeout: 5))
        XCUIDevice.shared.orientation = .landscapeLeft
        XCTAssertTrue(menu.wait(for: \.isHittable, toEqual: true, timeout: 5))
        XCTAssertGreaterThan(menu.frame.midX, app.frame.midX)
        capture("Side controls")
        menu.tap()
        XCTAssertTrue(app.buttons["右键"].waitForExistence(timeout: 4))
    }

    @MainActor
    func testCollapsingPadKeepsMouseModeAndShortcuts() {
        let app = launch("trackpad")
        let collapse = app.buttons["desktop-collapse-pad"]
        let expand = app.buttons["desktop-expand-pad"]
        let mode = app.buttons["desktop-mode"]
        XCTAssertTrue(collapse.isHittable)
        XCTAssertGreaterThanOrEqual(mode.frame.width, 38)
        XCTAssertLessThanOrEqual(mode.frame.width, 42)
        collapse.tap()
        XCTAssertTrue(expand.waitForExistence(timeout: 5))
        XCTAssertEqual(mode.label, "触控板模式")
        XCTAssertFalse(app.buttons["左键"].exists)
        XCTAssertTrue(app.buttons["desktop-shortcuts"].isHittable)
        app.buttons["键盘"].tap()
        let hide = app.buttons["desktop-hide-keys"]
        XCTAssertTrue(hide.waitForExistence(timeout: 5))
        XCTAssertFalse(expand.exists)
        hide.tap()
        XCTAssertTrue(expand.waitForExistence(timeout: 5))
        expand.tap()
        XCTAssertTrue(collapse.waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["右键"].isHittable)
        XCTAssertTrue(app.buttons["复制"].isHittable)
    }

    @MainActor
    func testContextActionsAreReachableBeforeTheKeyboardOpens() {
        for (scene, labels) in [("browser", ["后退", "前进", "地址栏", "刷新"]), ("terminal", ["⌃C", "⌃A", "⌃E", "⌃L"])] {
            let app = launch(scene)
            for label in labels {
                XCTAssertTrue(app.buttons[label].isHittable, label)
            }
            app.buttons[labels[0]].tap()
            XCTAssertFalse(app.buttons["desktop-hide-keys"].exists)
            capture(scene)
        }
    }

    @MainActor
    func testAppStripAndWindowGridKeepTheDesktop() {
        let app = launch("trackpad")
        let previous = app.buttons["desktop-previous-app"]
        let first = app.buttons["desktop-app-1"]
        let second = app.buttons["desktop-app-2"]
        XCTAssertTrue(first.waitForExistence(timeout: 5))
        XCTAssertTrue(first.isSelected)
        XCTAssertTrue(previous.isHittable)
        capture("Compact pad and apps")
        // A transparent spacer above the mouse buttons must still pass
        // touches to the UIKit canvas under the SwiftUI controls.
        let pad = app.coordinate(withNormalizedOffset: CGVector(dx: 0.4, dy: 0.76))
        let to = app.coordinate(withNormalizedOffset: CGVector(dx: 0.60, dy: 0.73))
        pad.press(forDuration: 0.06, thenDragTo: to)
        capture("Pointer after pad swipe")
        XCTAssertTrue(first.isSelected)
        second.tap()
        XCTAssertTrue(second.wait(for: \.isSelected, toEqual: true, timeout: 5))
        previous.tap()
        XCTAssertTrue(first.wait(for: \.isSelected, toEqual: true, timeout: 5))
        app.buttons["desktop-switcher"].tap()
        let item = app.buttons["desktop-window-3"]
        XCTAssertTrue(item.waitForExistence(timeout: 5))
        capture("Window grid")
        item.tap()
        XCTAssertTrue(app.buttons["desktop-app-3"].wait(for: \.isSelected, toEqual: true, timeout: 5))
        XCTAssertEqual(app.buttons["desktop-zoom"].label, "放大铺满")
        XCTAssertTrue(app.buttons["左键"].isHittable)
        XCUIDevice.shared.orientation = .landscapeLeft
        defer { XCUIDevice.shared.orientation = .portrait }
        XCTAssertTrue(previous.waitForNonExistence(timeout: 5))
        let side = app.buttons["desktop-switcher"]
        XCTAssertTrue(side.wait(for: \.isHittable, toEqual: true, timeout: 5))
        side.tap()
        XCTAssertTrue(app.buttons["desktop-window-1"].waitForExistence(timeout: 5))
    }

    @MainActor
    func testPausedInputLeavesReconnectAndZoomAvailable() {
        let app = launch("stalled")
        XCTAssertTrue(app.buttons["重新连接"].isHittable)
        XCTAssertTrue(app.buttons["desktop-zoom"].isHittable)
        for label in ["左键", "复制", "desktop-shortcuts", "键盘", "desktop-switcher", "desktop-previous-app"] {
            XCTAssertTrue(app.buttons[label].exists, label)
            XCTAssertFalse(app.buttons[label].isEnabled, label)
        }
        capture("Input paused")
    }
}
