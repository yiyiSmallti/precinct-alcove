import XCTest
@testable import AlcoveKit

final class ScreenTests: XCTestCase {
    // MARK: Quality

    func testOnlyExplicitPreviewSupportAllowsAPeek() throws {
        for (flag, supported) in [("", false), (#","canPreview":false"#, false), (#","canPreview":true"#, true)] {
            let json = #"{"supported":true,"displays":[],"permissions":{"screenRecording":true,"accessibility":true}\#(flag)}"#
            let list = try JSONDecoder().decode(ScreenListResponse.self, from: Data(json.utf8))
            XCTAssertEqual(list.canPreview == true, supported)
        }
    }

    func testPreviewNeverChangesTheDesktopOrRequestsSound() {
        let req = ScreenStartRequest.preview(displayID: 42)
        XCTAssertEqual(req.displayId, 42)
        XCTAssertEqual(req.preview, true)
        XCTAssertFalse(req.audio)
        XCTAssertEqual(req.maxWidth, 800)
        XCTAssertEqual(req.maxKbps, 650)
        XCTAssertNil(req.fitWidth)
        XCTAssertNil(req.windowId)
        XCTAssertNil(ScreenStartRequest.interactive(displayID: 42).preview)
    }

    func testQualityPresets() throws {
        let auto = ScreenStartRequest.interactive(displayID: 3)
        XCTAssertEqual(auto, .interactive(displayID: 3, quality: .auto))
        XCTAssertNil(auto.maxKbps)
        let clear = ScreenStartRequest.interactive(displayID: nil, quality: .clear)
        XCTAssertEqual([clear.maxWidth, clear.fps, clear.maxKbps], [0, 30, 12000])
        let saver = ScreenStartRequest.interactive(displayID: nil, quality: .saver)
        XCTAssertEqual([saver.maxWidth, saver.fps, saver.maxKbps], [1280, 20, 1500])
        for quality in ScreenQuality.allCases {
            let req = ScreenStartRequest.interactive(displayID: nil, quality: quality)
            // The desktop adapts the bitrate only within 500...4000.
            XCTAssertTrue((500...4000).contains(req.bitrateKbps ?? 0))
            XCTAssertEqual(req.frameFeedback, true)
        }
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: JSONEncoder().encode(auto)) as? [String: Any])
        XCTAssertNil(json["maxKbps"])
    }

    // MARK: Status

    /// Feeds one second of frames, delay seconds after they were captured.
    private func second(_ h: inout ScreenLinkHealth, _ n: Int, frames: Int, seq: inout UInt64, skip: UInt64 = 0,
                        delay: Double = 0.03, rtt: Int? = 40) -> ScreenLinkHealth.Level {
        for i in 0..<frames {
            seq += 1 + skip
            let shot = Double(n) + Double(i) / Double(frames)
            h.frame(seq: seq, ptsUs: Int64(shot * 1_000_000), roundTripMs: rtt, at: 1000 + shot + delay)
        }
        return h.judge(at: 1001 + Double(n))
    }

    func testAdaptiveQualityWaitsForRealFramesAndIdleHands() {
        var q = ScreenAutoQuality()
        func tick(_ slow: Bool, _ fps: Int = 5, idle: Bool = true) -> Bool {
            q.update(slow: slow, fps: fps, roundTrip: slow ? 360 : 30, idle: idle)
        }
        for _ in 0..<4 { XCTAssertFalse(tick(true)) }
        XCTAssertFalse(tick(true, 0))
        for _ in 0..<4 { XCTAssertFalse(tick(true)) }
        XCTAssertFalse(tick(true, idle: false))
        XCTAssertTrue(tick(true))
        XCTAssertTrue(q.reduced)
        for _ in 0..<80 { XCTAssertFalse(tick(false, 0)) }
        for _ in 0..<19 { XCTAssertFalse(tick(false)) }
        XCTAssertTrue(tick(false))
        XCTAssertFalse(q.reduced)
        for _ in 0..<5 { _ = tick(true) }
        XCTAssertTrue(q.reduced)
        for _ in 0..<39 { XCTAssertFalse(tick(false)) }
        XCTAssertTrue(tick(false))
    }

    func testStillScreenIsNotSlow() {
        var h = ScreenLinkHealth(), seq: UInt64 = 0
        XCTAssertEqual(second(&h, 0, frames: 30, seq: &seq), .good)
        XCTAssertEqual(h.fps, 30)
        for n in 1...20 { XCTAssertEqual(second(&h, n, frames: n % 5 == 0 ? 1 : 0, seq: &seq), .good) }
        XCTAssertEqual(h.fps, 1)
    }

    func testSlowNeedsTwoBadSecondsAndClearsAfterThree() {
        var h = ScreenLinkHealth(), seq: UInt64 = 0
        XCTAssertEqual(second(&h, 0, frames: 20, seq: &seq), .good)
        XCTAssertEqual(second(&h, 1, frames: 20, seq: &seq, rtt: 400), .good)
        XCTAssertEqual(second(&h, 2, frames: 20, seq: &seq, rtt: 400), .slow)
        XCTAssertEqual(h.roundTripMs, 400)
        XCTAssertEqual(second(&h, 3, frames: 20, seq: &seq), .slow)
        XCTAssertEqual(second(&h, 4, frames: 20, seq: &seq), .slow)
        XCTAssertEqual(second(&h, 5, frames: 20, seq: &seq), .good)
    }

    func testSkippedAndLateFramesAreSlow() {
        var skipping = ScreenLinkHealth(), seq: UInt64 = 0
        _ = second(&skipping, 0, frames: 10, seq: &seq, skip: 2, rtt: nil)
        XCTAssertEqual(second(&skipping, 1, frames: 10, seq: &seq, skip: 2, rtt: nil), .slow)
        var late = ScreenLinkHealth()
        seq = 0
        _ = second(&late, 0, frames: 10, seq: &seq, rtt: nil)
        _ = second(&late, 1, frames: 10, seq: &seq, delay: 0.6, rtt: nil)
        XCTAssertEqual(second(&late, 2, frames: 10, seq: &seq, delay: 0.8, rtt: nil), .slow)
    }

    func testCaptureStartingOverIsNotAGap() {
        var h = ScreenLinkHealth(), seq: UInt64 = 5000
        _ = second(&h, 100, frames: 10, seq: &seq)
        seq = 0
        // Timestamps start over too.
        for n in 101...104 {
            for i in 0..<10 {
                seq += 1
                h.frame(seq: seq, ptsUs: Int64((n - 101) * 10 + i) * 100_000, roundTripMs: 30, at: Double(n) + Double(i) / 10)
            }
            XCTAssertEqual(h.judge(at: Double(n + 1)), .good)
        }
    }

    // MARK: Stuck or still

    private func pulse(_ seq: UInt64) -> ScreenPulse { try! JSONDecoder().decode(ScreenPulse.self, from: Data(#"{"seq":\#(seq)}"#.utf8)) }

    func testStillScreenIsNotFrozen() {
        var w = ScreenFreezeWatch()
        // An older desktop never pulses.
        for t in 1...60 { XCTAssertEqual(w.judge(at: Double(t)), .fine) }
        w.shown(8, at: 60)
        for t in 61...400 {
            w.pulse(pulse(8), at: Double(t))
            XCTAssertEqual(w.judge(at: Double(t) + 0.5), .fine)
            XCTAssertFalse(w.frozen)
        }
    }

    func testStuckPictureIsNudgedThenRebuilt() {
        var w = ScreenFreezeWatch()
        w.shown(8, at: 0)
        w.pulse(pulse(12), at: 1)
        XCTAssertEqual(w.judge(at: 2), .fine)
        XCTAssertEqual(w.judge(at: 3), .nudge)
        XCTAssertTrue(w.frozen)
        for t in 4...7 {
            w.pulse(pulse(12), at: Double(t))
            XCTAssertEqual(w.judge(at: Double(t)), .fine)
        }
        XCTAssertEqual(w.judge(at: 8), .rebuild)
        // It came back.
        w.shown(13, at: 8)
        w.pulse(pulse(13), at: 8.1)
        XCTAssertEqual(w.judge(at: 9), .fine)
        XCTAssertFalse(w.frozen)
    }

    func testBehindButMovingIsNotFrozen() {
        var w = ScreenFreezeWatch()
        for t in 1...30 {
            w.shown(UInt64(t * 10), at: Double(t))
            w.pulse(pulse(UInt64(t * 10 + 40)), at: Double(t))
            XCTAssertEqual(w.judge(at: Double(t) + 0.9), .fine)
        }
        // The desktop started over and counts from one again.
        w.shown(1, at: 31)
        w.pulse(pulse(1), at: 31.2)
        XCTAssertEqual(w.judge(at: 34), .fine)
    }

    func testSilentDesktopIsRebuilt() {
        var w = ScreenFreezeWatch()
        w.shown(8, at: 0)
        w.pulse(pulse(8), at: 0)
        XCTAssertEqual(w.judge(at: 3), .fine)
        XCTAssertEqual(w.judge(at: 5), .fine)
        XCTAssertTrue(w.frozen)
        XCTAssertEqual(w.judge(at: 7), .rebuild)
    }

    func testAskingForAWindowAndTheRoomOfThePhone() throws {
        var req = ScreenStartRequest.interactive(displayID: 3, quality: .clear)
        // Older desktops adapt only what starts at 4000 or less.
        XCTAssertEqual(req.bitrateKbps, 4000)
        XCTAssertEqual(req.maxKbps, 12000)
        XCTAssertEqual(req.maxWidth, 0)
        req.windowId = 7
        req.fit(.zero)
        XCTAssertNil(req.fitWidth)
        req.fit(CGSize(width: 400, height: 700))
        XCTAssertEqual([req.fitWidth, req.fitHeight], [520, 910])
        let started = try JSONDecoder().decode(ScreenStartResponse.self, from: Data(#"{"displayId":1,"width":1040,"height":1820,"fps":60,"videoCodec":"h264","permissions":{"screenRecording":true,"accessibility":true},"source":{"displayId":1,"phoneDisplay":true,"width":520,"height":910},"note":"x"}"#.utf8))
        XCTAssertEqual(started.source?.phoneDisplay, true)
        XCTAssertNil(started.source?.windowId)
    }

    // MARK: Retry

    func testRetryBacksOffThenEnds() {
        var r = ScreenRetry()
        var waits: [TimeInterval] = []
        while let d = r.next() { waits.append(d) }
        XCTAssertEqual(waits, ScreenRetry.delays)
        XCTAssertEqual(waits, waits.sorted())
        r.dropped(afterStreaming: 2) // Back only for a moment.
        XCTAssertNil(r.next())
        r.dropped(afterStreaming: 30)
        XCTAssertEqual(r.next(), waits[0])
        XCTAssertEqual(r.next(after: 59), waits[1])
        XCTAssertNil(r.next(after: 60))
    }

    // MARK: Causes

    func testFailureCauses() {
        func kind(_ e: Error?, _ p: ScreenPermissions? = nil, up: Bool = true) -> ScreenFailure.Kind {
            ScreenFailure(e, permissions: p, networkUp: up).kind
        }
        let denied = ScreenPermissions(screenRecording: false, accessibility: true)
        XCTAssertEqual(kind(AlcoveError.rpc(code: -32603, message: "启动屏幕共享失败：declined"), denied), .screenRecording)
        XCTAssertEqual(kind(AlcoveError.rpc(code: -32603, message: "The user declined TCCs for application, window, display capture")), .screenRecording)
        XCTAssertEqual(kind(AlcoveError.rpc(code: -32601, message: "unknown remote method \"remote.screen.list\""), denied), .outdated)
        XCTAssertEqual(kind(AlcoveError.rpc(code: -32041, message: "")), .refused)
        XCTAssertEqual(kind(AlcoveError.rejected("revoked")), .refused)
        XCTAssertEqual(kind(AlcoveError.closed), .offline)
        XCTAssertEqual(kind(AlcoveError.timeout("x")), .offline)
        XCTAssertEqual(kind(nil), .offline)
        XCTAssertEqual(kind(PunchFailure(.offline)), .offline)
        XCTAssertEqual(kind(PunchFailure(.symmetric)), .noPath)
        XCTAssertEqual(kind(ScreenFailure(.noPath)), .noPath)
        XCTAssertEqual(kind(AlcoveError.closed, up: false), .noNetwork)
        XCTAssertEqual(ScreenFailure(host: "未找到屏幕共享组件（alcove-screen-helper），请更新到最新版桌面端").kind, .outdated)
        XCTAssertEqual(ScreenFailure(host: "当前系统暂不支持屏幕共享（仅支持 macOS 13+）").kind, .unsupported)
        let replaced = ScreenFailure(host: "另一台设备开始观看这台电脑，这里的画面已停止", permissions: ScreenPermissions(screenRecording: true, accessibility: true))
        XCTAssertEqual(replaced.kind, .replaced)
        XCTAssertTrue(replaced.isFinal)
        XCTAssertEqual(ScreenFailure(host: "屏幕共享组件响应超时").kind, .other)
        XCTAssertTrue(ScreenFailure(.screenRecording).isFinal)
        XCTAssertFalse(ScreenFailure(.offline).isFinal)
        XCTAssertFalse(ScreenFailure(.noPath).isFinal)
    }

    // MARK: Remembering

    func testPreferencesPerComputer() throws {
        let suite = "ScreenTests.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        XCTAssertEqual(ScreenPreferences.load("a", from: defaults), ScreenPreferences())
        var p = ScreenPreferences()
        p.displayID = 4
        p.quality = .saver
        p.muted = true
        p.fitWindow = true
        p.save("a", to: defaults)
        XCTAssertFalse(ScreenPreferences.load("a", from: defaults).fit)
        XCTAssertEqual(ScreenPreferences.load("a", from: defaults), p)
        XCTAssertEqual(ScreenPreferences.load("b", from: defaults), ScreenPreferences())
        defaults.set(true, forKey: "remoteDesktop.trackpad") // From before.
        XCTAssertTrue(ScreenPreferences.load("b", from: defaults).trackpad)
        XCTAssertFalse(ScreenPreferences.load("a", from: defaults).trackpad)
        let later = #"{"quality":"cinema","muted":true}"#
        let kept = try JSONDecoder().decode(ScreenPreferences.self, from: Data(later.utf8))
        XCTAssertEqual(kept.quality, .auto)
        XCTAssertTrue(kept.muted)
        let old = try JSONDecoder().decode(ScreenPreferences.self, from: Data(#"{"fit":true}"#.utf8))
        XCTAssertTrue(old.fit)
        XCTAssertFalse(old.fitWindow)
    }

    // MARK: Keys and clipboard

    func testKeys() {
        XCTAssertEqual(Set(MacKey.function).count, 12)
        XCTAssertEqual(MacKey.press(MacKey.escape).map(\.kind), ["keyDown", "keyUp"])
        let copy = MacShortcut.copy.key
        XCTAssertEqual(copy.code, MacKey.code(for: "c"))
        XCTAssertEqual(MacKey.press(copy.code, modifiers: copy.modifiers).map(\.modifiers), [8, 8])
        for (shortcut, letter) in [(MacShortcut.paste, "v"), (.undo, "z"), (.selectAll, "a"), (.spotlight, " "),
                                   (.closeWindow, "w"), (.screenshot, "3"), (.cut, "x"), (.redo, "z"), (.find, "f"), (.save, "s")] {
            XCTAssertEqual(shortcut.key.code, MacKey.code(for: Character(letter)))
        }
        XCTAssertEqual(MacShortcut.redo.key.modifiers, MacKey.command | MacKey.shift)
        XCTAssertEqual(Set(MacShortcut.allCases.map(\.keys)).count, MacShortcut.allCases.count)
        XCTAssertEqual(MacShortcut.favorites, [.copy, .paste, .undo, .switchApp, .selectAll])
        let next = MacShortcut.switchApp.key
        let events = MacKey.press(next.code, modifiers: next.modifiers)
        XCTAssertEqual(events.map(\.keyCode), [55, 48, 48, 55])
        XCTAssertEqual(events.map(\.kind), ["keyDown", "keyDown", "keyUp", "keyUp"])
        XCTAssertEqual(events.last?.modifiers, 0) // ⌘ is let go of.
    }

    func testClipboardAnswers() throws {
        func answer(_ s: String) throws -> ScreenClipboard { try JSONDecoder().decode(ScreenClipboard.self, from: Data(s.utf8)) }
        XCTAssertEqual(try answer(#"{"text":"hi"}"#).text, "hi")
        XCTAssertEqual(try answer(#"{"text":"","concealed":true}"#).concealed, true)
        let old = #"{"displayId":1,"width":2,"height":2,"fps":60,"videoCodec":"h264","permissions":{"screenRecording":true,"accessibility":true}}"#
        XCTAssertNil(try JSONDecoder().decode(ScreenStartResponse.self, from: Data(old.utf8)).clipboard)
    }
}
