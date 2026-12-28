import CoreGraphics
import XCTest
@testable import AlcoveKit

final class ScreenTouchTests: XCTestCase {
    private let mac = CGSize(width: 1500, height: 1000)
    private let upright = CGRect(x: 0, y: 100, width: 400, height: 700)
    private let sideways = CGRect(x: 60, y: 0, width: 700, height: 400)

    private func touch(_ area: CGRect, _ mode: ScreenTouch.Mode = .direct) -> ScreenTouch {
        ScreenTouch(viewport: ScreenViewport(content: mac, area: area), mode: mode)
    }

    private func kinds(_ r: [ScreenInputRequest]) -> [String] { r.map(\.kind) }

    func testPhoneControlsNeverBecomeMouseClicks() {
        let typing = CGRect(x: 0, y: 100, width: 400, height: 310)
        for mode in [ScreenTouch.Mode.direct, .trackpad] {
            for (area, point) in [(upright, CGPoint(x: 34, y: 88)), (sideways, CGPoint(x: 780, y: 42)),
                                  (typing, CGPoint(x: 80, y: 433)), (upright, CGPoint(x: 375, y: 800))] {
                var t = touch(area, mode)
                XCTAssertEqual(t.began([point], at: 1), [])
                XCTAssertEqual(t.tick(at: 1.6), [])
                XCTAssertEqual(t.moved([CGPoint(x: 200, y: 150)], at: 1.7), [])
                XCTAssertEqual(t.ended(left: 0, at: 1.8), [])
                let inside = CGPoint(x: area.midX, y: area.midY)
                _ = t.began([inside], at: 2)
                _ = t.began([inside, point], at: 2.01)
                XCTAssertEqual(t.ended(left: 1, at: 2.02), [])
                XCTAssertEqual(t.ended(left: 0, at: 2.03), [])
                _ = t.began([inside], at: 3)
                XCTAssertEqual(kinds(t.ended(left: 0, at: 3.1)), ["move", "leftDown", "leftUp"])
            }
        }
    }

    func testBlackBarsAndAReleaseOutsideThePicture() {
        var t = touch(sideways)
        _ = t.began([CGPoint(x: 88, y: 200)], at: 1)
        XCTAssertEqual(t.ended(left: 0, at: 1.1), [])
        _ = t.began([CGPoint(x: 420, y: 200)], at: 2)
        _ = t.tick(at: 2.6)
        XCTAssertTrue(kinds(t.moved([CGPoint(x: 800, y: 200)], at: 2.7)).contains("leftDown"))
        XCTAssertEqual(kinds(t.ended(left: 0, at: 2.8)), ["leftUp"])
    }

    func testPadIsSeparateFromToolbarAndOtherMargins() {
        var t = touch(sideways, .trackpad)
        t.padArea = CGRect(x: 16, y: 418, width: 380, height: 164)
        for (p, accepted) in [(CGPoint(x: 88, y: 200), false), (CGPoint(x: 100, y: 401), false),
                              (CGPoint(x: 100, y: 520), true)] {
            _ = t.began([p], at: 1)
            XCTAssertEqual(!t.ended(left: 0, at: 1.1).isEmpty, accepted)
        }
    }

    func testPadEdgeScrollNeverClicksOrMovesThePointer() {
        var t = touch(upright, .trackpad)
        t.viewport.resize(area: upright, padHeight: 116)
        t.padArea = t.viewport.padFrame
        let edge = CGPoint(x: t.padArea.maxX - 12, y: t.padArea.midY)
        let cursor = t.cursor
        _ = t.began([edge], at: 1)
        XCTAssertTrue(t.tick(at: 1.8).isEmpty)
        XCTAssertTrue(t.ended(left: 0, at: 2).isEmpty)
        _ = t.began([edge], at: 3)
        let drag = t.moved([CGPoint(x: edge.x - 48, y: edge.y - 24)], at: 3.1)
        XCTAssertEqual(kinds(drag), ["scroll"])
        XCTAssertEqual(drag.first?.deltaX, 0)
        XCTAssertEqual(drag.first?.deltaY, -24 / t.viewport.scale)
        XCTAssertTrue(t.ended(left: 0, at: 3.3).isEmpty)
        XCTAssertEqual(t.cursor, cursor)
        // Below the pad the mouse row handles clicks exclusively.
        _ = t.began([CGPoint(x: edge.x, y: t.padArea.maxY + 6)], at: 4)
        XCTAssertTrue(t.ended(left: 0, at: 4.1).isEmpty)
    }

    func testOneFingerOnThePadAndOneOnThePictureCannotRightClick() {
        var t = touch(sideways, .trackpad)
        t.padArea = CGRect(x: 16, y: 418, width: 380, height: 164)
        let first = CGPoint(x: 218, y: 161)
        _ = t.began([first], at: 0)
        _ = t.began([first, CGPoint(x: 112, y: 470)], at: 0.05)
        XCTAssertTrue(t.ended(left: 1, at: 0.1).isEmpty)
        XCTAssertTrue(t.ended(left: 0, at: 0.2).isEmpty)
    }

    func testInputWatchDoesNotReplayOrAcceptOldReplies() {
        var watch = ScreenInputWatch()
        XCTAssertNil(watch.number("keyUp", at: 0))
        watch.reset(enabled: true)
        XCTAssertNil(watch.number("move", at: 0))
        let first = watch.number("leftDown", at: 1)!
        let second = watch.number("leftUp", at: 2)!
        XCTAssertFalse(watch.stalled(at: 3.99))
        XCTAssertTrue(watch.stalled(at: 4))
        watch.acknowledge(first, at: 4)
        XCTAssertFalse(watch.stalled(at: 4.1))
        watch.acknowledge(first, at: 5)
        XCTAssertTrue(watch.stalled(at: 7))
        watch.acknowledge(second, at: 8)
        XCTAssertFalse(watch.stalled(at: 14))
        watch.reset(enabled: true)
        let now = watch.number("text", at: 14)!
        watch.acknowledge(second, at: 15)
        watch.acknowledge(now + 1, at: 16)
        XCTAssertTrue(watch.stalled(at: 17))
        watch.reset(enabled: false)
        XCTAssertFalse(watch.stalled(at: 18))
    }

    func testStallKeepsOnlyReleasesForPreviouslyHeldButtons() {
        var watch = ScreenInputWatch()
        watch.reset(enabled: true)
        XCTAssertTrue(watch.allows(.init(kind: "leftDown"), at: 1))
        _ = watch.number("leftDown", at: 1)
        XCTAssertFalse(watch.allows(.init(kind: "rightDown"), at: 5))
        XCTAssertFalse(watch.allows(.init(kind: "rightUp"), at: 5))
        XCTAssertTrue(watch.allows(.init(kind: "leftUp"), at: 5))
        XCTAssertFalse(watch.allows(.init(kind: "leftUp"), at: 5))
        XCTAssertFalse(watch.allows(.init(kind: "text"), at: 5))
    }

    func testShortcutLayouts() {
        XCTAssertTrue(ScreenKeyLayout.general.actions.isEmpty)
        XCTAssertEqual(ScreenKeyLayout.browser.actions.map(\.code), [33, 30, 37, 15, 17])
        XCTAssertTrue(ScreenKeyLayout.browser.actions.allSatisfy { $0.modifiers == MacKey.command })
        XCTAssertEqual(ScreenKeyLayout.terminal.actions.first?.modifiers, MacKey.control)
    }

    func testStartingFit() {
        var tall = ScreenViewport(content: mac, area: upright)
        XCTAssertEqual(tall.fit, .whole)
        XCTAssertEqual(tall.frame.width, 400, accuracy: 0.01)
        XCTAssertFalse(tall.overflowsX)
        tall.show(.fill)
        XCTAssertEqual(tall.frame.height, 700, accuracy: 0.01)
        XCTAssertTrue(tall.overflowsX)
        XCTAssertFalse(tall.overflowsY)
        let wide = ScreenViewport(content: mac, area: sideways)
        XCTAssertEqual(wide.fit, .whole)
        XCTAssertEqual(wide.frame, CGRect(x: 110, y: 0, width: 600, height: 400))
    }

    func testFirstLayoutIsCenteredRegardlessOfArrivalOrder() {
        let desktop = CGSize(width: 1920, height: 1080)
        let room = CGRect(x: 0, y: 114, width: 430, height: 496)
        let temporary = CGRect(x: 0, y: 114, width: 430, height: 320)
        let first = ScreenViewport(content: desktop, area: room)
        XCTAssertEqual(first.frame.midX, room.midX, accuracy: 0.01)
        XCTAssertEqual(first.frame.midY, room.midY, accuracy: 0.01)
        XCTAssertEqual(first.frame.width, room.width, accuracy: 0.01)
        XCTAssertEqual(first.frame.width / first.frame.height, 16.0 / 9, accuracy: 0.001)
        var late = ScreenViewport(content: .zero, area: .zero)
        late.resize(area: temporary)
        late.resize(content: desktop)
        late.resize(area: room)
        XCTAssertEqual(late, first)
        var early = ScreenViewport(content: desktop, area: .zero)
        early.resize(area: room)
        XCTAssertEqual(early, first)

        late.show(.fill)
        late.resize(area: temporary)
        late.resize(area: room)
        XCTAssertEqual(late.fit, .fill)
        XCTAssertEqual(late.frame.height, room.height, accuracy: 0.01)
        XCTAssertEqual(late.frame.midX, room.midX, accuracy: 0.01)
        let portrait = ScreenViewport(content: CGSize(width: 540, height: 1050), area: room)
        XCTAssertEqual(portrait.fit, .whole)
        XCTAssertFalse(portrait.overflowsY)
    }

    func testCompactPadStaysInReachWhileThePictureZooms() {
        XCTAssertEqual(ScreenViewport.trackpadHeight(in: 406), 116)
        XCTAssertEqual(ScreenViewport.trackpadHeight(in: 760), 167)
        XCTAssertEqual(ScreenViewport.trackpadHeight(in: 1160), 180)
        let desktop = CGSize(width: 1920, height: 1080)
        let room = CGRect(x: 0, y: 106, width: 390, height: 490)
        var v = ScreenViewport(content: .zero, area: .zero)
        v.resize(area: room, padHeight: 116)
        v.resize(content: desktop)
        let overview = v.frame
        XCTAssertEqual(overview.size, CGSize(width: 390, height: 219.375))
        XCTAssertEqual(overview.midY, room.midY)
        XCTAssertEqual(v.padFrame.minY, room.maxY + 8)
        XCTAssertEqual(v.padFrame.height, 104)
        let bottom = room.maxY + 116 - 4
        XCTAssertEqual(v.padFrame.maxY, bottom)
        v.zoom(by: 1.4, around: v.point(CGPoint(x: 0.5, y: 0.5)))
        XCTAssertEqual(v.padFrame.minY, room.maxY + 8)
        XCTAssertEqual(v.padFrame.maxY, bottom)
        v.show(.fill)
        XCTAssertEqual(v.frame.midX, room.midX, accuracy: 0.001)
        XCTAssertEqual(v.padFrame.minY, room.maxY + 8, accuracy: 0.001)
        XCTAssertEqual(v.padFrame.maxY, bottom)
        v.show(.whole)
        v.resize(area: upright)
        XCTAssertTrue(v.padFrame.isEmpty)
        XCTAssertEqual(v.frame.midY, upright.midY)
        v.resize(area: room, padHeight: 116)
        XCTAssertEqual(v.frame, overview)
    }

    func testCursorBitmapKeepsTheHotspotAndAcceptsLegacyPulses() throws {
        let pulse = try JSONDecoder().decode(ScreenPulse.self, from: Data(
            #"{"seq":42,"inputAck":12,"cursor":{"png":"eA==","x":8,"y":17}}"#.utf8))
        XCTAssertEqual(pulse.inputAck, 12)
        let cursor = try XCTUnwrap(pulse.cursor)
        XCTAssertEqual(cursor.frame(pixels: CGSize(width: 20, height: 40), height: 20),
                       CGRect(x: -4, y: -8.5, width: 10, height: 20))
        XCTAssertNil(cursor.frame(pixels: CGSize(width: 8, height: 5), height: 20))
        XCTAssertNil(cursor.frame(pixels: CGSize(width: 512, height: 512), height: 20))
        XCTAssertNil(try JSONDecoder().decode(ScreenPulse.self, from: Data(#"{"seq":1}"#.utf8)).cursor)
    }

    func testPointerFollowsScaleWithoutMovingItsTip() {
        var v = ScreenViewport(content: CGSize(width: 2560, height: 1440), area: upright)
        let pointer = CGPoint(x: 0.54, y: 0.6)
        v.show(.whole)
        XCTAssertEqual(v.pointerScale * 24, 18, accuracy: 0.01)
        let tip = v.point(pointer)
        var letterboxed = v
        letterboxed.zoom(by: 3, around: tip)
        XCTAssertEqual(letterboxed.frame.midY, upright.midY, accuracy: 0.001)
        XCTAssertEqual(letterboxed.normalized(letterboxed.point(pointer)).y, pointer.y, accuracy: 0.001)
        // While letterboxed, the image is centred on the short axis. At
        // 4x both axes can pan, so both can preserve the exact anchor.
        v.zoom(by: 4, around: tip)
        XCTAssertEqual(v.pointerScale * 24, 18, accuracy: 0.001)
        XCTAssertEqual(v.point(pointer).x, tip.x, accuracy: 0.001)
        XCTAssertEqual(v.point(pointer).y, tip.y, accuracy: 0.001)
        v.zoom(by: 100, around: tip)
        XCTAssertEqual(v.pointerScale * 24, 30, accuracy: 0.01)
        XCTAssertEqual(v.normalized(tip).x, pointer.x, accuracy: 0.001)
        XCTAssertEqual(v.normalized(tip).y, pointer.y, accuracy: 0.001)
    }

    func testPadPinchZoomsAtThePointerAndButtonsUseThatLocation() {
        var t = touch(upright, .trackpad)
        t.viewport.show(.fill)
        t.padArea = CGRect(x: 12, y: 812, width: 376, height: 148)
        _ = t.began([CGPoint(x: 150, y: 890)], at: 0)
        _ = t.moved([CGPoint(x: 194, y: 880)], at: 0.1)
        _ = t.ended(left: 0, at: 0.2)
        let before = t.viewport.point(t.cursor)
        let pair = { (gap: CGFloat) in [CGPoint(x: 200 - gap, y: 880), CGPoint(x: 200 + gap, y: 880)] }
        _ = t.began(pair(28), at: 1)
        _ = t.moved(pair(42), at: 1.02)
        _ = t.moved(pair(84), at: 1.04)
        XCTAssertEqual(t.ended(left: 0, at: 1.1), [])
        XCTAssertEqual(t.viewport.point(t.cursor).x, before.x, accuracy: 0.01)
        XCTAssertEqual(t.viewport.point(t.cursor).y, before.y, accuracy: 0.01)
        XCTAssertEqual(kinds(t.press(.left)), ["move", "leftDown", "leftUp"])
        XCTAssertEqual(kinds(t.press(.right)), ["move", "rightDown", "rightUp"])
        let events = t.press(.double)
        XCTAssertEqual(kinds(events), ["move", "leftDown", "leftUp", "leftDown", "leftUp"])
        XCTAssertTrue(events.allSatisfy { $0.x == t.cursor.x && $0.y == t.cursor.y })
        _ = t.began([CGPoint(x: 152, y: 850)], at: 2)
        _ = t.tick(at: 2.6)
        _ = t.moved([CGPoint(x: 185, y: 850)], at: 2.7)
        XCTAssertTrue(t.press(.double).isEmpty)
        XCTAssertEqual(kinds(t.cancelled()), ["leftUp"])
        t.mode = .direct
        XCTAssertTrue(t.press(.left).isEmpty)
    }

    func testZoomKeepsTheSpotUnderTheFingersAndStaysInBounds() {
        var v = ScreenViewport(content: mac, area: sideways)
        let p = CGPoint(x: 400, y: 200)
        let before = v.normalized(p)
        v.zoom(by: 2, around: p)
        XCTAssertEqual(v.normalized(p).x, before.x, accuracy: 0.001)
        XCTAssertEqual(v.normalized(p).y, before.y, accuracy: 0.001)
        v.pan(9999, 9999)
        XCTAssertEqual(v.frame.minX, sideways.minX, accuracy: 0.01)
        XCTAssertEqual(v.frame.minY, sideways.minY, accuracy: 0.01)
        v.zoom(by: 0.01, around: p)
        XCTAssertEqual(v.fit, .whole)
        XCTAssertEqual(v.frame, CGRect(x: 110, y: 0, width: 600, height: 400))
        v.zoom(by: 1000, around: p)
        XCTAssertEqual(v.scale, v.maxScale)
    }

    func testKeyboardKeepsTheSizeAndTurningStartsOver() {
        var v = ScreenViewport(content: mac, area: sideways)
        let scale = v.scale
        v.resize(area: CGRect(x: 60, y: 0, width: 700, height: 150), keyboard: true)
        XCTAssertEqual(v.scale, scale)
        XCTAssertTrue(v.overflowsY)
        v.reveal(CGPoint(x: 0.5, y: 1))
        XCTAssertEqual(v.frame.maxY, 150, accuracy: 0.01)
        v.resize(area: sideways)
        XCTAssertEqual(v.frame, CGRect(x: 110, y: 0, width: 600, height: 400))
        v.resize(area: upright)
        XCTAssertEqual(v.fit, .whole)
    }

    func testTurningWhileTypingKeepsTextAndPointerVisible() {
        var t = touch(upright, .trackpad)
        t.viewport.resize(area: CGRect(x: 60, y: 0, width: 700, height: 16), keyboard: true)
        t.viewport.resize(area: CGRect(x: 60, y: 0, width: 700, height: 126), keyboard: true)
        t.showPointer()
        XCTAssertGreaterThanOrEqual(t.viewport.frame.width, 699)
        XCTAssertTrue(t.viewport.area.contains(t.viewport.point(t.cursor)))
    }

    func testTapClicksWhereItLands() {
        var t = touch(sideways)
        XCTAssertEqual(t.began([CGPoint(x: 110, y: 200)], at: 1), [])
        let out = t.ended(left: 0, at: 1.1)
        XCTAssertEqual(kinds(out), ["move", "leftDown", "leftUp"])
        XCTAssertEqual(out[1].x!, 0, accuracy: 0.001)
        XCTAssertEqual(out[1].y!, 0.5, accuracy: 0.001)
        // The second tap of a double click lands a little off.
        _ = t.began([CGPoint(x: 125, y: 210)], at: 1.2)
        let again = t.ended(left: 0, at: 1.28)
        XCTAssertEqual(kinds(again), ["leftDown", "leftUp"])
        XCTAssertEqual(again[0].x, out[1].x)
        XCTAssertEqual(again[0].y, out[1].y)
    }

    func testOneFingerPansWhereThePictureOverflowsAndScrollsWhereNot() {
        var t = touch(upright)
        t.viewport.show(.fill)
        _ = t.began([CGPoint(x: 200, y: 400)], at: 1)
        _ = t.moved([CGPoint(x: 180, y: 400)], at: 1.02)
        let x = t.viewport.origin.x
        XCTAssertEqual(t.moved([CGPoint(x: 150, y: 402)], at: 1.04), [])
        XCTAssertEqual(t.viewport.origin.x, x - 30, accuracy: 0.01)
        _ = t.ended(left: 0, at: 2)

        _ = t.began([CGPoint(x: 200, y: 400)], at: 3)
        XCTAssertEqual(kinds(t.moved([CGPoint(x: 200, y: 380)], at: 3.02)), ["move"])
        let out = t.moved([CGPoint(x: 200, y: 345)], at: 3.04)
        XCTAssertEqual(kinds(out), ["scroll"])
        XCTAssertEqual(out[0].deltaY!, -50, accuracy: 0.01) // 35 points at a scale of 0.7
    }

    func testFlickGlidesAndATouchOnlyStopsIt() {
        var t = touch(sideways)
        _ = t.began([CGPoint(x: 300, y: 300)], at: 1)
        for i in 1...5 { _ = t.moved([CGPoint(x: 300, y: 300 - 20 * CGFloat(i))], at: 1 + 0.016 * Double(i)) }
        _ = t.ended(left: 0, at: 1.085)
        XCTAssertTrue(t.needsTick)
        XCTAssertEqual(kinds(t.tick(at: 1.1)), ["scroll"])
        _ = t.began([CGPoint(x: 300, y: 200)], at: 1.2)
        XCTAssertFalse(t.needsTick && t.tick(at: 1.9) != [])
        XCTAssertEqual(t.ended(left: 0, at: 1.25), [])
        // Left alone, a glide ends.
        _ = t.began([CGPoint(x: 300, y: 300)], at: 5)
        for i in 1...5 { _ = t.moved([CGPoint(x: 300, y: 300 - 20 * CGFloat(i))], at: 5 + 0.016 * Double(i)) }
        _ = t.ended(left: 0, at: 5.085)
        var now = 5.1
        while t.needsTick, now < 20 { _ = t.tick(at: now); now += 0.016 }
        XCTAssertLessThan(now, 9)
    }

    func testLongPressRightClicksOrDrags() {
        var t = touch(sideways)
        _ = t.began([CGPoint(x: 410, y: 200)], at: 1)
        XCTAssertEqual(t.tick(at: 1.2), [])
        XCTAssertEqual(kinds(t.tick(at: 1.5)), ["move"])
        XCTAssertTrue(t.isHolding)
        XCTAssertEqual(kinds(t.ended(left: 0, at: 1.6)), ["rightDown", "rightUp"])

        _ = t.began([CGPoint(x: 410, y: 200)], at: 3)
        _ = t.tick(at: 3.5)
        let out = t.moved([CGPoint(x: 470, y: 200)], at: 3.6)
        XCTAssertEqual(kinds(out), ["move", "leftDown", "leftDrag"])
        XCTAssertEqual(out[1].x!, 0.5, accuracy: 0.001)
        XCTAssertEqual(out[2].x!, 0.6, accuracy: 0.001)
        XCTAssertEqual(kinds(t.cancelled()), ["leftUp"])
        XCTAssertFalse(t.isTouching)
    }

    func testTwoFingers() {
        var t = touch(sideways)
        let pair = { (y: CGFloat, gap: CGFloat) in [CGPoint(x: 400 - gap, y: y), CGPoint(x: 400 + gap, y: y)] }
        _ = t.began([pair(200, 40)[0]], at: 1)
        _ = t.began(pair(200, 40), at: 1.03)
        XCTAssertEqual(kinds(t.ended(left: 1, at: 1.1)), ["move", "rightDown", "rightUp"])
        XCTAssertEqual(t.ended(left: 0, at: 1.12), [])

        _ = t.began(pair(200, 40), at: 2)
        XCTAssertEqual(kinds(t.moved(pair(215, 41), at: 2.02)), ["move"])
        XCTAssertEqual(kinds(t.moved(pair(235, 60), at: 2.04)), ["scroll"])
        _ = t.ended(left: 1, at: 2.5)
        _ = t.ended(left: 0, at: 2.5)

        _ = t.began(pair(200, 40), at: 3)
        _ = t.moved(pair(200, 50), at: 3.02)
        XCTAssertEqual(t.moved(pair(200, 100), at: 3.04), [])
        XCTAssertEqual(t.viewport.scale, t.viewport.wholeScale * 2, accuracy: 0.001)
    }

    func testTrackpadMovesThePointerAndThePictureFollows() {
        var t = touch(upright, .trackpad)
        t.viewport.show(.fill)
        let before = t.viewport.origin.x
        _ = t.began([CGPoint(x: 50, y: 300)], at: 1)
        _ = t.moved([CGPoint(x: 60, y: 300)], at: 1.02)
        for i in 1...10 { XCTAssertEqual(kinds(t.moved([CGPoint(x: 60 + 15 * CGFloat(i), y: 300)], at: 1.02 + 0.016 * Double(i))), ["move"]) }
        XCTAssertGreaterThan(t.cursor.x, 0.7)
        XCTAssertLessThan(t.viewport.origin.x, before)
        XCTAssertTrue(upright.contains(t.viewport.point(t.cursor)))
        _ = t.ended(left: 0, at: 3)
        let at = t.cursor
        _ = t.began([CGPoint(x: 20, y: 700)], at: 4)
        let out = t.ended(left: 0, at: 4.1)
        XCTAssertEqual(kinds(out), ["move", "leftDown", "leftUp"])
        XCTAssertEqual(out[1].x, at.x)
    }

    func testPacerKeepsOrderAndLosesNothing() {
        var p = ScreenInputPacer()
        let move = { ScreenInputRequest(kind: "move", x: $0, y: 0) }
        XCTAssertEqual(p.push(move(0.1), at: 1), [move(0.1)])
        XCTAssertEqual(p.push(move(0.2), at: 1.001), [])
        XCTAssertEqual(p.push(move(0.3), at: 1.002), [])
        let down = ScreenInputRequest(kind: "leftDown", x: 0.3, y: 0)
        XCTAssertEqual(p.push(down, at: 1.003), [move(0.3), down])
        XCTAssertFalse(p.isWaiting)

        var total = 0.0
        for i in 0..<100 {
            for r in p.push(ScreenInputRequest(kind: "scroll", deltaX: 0, deltaY: 0.3), at: 2 + 0.004 * Double(i)) {
                XCTAssertEqual(r.deltaY, r.deltaY?.rounded())
                total += r.deltaY ?? 0
            }
        }
        total += p.flush(at: 5).first?.deltaY ?? 0
        XCTAssertEqual(total, 30, accuracy: 1)
    }

    func testShortcutKeys() {
        XCTAssertEqual(MacKey.code(for: "C"), 8)
        XCTAssertNil(MacKey.code(for: "中"))
    }
}

extension ScreenTouchTests {
    func testTrackpadFirstStrokeAndTapJitter() {
        var t = touch(upright, .trackpad)
        t.viewport.show(.fill)
        _ = t.began([CGPoint(x: 25, y: 300)], at: 1)
        XCTAssertTrue(t.moved([CGPoint(x: 27, y: 300)], at: 1.01).isEmpty)
        XCTAssertEqual(kinds(t.ended(left: 0, at: 1.02)), ["move", "leftDown", "leftUp"])
        _ = t.began([CGPoint(x: 25, y: 300)], at: 2)
        let first = t.moved([CGPoint(x: 29, y: 300)], at: 2.01)
        XCTAssertEqual(kinds(first), ["move"])
        XCTAssertGreaterThan(t.cursor.x, 0.5)
        XCTAssertTrue(t.ended(left: 0, at: 2.02).isEmpty)
    }

    func testPacerForHighRefreshMovementAndDrag() {
        for kind in ["move", "leftDrag"] {
            var p = ScreenInputPacer()
            for i in 0..<8 {
                let req = ScreenInputRequest(kind: kind, x: Double(i) / 10, y: 0.3)
                XCTAssertEqual(p.push(req, at: Double(i) / 120), [req])
            }
        }
    }
}
