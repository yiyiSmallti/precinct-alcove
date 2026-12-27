import CoreGraphics
import Foundation

/// Where the computer's picture sits on the phone: fitted, or enlarged so that
/// part of it hangs over the edges. The Android app's ScreenTouch.java follows
/// the same rules.
public struct ScreenViewport: Equatable, Sendable {
    public enum Fit: Equatable, Sendable { case whole, fill, custom }

    /// The computer's picture, in its own points.
    public private(set) var content: CGSize
    /// The part of the phone's screen free of bars and the keyboard.
    public private(set) var area: CGRect
    /// Phone points per picture point.
    public private(set) var scale: CGFloat = 1
    public private(set) var origin: CGPoint = .zero
    public private(set) var fit: Fit
    private var automatic = true
    /// The minimum room set aside for the separate pad. Any spare height
    /// below the image belongs to the pad, even during a pinch.
    public private(set) var padHeight: CGFloat = 0

    public init(content: CGSize, area: CGRect) {
        self.content = content
        self.area = area
        fit = .whole
        start()
    }

    /// The initial frame has no previous centre. In particular, (0,0) at
    /// scale 1 is not a useful reference for a large Mac display.
    private mutating func start(keyboard: Bool = false) {
        automatic = true
        guard usable else { return }
        // A narrow keyboard opening may leave almost no height. Otherwise
        // always start with all four edges of the desktop in view.
        fit = keyboard ? .fill : .whole
        apply(fit, around: CGPoint(x: 0.5, y: 0.5))
    }

    public var frame: CGRect {
        CGRect(x: origin.x, y: origin.y, width: content.width * scale, height: content.height * scale)
    }

    private var usable: Bool { content.width > 0 && content.height > 0 && area.width > 0 && area.height > 0 }
    public var wholeScale: CGFloat { usable ? min(area.width / content.width, area.height / content.height) : 1 }
    public var fillScale: CGFloat { usable ? max(area.width / content.width, area.height / content.height) : 1 }
    public var maxScale: CGFloat { max(fillScale * 1.5, wholeScale * 4, 2) }

    /// The local arrow is 24 desktop points high. Keep its tip visible in
    /// a full-screen overview and avoid covering text at high magnification.
    public var pointerScale: CGFloat { min(1.25, max(1.0 / 3, scale)) }

    public var padFrame: CGRect {
        guard usable, padHeight > 0 else { return .zero }
        let top = min(area.maxY, frame.maxY)
        return CGRect(x: area.minX + 10, y: top + 8, width: area.width - 20,
                      height: area.maxY - top + padHeight - 12)
    }

    public var overflowsX: Bool { frame.width > area.width + 1 }
    public var overflowsY: Bool { frame.height > area.height + 1 }

    /// Shows the whole picture, or enough of it to leave no black bars,
    /// keeping what is in the middle there.
    public mutating func show(_ fit: Fit) {
        guard usable else { return }
        automatic = false
        apply(fit, around: visibleCenter)
    }

    private var visibleCenter: CGPoint {
        let visible = frame.intersection(area)
        guard !visible.isEmpty else { return CGPoint(x: 0.5, y: 0.5) }
        return normalized(CGPoint(x: visible.midX, y: visible.midY))
    }

    private mutating func apply(_ fit: Fit, around middle: CGPoint) {
        self.fit = fit
        switch fit {
        case .whole: scale = wholeScale
        case .fill: scale = fillScale
        case .custom: break
        }
        place(middle, at: CGPoint(x: area.midX, y: area.midY))
    }

    public mutating func resize(content: CGSize) {
        guard content != self.content else { return }
        self.content = content
        start()
    }

    /// Turning the phone starts over with what suits the new shape. With the
    /// keyboard up the picture keeps its size and can be panned instead.
    public mutating func resize(area: CGRect, keyboard: Bool = false, padHeight: CGFloat = 0) {
        guard area != self.area || padHeight != self.padHeight else { return }
        let turned = !usable || abs(area.width - self.area.width) > 1
        let middle = visibleCenter
        self.area = area
        self.padHeight = padHeight
        guard usable else { return }
        if turned {
            start(keyboard: keyboard)
        } else if !keyboard, automatic {
            // Safe areas, the first frame and the trackpad can arrive in
            // any order. Only an explicit zoom should override the final fit.
            start()
        } else if !keyboard, fit != .custom {
            apply(fit, around: middle)
        } else {
            clamp()
        }
    }

    public mutating func zoom(by factor: CGFloat, around p: CGPoint) {
        guard usable, factor > 0 else { return }
        let next = min(maxScale, max(wholeScale, scale * factor))
        guard next != scale else { return }
        origin = CGPoint(x: p.x - (p.x - origin.x) * next / scale, y: p.y - (p.y - origin.y) * next / scale)
        scale = next
        automatic = false
        fit = next == wholeScale ? .whole : .custom
        clamp()
    }

    public mutating func pan(_ dx: CGFloat, _ dy: CGFloat) {
        origin.x += dx
        origin.y += dy
        clamp()
    }

    /// Moves the picture just enough to bring a spot of it off the edges.
    public mutating func reveal(_ n: CGPoint, margin: CGFloat = 56) {
        let p = point(n)
        let m = min(margin, area.width / 3, area.height / 3)
        let safe = area.insetBy(dx: m, dy: m)
        pan(min(max(p.x, safe.minX), safe.maxX) - p.x, min(max(p.y, safe.minY), safe.maxY) - p.y)
    }

    /// A phone point as a fraction of the picture, held to its edges.
    public func normalized(_ p: CGPoint) -> CGPoint {
        let f = frame
        guard f.width > 0, f.height > 0 else { return CGPoint(x: 0.5, y: 0.5) }
        return CGPoint(x: min(1, max(0, (p.x - f.minX) / f.width)), y: min(1, max(0, (p.y - f.minY) / f.height)))
    }

    public func point(_ n: CGPoint) -> CGPoint {
        CGPoint(x: origin.x + n.x * frame.width, y: origin.y + n.y * frame.height)
    }

    private mutating func place(_ n: CGPoint, at p: CGPoint) {
        origin = CGPoint(x: p.x - n.x * frame.width, y: p.y - n.y * frame.height)
        clamp()
    }

    private mutating func clamp() {
        func held(_ at: CGFloat, _ size: CGFloat, _ low: CGFloat, _ high: CGFloat) -> CGFloat {
            size <= high - low ? (low + high - size) / 2 : min(low, max(high - size, at))
        }
        origin = CGPoint(x: held(origin.x, frame.width, area.minX, area.maxX),
                         y: padHeight > 0 && frame.height <= area.height
                            ? area.minY : held(origin.y, frame.height, area.minY, area.maxY))
    }
}

/// Turns fingers on the phone into mouse events on the computer.
///
/// Direct: a tap clicks where it lands; one finger pans an enlarged picture
/// and scrolls the computer in the direction the picture does not overflow.
/// Trackpad: one finger moves the pointer and a tap clicks at the pointer.
/// Both: two fingers scroll or pinch, a two-finger tap or a long press is a
/// right click, and a long press that then moves drags with the button down.
public struct ScreenTouch: Sendable {
    public enum Mode: String, Sendable { case direct, trackpad }

    private enum Phase: Equatable {
        case idle
        case pressed, panning, scrolling, pointing
        case held, dragging
        case twoPressed, twoScrolling, pinching
        /// Waits for every finger to lift before listening again.
        case spent
    }

    public var viewport: ScreenViewport
    public var mode: Mode
    /// Separate trackpad below the picture. Empty in landscape or when typing.
    public var padArea: CGRect = .zero
    public static let scrollStripWidth: CGFloat = 30
    /// The pointer, as a fraction of the picture.
    public private(set) var cursor = CGPoint(x: 0.5, y: 0.5) {
        didSet { knowsPointer = true }
    }
    /// The computer does not say where its pointer is; this becomes true with
    /// the first move made from here.
    public private(set) var knowsPointer = false

    private var phase = Phase.idle
    private var start = CGPoint.zero
    private var last = CGPoint.zero
    private var startedAt: TimeInterval = 0
    private var movedAt: TimeInterval = 0
    private var spread: CGFloat = 0
    private var pinchingPad = false
    private var velocity = CGVector.zero
    private var tappedAt: (point: CGPoint, time: TimeInterval)?

    private enum Glide { case pan, scroll }
    private var glide: Glide?
    private var glidedAt: TimeInterval = 0

    static let slop: CGFloat = 8
    static let holdAfter: TimeInterval = 0.42

    public init(viewport: ScreenViewport, mode: Mode) {
        self.viewport = viewport
        self.mode = mode
    }

    /// Whether a long press took hold, for a tap on the user's finger.
    public var isHolding: Bool { phase == .held || phase == .dragging }
    public var isTouching: Bool { phase != .idle }
    /// Whether tick has something to wait for.
    public var needsTick: Bool { phase == .pressed || glide != nil }

    public mutating func began(_ fingers: [CGPoint], at time: TimeInterval) -> [ScreenInputRequest] {
        let caught = glide != nil
        glide = nil
        // A bar or letterbox must never be clamped to the edge of the computer.
        // Only gate the start. A drag that leaves the picture must still end.
        let onPicture = fingers.allSatisfy { viewport.area.contains($0) && viewport.frame.contains($0) }
        let onPad = mode == .trackpad && fingers.allSatisfy { padArea.contains($0) }
        if !isHolding && !onPicture && !onPad {
            phase = .spent
            tappedAt = nil
            return []
        }
        switch (phase, fingers.count) {
        case (.idle, 1):
            if onPad, fingers[0].x >= padArea.maxX - Self.scrollStripWidth {
                // Starting on the strip cannot arm a tap, a hold or a drag.
                phase = .scrolling
                begin(fingers[0], time)
                return []
            }
            // A finger that stops a glide only stops it; it may still drag.
            phase = .pressed
            startedAt = caught ? -.infinity : time
            begin(fingers[0], time)
        case (.idle, 2), (.pressed, 2), (.panning, 2), (.scrolling, 2), (.pointing, 2):
            startedAt = phase == .idle || phase == .pressed ? time : -.infinity
            phase = .twoPressed
            spread = Self.spread(fingers)
            pinchingPad = onPad
            begin(Self.middle(fingers), time)
        case (.held, _), (.dragging, _):
            break
        default:
            phase = .spent
        }
        return []
    }

    public mutating func moved(_ fingers: [CGPoint], at time: TimeInterval) -> [ScreenInputRequest] {
        guard !fingers.isEmpty else { return [] }
        let two = fingers.count == 2
        switch phase {
        case .pressed:
            let p = fingers[0]
            // Preserve small tap jitter, but send the first intentional movement
            // including its delta. Waiting for another sample loses short strokes.
            if mode == .trackpad {
                guard Self.distance(p, start) > 3 else { return [] }
                phase = .pointing
                movePointer(follow(p, time))
                return [mouse("move")]
            }
            guard Self.distance(p, start) > Self.slop else { return [] }
            let sideways = abs(p.x - start.x) > abs(p.y - start.y)
            if sideways ? viewport.overflowsX : viewport.overflowsY {
                phase = .panning
            } else {
                phase = .scrolling
                begin(p, time)
                return point(at: start)
            }
            begin(p, time)
            return []
        case .panning:
            let d = follow(fingers[0], time)
            viewport.pan(d.dx, d.dy)
            return []
        case .scrolling:
            var p = fingers[0]
            if mode == .trackpad { p.x = start.x }
            return scroll(follow(p, time))
        case .pointing:
            movePointer(follow(fingers[0], time))
            return [mouse("move")]
        case .held:
            guard Self.distance(fingers[0], start) > Self.slop else { return [] }
            phase = .dragging
            let down = [mouse("move"), mouse("leftDown")]
            drag(to: fingers[0], time)
            return down + [mouse("leftDrag")]
        case .dragging:
            drag(to: fingers[0], time)
            return [mouse("leftDrag")]
        case .twoPressed where two:
            let middle = Self.middle(fingers), now = Self.spread(fingers)
            if abs(now - spread) > Self.slop * 1.5 {
                phase = .pinching
                spread = now
                begin(middle, time)
            } else if Self.distance(middle, start) > Self.slop {
                phase = .twoScrolling
                let at = start
                begin(middle, time)
                return mode == .direct ? point(at: at) : []
            }
            return []
        case .twoScrolling where two:
            return scroll(follow(Self.middle(fingers), time))
        case .pinching where two:
            let middle = Self.middle(fingers), now = Self.spread(fingers)
            let d = follow(middle, time)
            if !pinchingPad { viewport.pan(d.dx, d.dy) }
            if spread > 1 { viewport.zoom(by: now / spread, around: pinchingPad ? viewport.point(cursor) : middle) }
            if pinchingPad { showPointer() }
            spread = now
            return []
        default:
            return []
        }
    }

    /// Takes a finger lifting; left counts those still down.
    public mutating func ended(left: Int, at time: TimeInterval) -> [ScreenInputRequest] {
        // Extra fingers do not matter to a press that took hold.
        if isHolding, left > 0 { return [] }
        let was = phase
        phase = left == 0 ? .idle : .spent
        switch was {
        case .pressed:
            return startedAt == -.infinity ? [] : tap(time)
        case .held:
            return click("right")
        case .dragging:
            return [mouse("leftUp")]
        case .twoPressed:
            guard time - startedAt < Self.holdAfter else { return [] }
            return (mode == .direct ? point(at: start) : []) + click("right")
        case .panning:
            launch(.pan, time)
        case .scrolling, .twoScrolling:
            launch(.scroll, time)
        default:
            break
        }
        return []
    }

    /// Ends whatever was going on without clicking, letting go of the button.
    public mutating func cancelled() -> [ScreenInputRequest] {
        let was = phase
        phase = .idle
        glide = nil
        tappedAt = nil
        return was == .dragging ? [mouse("leftUp")] : []
    }

    /// Moves on what happens without a finger moving: a long press taking
    /// hold, and a picture or page gliding on after a flick.
    public mutating func tick(at time: TimeInterval) -> [ScreenInputRequest] {
        if phase == .pressed, startedAt != -.infinity, time - startedAt >= Self.holdAfter {
            phase = .held
            return mode == .direct ? point(at: start) : []
        }
        guard let glide else { return [] }
        let dt = min(0.05, max(0, time - glidedAt))
        glidedAt = time
        let d = CGVector(dx: velocity.dx * dt, dy: velocity.dy * dt)
        let slow = CGFloat(exp(-2.6 * dt))
        velocity = CGVector(dx: velocity.dx * slow, dy: velocity.dy * slow)
        if hypot(velocity.dx, velocity.dy) < 24 { self.glide = nil }
        switch glide {
        case .pan:
            let before = viewport.origin
            viewport.pan(d.dx, d.dy)
            if dt > 0, viewport.origin == before { self.glide = nil }
            return []
        case .scroll:
            return scroll(d)
        }
    }

    public mutating func showPointer() {
        if knowsPointer || mode == .trackpad { viewport.reveal(cursor) }
    }

    public enum PointerButton: Sendable { case left, double, right }

    /// Buttons beside the pad act on the arrow, never on the finger's
    /// position in the controls. Leave an existing drag alone.
    public mutating func press(_ button: PointerButton) -> [ScreenInputRequest] {
        guard mode == .trackpad, !isTouching, !viewport.frame.isEmpty, !viewport.area.isEmpty else { return [] }
        glide = nil
        showPointer()
        return [mouse("move")] + click(button == .right ? "right" : "left") + (button == .double ? click("left") : [])
    }

    // MARK: Steps

    private mutating func begin(_ p: CGPoint, _ time: TimeInterval) {
        start = p
        last = p
        movedAt = time
        velocity = .zero
    }

    private mutating func follow(_ p: CGPoint, _ time: TimeInterval) -> CGVector {
        let d = CGVector(dx: p.x - last.x, dy: p.y - last.y)
        let dt = time - movedAt
        if dt > 0 {
            let fresh: CGFloat = dt > 0.1 ? 1 : 0.6
            velocity = CGVector(dx: velocity.dx * (1 - fresh) + d.dx / dt * fresh,
                                dy: velocity.dy * (1 - fresh) + d.dy / dt * fresh)
            movedAt = time
        }
        last = p
        return d
    }

    private mutating func launch(_ kind: Glide, _ time: TimeInterval) {
        guard time - movedAt < 0.08, hypot(velocity.dx, velocity.dy) > 120 else { return }
        glide = kind
        glidedAt = time
    }

    private mutating func tap(_ time: TimeInterval) -> [ScreenInputRequest] {
        var out: [ScreenInputRequest] = []
        if mode == .direct {
            // Fingers land less exactly than a mouse: the second tap of a
            // double click counts as the same spot.
            let again = tappedAt.map { time - $0.time < 0.4 && Self.distance($0.point, start) < 28 } ?? false
            if !again { out = point(at: start) }
        } else {
            out = [mouse("move")]
        }
        tappedAt = (start, time)
        return out + click("left")
    }

    private mutating func drag(to p: CGPoint, _ time: TimeInterval) {
        let d = follow(p, time)
        if mode == .trackpad {
            movePointer(d)
        } else {
            cursor = viewport.normalized(p)
        }
    }

    /// Slow fingers move the pointer less than they travel and quick ones more.
    private mutating func movePointer(_ d: CGVector) {
        let speed = hypot(velocity.dx, velocity.dy)
        let gain = min(2.2, 0.8 + speed / 600)
        let f = viewport.frame
        guard f.width > 0, f.height > 0 else { return }
        cursor = CGPoint(x: min(1, max(0, cursor.x + d.dx * gain / f.width)),
                         y: min(1, max(0, cursor.y + d.dy * gain / f.height)))
        viewport.reveal(cursor)
    }

    private mutating func point(at p: CGPoint) -> [ScreenInputRequest] {
        cursor = viewport.normalized(p)
        return [mouse("move")]
    }

    private func mouse(_ kind: String) -> ScreenInputRequest {
        ScreenInputRequest(kind: kind, x: cursor.x, y: cursor.y)
    }

    private func click(_ button: String) -> [ScreenInputRequest] { [mouse(button + "Down"), mouse(button + "Up")] }

    /// The computer's page follows the finger, whatever the zoom.
    private func scroll(_ d: CGVector) -> [ScreenInputRequest] {
        guard viewport.scale > 0, d.dx != 0 || d.dy != 0 else { return [] }
        return [ScreenInputRequest(kind: "scroll", deltaX: d.dx / viewport.scale, deltaY: d.dy / viewport.scale)]
    }

    private static func distance(_ a: CGPoint, _ b: CGPoint) -> CGFloat { hypot(a.x - b.x, a.y - b.y) }
    private static func spread(_ f: [CGPoint]) -> CGFloat { distance(f[0], f[1]) }
    private static func middle(_ f: [CGPoint]) -> CGPoint { CGPoint(x: (f[0].x + f[1].x) / 2, y: (f[0].y + f[1].y) / 2) }
}

/// Thins out the moves and scrolls of a finger, which come faster than the
/// computer can show them, without holding back or overtaking a click.
public struct ScreenInputPacer: Sendable {
    public static let interval: TimeInterval = 1.0 / 60

    private var waiting: ScreenInputRequest?
    private var sentAt: TimeInterval = -.infinity
    private var owedX = 0.0, owedY = 0.0

    public init() {}

    public var isWaiting: Bool { waiting != nil }

    /// Takes an event and returns what to send now, in order.
    public mutating func push(_ req: ScreenInputRequest, at time: TimeInterval) -> [ScreenInputRequest] {
        var out: [ScreenInputRequest] = []
        guard ["move", "leftDrag", "scroll"].contains(req.kind) else {
            if let w = take() { out.append(w) }
            return out + [req]
        }
        if let w = waiting, w.kind != req.kind, let w = take(w) { out.append(w) }
        if req.kind == "scroll" {
            owedX += req.deltaX ?? 0
            owedY += req.deltaY ?? 0
        }
        waiting = req
        return out + flush(at: time)
    }

    /// Returns the event held back, once its time has come.
    public mutating func flush(at time: TimeInterval) -> [ScreenInputRequest] {
        // A 120 Hz trackpad sample need not wait for the next video frame.
        let gap = waiting?.kind == "scroll" ? Self.interval : Self.interval / 2
        guard waiting != nil, time - sentAt >= gap * 0.9 else { return [] }
        guard let w = take() else { return [] }
        sentAt = time
        return [w]
    }

    private mutating func take(_ w: ScreenInputRequest? = nil) -> ScreenInputRequest? {
        guard let w = w ?? waiting else { return nil }
        waiting = nil
        guard w.kind == "scroll" else { return w }
        // The computer scrolls by whole points; keep the rest for the next.
        let x = owedX.rounded(.towardZero), y = owedY.rounded(.towardZero)
        owedX -= x
        owedY -= y
        return x == 0 && y == 0 ? nil : ScreenInputRequest(kind: "scroll", deltaX: x, deltaY: y, modifiers: w.modifiers)
    }
}

/// Track delivery to the helper, never retry an action whose result is unknown.
/// The counter survives a stream change so a late pulse cannot confirm a new click.
public struct ScreenInputWatch: Sendable {
    private enum Held: Hashable { case left, right, key(UInt16) }
    private var held = Set<Held>()
    private var issued: UInt64 = 0
    private var acknowledged: UInt64 = 0
    private var pendingSince: TimeInterval?
    public private(set) var enabled = false
    public private(set) var confirmed = false

    public init() {}

    public mutating func reset(enabled: Bool) {
        self.enabled = enabled
        held.removeAll()
        confirmed = false
        pendingSince = nil
        acknowledged = issued
    }

    /// A timeout can interrupt a drag. Only its matching release may go
    /// through, never the trailing up event of a blocked click.
    public mutating func allows(_ event: ScreenInputRequest, at now: TimeInterval) -> Bool {
        guard enabled else { return true }
        let paused = stalled(at: now)
        let button: Held
        switch event.kind {
        case "leftDown", "leftUp": button = .left
        case "rightDown", "rightUp": button = .right
        case "keyDown", "keyUp": button = .key(event.keyCode ?? 0)
        default: return !paused
        }
        if event.kind.hasSuffix("Up") { return held.remove(button) != nil }
        if paused { return false }
        held.insert(button)
        return true
    }

    public mutating func number(_ kind: String, at now: TimeInterval) -> UInt64? {
        guard enabled, kind != "move", kind != "leftDrag" else { return nil }
        issued += 1
        if pendingSince == nil { pendingSince = now }
        return issued
    }

    public mutating func acknowledge(_ id: UInt64, at now: TimeInterval) {
        guard enabled, id > acknowledged, id <= issued else { return }
        acknowledged = id
        confirmed = true
        pendingSince = id == issued ? nil : now
    }

    public var pending: Bool { pendingSince != nil }

    public func stalled(at now: TimeInterval) -> Bool {
        guard let pendingSince else { return false }
        return now - pendingSince >= 3
    }
}

/// Only a category comes from the Mac. No window or URL is needed.
public enum ScreenKeyLayout: String, Sendable {
    case browser, terminal, general

    public struct Action: Sendable {
        public let title: String
        public let code: UInt16
        public let modifiers: UInt32

        init(_ title: String, _ code: UInt16, _ modifiers: UInt32) {
            self.title = title
            self.code = code
            self.modifiers = modifiers
        }
    }

    public var actions: [Action] {
        switch self {
        case .browser:
            return [Action(String(localized: "后退"), 33, MacKey.command),
                    Action(String(localized: "前进"), 30, MacKey.command),
                    Action(String(localized: "地址栏"), 37, MacKey.command),
                    Action(String(localized: "刷新"), 15, MacKey.command),
                    Action(String(localized: "新标签页"), 17, MacKey.command)]
        case .terminal:
            return [Action("⌃C", 8, MacKey.control), Action("⌃A", 0, MacKey.control), Action("⌃E", 14, MacKey.control),
                    Action("⌃L", 37, MacKey.control)]
        case .general:
            return []
        }
    }
}

/// Key codes of a US keyboard, for shortcuts such as ⌘C.
public enum MacKey {
    public static let returnKey: UInt16 = 36, tab: UInt16 = 48, delete: UInt16 = 51, escape: UInt16 = 53
    public static let left: UInt16 = 123, right: UInt16 = 124, down: UInt16 = 125, up: UInt16 = 126
    public static let forwardDelete: UInt16 = 117, home: UInt16 = 115, end: UInt16 = 119
    public static let pageUp: UInt16 = 116, pageDown: UInt16 = 121
    /// F1 to F12, which are not in order on a Mac.
    public static let function: [UInt16] = [122, 120, 99, 118, 96, 97, 98, 100, 101, 109, 103, 111]
    public static let shift: UInt32 = 1, control: UInt32 = 2, option: UInt32 = 4, command: UInt32 = 8
    private static let commandKey: UInt16 = 55

    private static let codes: [Character: UInt16] = [
        "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11, "q": 12,
        "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23,
        "=": 24, "9": 25, "7": 26, "-": 27, "8": 28, "0": 29, "]": 30, "o": 31, "u": 32, "[": 33, "i": 34,
        "p": 35, "l": 37, "j": 38, "'": 39, "k": 40, ";": 41, "\\": 42, ",": 43, "/": 44, "n": 45, "m": 46,
        ".": 47, " ": 49, "`": 50,
    ]

    public static func code(for c: Character) -> UInt16? { codes[Character(c.lowercased())] }

    /// Presses and lets go of a key. The app switcher stays up until ⌘
    /// itself is let go of, so there ⌘ is pressed as a key of its own.
    public static func press(_ code: UInt16, modifiers: UInt32 = 0) -> [ScreenInputRequest] {
        func key(_ kind: String, _ code: UInt16, _ held: UInt32) -> ScreenInputRequest {
            ScreenInputRequest(kind: kind, keyCode: code, modifiers: held)
        }
        let stroke = [key("keyDown", code, modifiers), key("keyUp", code, modifiers)]
        guard code == tab, modifiers & command != 0 else { return stroke }
        return [key("keyDown", commandKey, modifiers)] + stroke + [key("keyUp", commandKey, modifiers & ~command)]
    }
}

/// The shortcuts offered by name, the same on both phones.
public enum MacShortcut: CaseIterable, Sendable {
    case copy, paste, undo, switchApp, selectAll, cut, redo, find, save, spotlight, closeWindow, screenshot

    public static let favorites: [Self] = [.copy, .paste, .undo, .switchApp, .selectAll]

    public var key: (code: UInt16, modifiers: UInt32) {
        let c = MacKey.command
        switch self {
        case .copy: return (8, c)
        case .paste: return (9, c)
        case .undo: return (6, c)
        case .selectAll: return (0, c)
        case .cut: return (7, c)
        case .redo: return (6, c | MacKey.shift)
        case .find: return (3, c)
        case .save: return (1, c)
        case .switchApp: return (MacKey.tab, c)
        case .spotlight: return (49, c)
        case .closeWindow: return (13, c)
        case .screenshot: return (20, c | MacKey.shift)
        }
    }

    public var title: String {
        switch self {
        case .copy: return String(localized: "复制")
        case .paste: return String(localized: "粘贴")
        case .undo: return String(localized: "撤销")
        case .selectAll: return String(localized: "全选")
        case .cut: return String(localized: "剪切")
        case .redo: return String(localized: "重做")
        case .find: return String(localized: "查找")
        case .save: return String(localized: "保存")
        case .switchApp: return String(localized: "切换应用")
        case .spotlight: return String(localized: "聚焦搜索")
        case .closeWindow: return String(localized: "关闭窗口")
        case .screenshot: return String(localized: "截图")
        }
    }

    public var keys: String {
        switch self {
        case .copy: return "⌘C"
        case .paste: return "⌘V"
        case .undo: return "⌘Z"
        case .selectAll: return "⌘A"
        case .cut: return "⌘X"
        case .redo: return "⇧⌘Z"
        case .find: return "⌘F"
        case .save: return "⌘S"
        case .switchApp: return "⌘Tab"
        case .spotlight: return "⌘␣"
        case .closeWindow: return "⌘W"
        case .screenshot: return "⇧⌘3"
        }
    }
}

public extension RemoteSession {
    /// Sends an input event without waiting for a reply. JSON-RPC notifications
    /// are read in order by the desktop, so a lost movement is not allowed to
    /// hold back the next one.
    func postScreenInput(_ req: ScreenInputRequest, orderedNotifications: Bool = false) {
        guard canStreamScreen else { return }
        // Current desktops serialize notifications with requests. Avoid
        // blocking subsequent input on a reply behind a large video frame.
        if orderedNotifications || req.kind == "move" || req.kind == "scroll" {
            rpc.notify(RemoteMethod.screenInput, req)
        } else {
            rpc.sendNoReply(RemoteMethod.screenInput, req)
        }
    }
}
