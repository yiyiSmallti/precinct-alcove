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

    func testStartingFit() {
        let tall = ScreenViewport(content: mac, area: upright)
        XCTAssertEqual(tall.fit, .fill)
        XCTAssertEqual(tall.frame.height, 700, accuracy: 0.01)
        XCTAssertTrue(tall.overflowsX)
        XCTAssertFalse(tall.overflowsY)
        let wide = ScreenViewport(content: mac, area: sideways)
        XCTAssertEqual(wide.fit, .whole)
        XCTAssertEqual(wide.frame, CGRect(x: 110, y: 0, width: 600, height: 400))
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
        XCTAssertEqual(v.fit, .fill)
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
