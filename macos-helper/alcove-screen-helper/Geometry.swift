import CoreGraphics
import Foundation

// Sizes and places, without the system. Checked by GeometryTests.swift.

/// H.264 ends at level 5.2, and Apple's encoder at 4096 across.
let longestSide = 4096.0, mostPixels = 4096.0 * 2304

/// The picture for a source of `pixels`, its longer side at most `most`
/// (0: as sharp as the screen). Never enlarged; H.264 wants even numbers.
func pictureSize(_ pixels: CGSize, most: Int) -> (width: Int, height: Int) {
    let w = max(2, pixels.width), h = max(2, pixels.height)
    let limit = most > 0 ? min(Double(max(320, most)), longestSide) : longestSide
    let scale = min(1, limit / max(w, h), (mostPixels / (w * h)).squareRoot())
    func even(_ n: Double) -> Int { max(2, Int((n * scale).rounded()) / 2 * 2) }
    return (even(w), even(h))
}

/// The phone's shape, as large as asked if it fits into `room`.
func fitted(_ phone: CGSize, into room: CGSize) -> CGSize {
    guard phone.width > 0, phone.height > 0 else { return room }
    let scale = min(1, room.width / phone.width, room.height / phone.height)
    return CGSize(width: (phone.width * scale).rounded(.down), height: (phone.height * scale).rounded(.down))
}

/// `frame` moved, and made smaller only where it must be, to lie in `room`.
func placed(_ frame: CGRect, in room: CGRect) -> CGRect {
    let w = min(frame.width, room.width), h = min(frame.height, room.height)
    return CGRect(x: min(max(frame.minX, room.minX), room.maxX - w),
                  y: min(max(frame.minY, room.minY), room.maxY - h), width: w, height: h)
}

/// What a phone may ask a display to be, in points.
func phoneDisplaySize(_ w: Double, _ h: Double) -> CGSize? {
    guard w.isFinite, h.isFinite, w >= 200, h >= 200, w <= 2048, h <= 2048 else { return nil }
    return CGSize(width: Double(Int(w) / 2 * 2), height: Double(Int(h) / 2 * 2))
}

/// The same shape for a display of its own. macOS 27 refuses the 2× mode of
/// one whose short side is under about 530 points.
func roomyDisplaySize(_ s: CGSize) -> CGSize {
    let up = max(1, 540 / min(s.width, s.height))
    func even(_ v: Double) -> Double { Double(Int((v * up / 2).rounded()) * 2) }
    return CGSize(width: min(2048, even(s.width)), height: min(2048, even(s.height)))
}

/// Left of every other display, tops aligned with the leftmost: macOS likes
/// to make one that comes on the right the main one.
func besideOrigin(_ size: CGSize, others: [CGRect]) -> CGPoint {
    guard let left = others.min(by: { $0.minX < $1.minX }) else { return .zero }
    return CGPoint(x: left.minX - size.width, y: left.minY)
}

func near(_ a: CGRect, _ b: CGRect, _ by: CGFloat = 2) -> Bool {
    abs(a.minX - b.minX) <= by && abs(a.minY - b.minY) <= by && abs(a.width - b.width) <= by && abs(a.height - b.height) <= by
}

/// Where a fraction of the picture is on the Mac.
func spot(_ x: Double, _ y: Double, in shown: CGRect) -> CGPoint {
    func held(_ n: Double) -> Double { n.isFinite ? max(0, min(1, n)) : 0.5 }
    // The far edge itself is already the neighbouring display's.
    return CGPoint(x: min(shown.minX + held(x) * shown.width, shown.maxX - 1),
                   y: min(shown.minY + held(y) * shown.height, shown.maxY - 1))
}

/// Tells a screen that is still from a capture that died. ScreenCaptureKit
/// may send nothing for either, so after a while without a sound it is
/// started over, which always brings one picture. Each time the screen turns
/// out to have been just still, the next look waits longer.
struct CaptureWatch {
    static let first: TimeInterval = 8, longest: TimeInterval = 60
    /// A new start shows its first picture, and a click its effect, by then.
    static let answer: TimeInterval = 3
    static let apart: TimeInterval = 20
    enum Verdict: Equatable { case fine, restart, dead }

    private var startedAt: TimeInterval = 0
    private var heardAt: TimeInterval = 0
    private var pokedAt: TimeInterval?
    private var patience = CaptureWatch.first
    private var answered = false
    private var fruitless = 0
    private var ours = false

    /// `byWatch`: because of a verdict here, not because someone asked.
    mutating func started(at now: TimeInterval, byWatch: Bool = false) {
        if !byWatch {
            patience = Self.first
            fruitless = 0
        }
        ours = byWatch
        startedAt = now
        heardAt = now
        pokedAt = nil
        answered = false
    }

    mutating func heard(at now: TimeInterval) {
        if !answered {
            answered = true
            fruitless = 0
            if ours { patience = min(Self.longest, patience * 2) }
        }
        heardAt = now
        pokedAt = nil
    }

    /// The person clicked or typed, which mostly changes something.
    mutating func poked(at now: TimeInterval) {
        if pokedAt == nil { pokedAt = now }
    }

    mutating func judge(at now: TimeInterval) -> Verdict {
        if !answered {
            guard now - heardAt >= Self.answer else { return .fine }
            fruitless += 1
            return fruitless >= 3 ? .dead : .restart
        }
        if let pokedAt, now - pokedAt >= Self.answer, now - startedAt >= Self.apart { return .restart }
        return now - heardAt >= patience ? .restart : .fine
    }

    /// A sleeping display owes nothing.
    mutating func excused(at now: TimeInterval) {
        heardAt = now
        pokedAt = nil
    }
}
