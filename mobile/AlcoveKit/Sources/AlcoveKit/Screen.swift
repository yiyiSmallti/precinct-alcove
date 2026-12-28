import Foundation

/// One display available for screen sharing on the connected desktop.
public struct ScreenDisplay: Codable, Sendable, Equatable, Identifiable {
    public var id: UInt32
    public var name: String
    public var width: Int
    public var height: Int
    public var main: Bool?
}

/// macOS Screen Recording and Accessibility permission state on the desktop.
public struct ScreenPermissions: Codable, Sendable, Equatable {
    public var screenRecording: Bool
    public var accessibility: Bool

    public init(screenRecording: Bool = false, accessibility: Bool = false) {
        self.screenRecording = screenRecording
        self.accessibility = accessibility
    }
}

public struct ScreenRelayOffer: Codable, Sendable, Equatable {
    public let address: String
    public let ticket: String

    var valid: Bool {
        guard let (host, port) = splitHostPort(address), address == "\(host):\(port)",
              BirthdayPunch.isPublicIPv4(host) else { return false }
        return ticket.utf8.count == 32 && ticket.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }
}

public struct ScreenListResponse: Codable, Sendable, Equatable {
    public var supported: Bool
    public var displays: [ScreenDisplay]
    public var permissions: ScreenPermissions
    public var reason: String?
    public var screenRelay: ScreenRelayOffer?
    /// An older host would treat even a silent preview as a full takeover.
    public var canPreview: Bool?
    /// The desktop answers the clipboard calls.
    public var clipboard: Bool?
    /// It lists its windows and can show one alone.
    public var windows: Bool?
    /// The desktop can raise a visible window without changing the capture.
    public var focusWindow: Bool?
    /// It can make a display of the phone's shape.
    public var phoneDisplay: Bool?
}

/// One window on the desktop's screen.
public struct ScreenWindow: Codable, Sendable, Equatable, Identifiable {
    public var icon: Data?
    public var thumbnail: Data?
    public var id: UInt32
    public var app: String
    public var title: String?
    public var width: Int
    public var height: Int
}

/// What the picture shows, in the desktop's points.
public struct ScreenSource: Codable, Sendable, Equatable {
    public var displayId: UInt32
    public var windowId: UInt32?
    public var phoneDisplay: Bool?
    public var width: Int
    public var height: Int
}

public struct ScreenCursor: Codable, Sendable, Equatable {
    public var png: Data
    public var x, y: CGFloat

    /// Aspect and hotspot are in bitmap pixels. Scale both together.
    public func frame(pixels: CGSize, height: CGFloat) -> CGRect? {
        guard png.count <= 32 * 1024, pixels.width > 0, pixels.height > 0,
              pixels.width <= 128, pixels.height <= 128, height > 0,
              (0...pixels.width).contains(x), (0...pixels.height).contains(y) else { return nil }
        let k = height / max(pixels.width, pixels.height)
        return CGRect(x: -x * k, y: -y * k, width: pixels.width * k, height: pixels.height * k)
    }
}

/// Arrives every second and when input or the cursor changes.
public struct ScreenPulse: Codable, Sendable, Equatable {
    /// The last video frame sent before it.
    public var seq: UInt64
    public var asleep: Bool?
    public var inputAck: UInt64?
    public var keyLayout: String?
    public var cursor: ScreenCursor?
}

/// How much picture to ask for. The Android app offers the same three.
public enum ScreenQuality: String, Codable, CaseIterable, Sendable {
    case auto, clear, saver

    public var title: String {
        switch self {
        case .auto: return String(localized: "自动")
        case .clear: return String(localized: "清晰")
        case .saver: return String(localized: "省流量")
        }
    }
}

public struct ScreenStartRequest: Codable, Sendable, Equatable {
    public var displayId: UInt32?
    public var maxWidth: Int?
    public var fps: Int?
    public var bitrateKbps: Int?
    public var audio: Bool
    public var localCursor: Bool?

    public var frameFeedback: Bool?
    /// As high as the bitrate may go; older desktops ignore it.
    public var maxKbps: Int?

    /// One window alone.
    public var windowId: UInt32?
    /// The shape the window, or a display made for the phone, should take.
    public var fitWidth: Int?
    public var fitHeight: Int?
    public var pulse: Bool?
    /// An explicitly requested, silent view of the existing desktop. No input or layout changes.
    public var preview: Bool?

    public static func preview(displayID: UInt32?) -> Self {
        var r = ScreenStartRequest(displayId: displayID, maxWidth: 800, fps: 10,
                                   bitrateKbps: 650, audio: false, localCursor: false)
        r.maxKbps = 650
        r.preview = true
        r.pulse = true
        r.frameFeedback = true
        return r
    }

    /// The Mac's points for one of the phone's. At one to one hardly any Mac
    /// app fits the width of a phone.
    public static let fitScale = 1.3

    public mutating func fit(_ room: CGSize) {
        guard room.width > 0, room.height > 0 else { return }
        fitWidth = Int((room.width * Self.fitScale).rounded())
        fitHeight = Int((room.height * Self.fitScale).rounded())
    }

    /// The bitrate starts at 4000 at most: above that the desktop does not
    /// adapt it to what the phone acknowledges.
    public static func interactive(displayID: UInt32?, quality: ScreenQuality = .auto) -> ScreenStartRequest {
        var req = ScreenStartRequest(displayId: displayID, maxWidth: 1920, fps: 60, bitrateKbps: 4000, audio: true, localCursor: false)
        req.frameFeedback = true
        req.pulse = true
        switch quality {
        case .auto: break
        case .clear:
            req.maxWidth = 0
            req.fps = 30
            req.maxKbps = 12000
        case .saver:
            req.maxWidth = 1280
            req.fps = 20
            req.bitrateKbps = 1500
            req.maxKbps = 1500
        }
        return req
    }

    public init(displayId: UInt32? = nil, maxWidth: Int? = 0, fps: Int? = 60, bitrateKbps: Int? = 0, audio: Bool = true, localCursor: Bool? = nil) {
        self.displayId = displayId
        self.maxWidth = maxWidth
        self.fps = fps
        self.bitrateKbps = bitrateKbps
        self.audio = audio
        self.localCursor = localCursor
    }
}

public struct ScreenStartResponse: Codable, Sendable, Equatable {
    public var displayId: UInt32
    public var width: Int
    public var height: Int
    public var fps: Int
    public var orderedInput: Bool?
    public var inputFeedback: Bool?
    public var videoCodec: String
    public var localCursor: Bool?
    public var audioCodec: String?
    public var sampleRate: Int?
    public var channels: Int?
    public var permissions: ScreenPermissions
    public var clipboard: Bool?
    public var source: ScreenSource?
    /// Why it is not what was asked for.
    public var note: String?
}

/// The computer's clipboard as plain text.
public struct ScreenClipboard: Codable, Sendable, Equatable {
    /// What one call carries, in bytes of UTF-8.
    public static let limit = 256 << 10

    public var text: String?
    public var truncated: Bool?
    /// A password manager marked it; the text is left out.
    public var concealed: Bool?
}

public struct ScreenInputRequest: Codable, Sendable, Equatable {
    public var inputID: UInt64?
    public var kind: String
    public var x: Double?
    public var y: Double?
    public var deltaX: Double?
    public var deltaY: Double?
    public var keyCode: UInt16?
    public var modifiers: UInt32?
    public var text: String?

    public init(kind: String, x: Double? = nil, y: Double? = nil, deltaX: Double? = nil, deltaY: Double? = nil,
                keyCode: UInt16? = nil, modifiers: UInt32? = nil, text: String? = nil) {
        self.kind = kind
        self.x = x
        self.y = y
        self.deltaX = deltaX
        self.deltaY = deltaY
        self.keyCode = keyCode
        self.modifiers = modifiers
        self.text = text
    }
}

public struct ScreenVideoPush: Codable, Sendable {
    public var seq: UInt64
    public var probeID: UInt64?
    public var roundTripMs: Int?
    public var ptsUs: Int64
    public var keyframe: Bool?
    public var width: Int?
    public var height: Int?
    public var sps: Data?
    public var pps: Data?
    public var data: Data
}

public struct ScreenAudioPush: Codable, Sendable {
    public var seq: UInt64
    public var ptsUs: Int64
    public var sampleRate: Int?
    public var channels: Int?
    public var data: Data
}

public struct ScreenStatePush: Codable, Sendable, Equatable {
    public var running: Bool
    public var error: String?
    public var permissions: ScreenPermissions?
    /// The picture goes on, but of this.
    public var source: ScreenSource?
    public var note: String?
}

/// What the remote desktop remembers for each computer.
public struct ScreenPreferences: Codable, Sendable, Equatable {
    /// nil until another display than the main one was picked.
    public var displayID: UInt32?
    public var quality = ScreenQuality.auto
    public var muted = false
    public var trackpad = false
    /// Resizing a single window must not opt the user into moving every
    /// window to a temporary display the next time they connect.
    public var fit = false
    public var fitWindow = false

    public init() {}

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        displayID = try? c.decodeIfPresent(UInt32.self, forKey: .displayID)
        quality = (try? c.decodeIfPresent(ScreenQuality.self, forKey: .quality)) ?? .auto
        muted = (try? c.decodeIfPresent(Bool.self, forKey: .muted)) ?? false
        trackpad = (try? c.decodeIfPresent(Bool.self, forKey: .trackpad)) ?? false
        fit = (try? c.decodeIfPresent(Bool.self, forKey: .fit)) ?? false
        fitWindow = (try? c.decodeIfPresent(Bool.self, forKey: .fitWindow)) ?? false
    }

    private static func key(_ computer: String) -> String { "remoteDesktop.\(computer)" }

    public static func load(_ computer: String, from defaults: UserDefaults = .standard) -> ScreenPreferences {
        if let data = defaults.data(forKey: key(computer)), let kept = try? JSONDecoder().decode(Self.self, from: data) { return kept }
        // The touch mode used to be one for every computer.
        var fresh = ScreenPreferences()
        fresh.trackpad = defaults.bool(forKey: "remoteDesktop.trackpad")
        return fresh
    }

    public func save(_ computer: String, to defaults: UserDefaults = .standard) {
        if let data = try? JSONEncoder().encode(self) { defaults.set(data, forKey: Self.key(computer)) }
    }
}

/// Whether the picture keeps up, from the frames that arrive. A desktop
/// sends none while its screen is still, so few frames alone say nothing;
/// what counts is the round trip, frames the desktop had to skip (gaps in
/// seq), and frames that take longer and longer to get here.
public struct ScreenLinkHealth: Sendable {
    public enum Level: Equatable, Sendable { case good, slow }

    public private(set) var level = Level.good
    public private(set) var roundTripMs: Int?
    /// Frames that arrived in the last second judged.
    public private(set) var fps = 0

    private var lastSeq: UInt64?
    private var received = 0, skipped = 0
    private var baseline: Double?
    private var lag = 0.0
    private var lastAt = 0.0
    private var judgedAt: TimeInterval?
    private var bad = 0, clean = 0

    static let slowRoundTrip = 250
    static let slowLag = 0.4

    public init() {}

    public mutating func frame(seq: UInt64, ptsUs: Int64, roundTripMs: Int?, at time: TimeInterval) {
        let travel = time - Double(ptsUs) / 1_000_000
        if let last = lastSeq, seq > last {
            skipped += Int(min(seq - last - 1, 10_000))
            // The two clocks drift apart a little; let the baseline follow.
            baseline = min(travel, (baseline ?? travel) + (time - lastAt) * 0.0005)
        } else {
            baseline = travel // The first frame, or capture started over.
        }
        lag = max(lag, travel - (baseline ?? travel))
        lastSeq = seq
        lastAt = time
        received += 1
        if let roundTripMs { self.roundTripMs = roundTripMs }
    }

    /// Call about once a second. It takes two bad seconds to turn slow and
    /// three clean ones to turn back, so one large frame does not flicker.
    @discardableResult
    public mutating func judge(at time: TimeInterval) -> Level {
        let span = max(0.5, time - (judgedAt ?? time - 1))
        fps = Int((Double(received) / span).rounded())
        let late = received > 0 && ((roundTripMs ?? 0) >= Self.slowRoundTrip || lag >= Self.slowLag)
        let dropping = skipped >= 3 && skipped * 5 >= received + skipped
        if late || dropping {
            bad += 1
            clean = 0
        } else {
            bad = 0
            clean += 1
        }
        if bad >= 2 { level = .slow } else if clean >= 3 { level = .good }
        received = 0
        skipped = 0
        lag = 0
        judgedAt = time
        return level
    }
}

/// A last resort after the computer has had time to lower the bitrate.
/// Counts active seconds only. A quiet desktop cannot prove a recovery.
/// Repeated failed upgrades need a longer stable interval (up to 2 minutes).
public struct ScreenAutoQuality: Sendable {
    public private(set) var reduced = false
    private var poor = 0, stable = 0, recovery = 20

    public init() {}

    /// Called once a second in automatic mode. Changes only the current
    /// stream, never the saved preset, and never cuts off a gesture.
    public mutating func update(slow: Bool, fps: Int, roundTrip: Int?, idle: Bool) -> Bool {
        if fps == 0 {
            poor = 0
            return false
        }
        poor = slow ? min(5, poor + 1) : 0
        let fast = !slow && (1..<180).contains(roundTrip ?? 0)
        stable = fast ? min(recovery, stable + 1) : 0
        guard idle else { return false }
        if !reduced && poor >= 5 {
            reduced = true
        } else if reduced && stable >= recovery {
            reduced = false
            recovery = min(120, recovery * 2)
        } else {
            return false
        }
        stable = 0
        poor = 0
        return true
    }
}

/// Tells a picture that is stuck from a screen that is still: the desktop
/// says every second which frame it sent last, and the phone knows which one
/// it showed last. Only frames handed to the screen count, not those that
/// arrived. The Android app's ScreenFreeze follows the same rules.
public struct ScreenFreezeWatch: Sendable {
    public enum Step: Equatable, Sendable {
        case fine
        /// Stuck; the decoder is to start over with a keyframe. Said once.
        case nudge
        /// That did not help: the connection is to be made anew.
        case rebuild
    }

    static let stuckAfter: TimeInterval = 2
    static let quietAfter: TimeInterval = 4
    static let rebuildAfter: TimeInterval = 7

    public private(set) var frozen = false
    private var shownSeq: UInt64 = 0
    private var owedSeq: UInt64 = 0
    /// Since when a frame that was sent is not on the screen.
    private var owedAt: TimeInterval?
    /// nil from an older desktop, which never pulses: nothing is judged.
    private var pulseAt: TimeInterval?
    private var nudged = false

    public init() {}

    public mutating func shown(_ seq: UInt64, at time: TimeInterval) {
        shownSeq = seq // Smaller again after a new start.
        // Behind but moving is slow, not stuck.
        owedAt = shownSeq >= owedSeq ? nil : time
    }

    public mutating func pulse(_ p: ScreenPulse, at time: TimeInterval) {
        pulseAt = time
        owedSeq = p.seq
        if shownSeq >= owedSeq { owedAt = nil } else if owedAt == nil { owedAt = time }
    }

    /// Call about once a second.
    public mutating func judge(at time: TimeInterval) -> Step {
        let owing = owedAt.map { time - $0 } ?? 0
        let quiet = pulseAt.map { time - $0 } ?? 0
        frozen = owing >= Self.stuckAfter || quiet >= Self.quietAfter
        guard frozen else {
            nudged = false
            return .fine
        }
        if max(owing, quiet) >= Self.rebuildAfter { return .rebuild }
        guard !nudged, owing >= Self.stuckAfter else { return .fine }
        nudged = true
        return .nudge
    }
}

/// When a dropped picture is asked for again. A connection that comes back
/// only to drop at once keeps counting, so this ends.
public struct ScreenRetry: Sendable {
    public static let delays: [TimeInterval] = [0.3, 1, 2, 4, 8, 15]
    /// A picture that lasted this long starts the count over.
    public static let steadyAfter: TimeInterval = 10
    public static let patience: TimeInterval = 60

    public private(set) var attempt = 0

    public init() {}

    /// The wait before the next try, or nil to give up. Tries that run into
    /// timeouts end on patience rather than on their number.
    public mutating func next(after elapsed: TimeInterval = 0) -> TimeInterval? {
        guard attempt < Self.delays.count, elapsed < Self.patience else { return nil }
        defer { attempt += 1 }
        return Self.delays[attempt]
    }

    public mutating func dropped(afterStreaming seconds: TimeInterval) {
        if seconds >= Self.steadyAfter { attempt = 0 }
    }
}

/// Why there is no picture, as far as it changes what to do about it.
public struct ScreenFailure: Error, Equatable, Sendable {
    public enum Kind: Equatable, Sendable, CaseIterable {
        case screenRecording, offline, outdated, noPath, noNetwork, unsupported, refused, replaced, other
    }

    public var kind: Kind
    /// In words, where the cause alone does not say it all.
    public var detail: String

    public init(_ kind: Kind, detail: String = "") {
        self.kind = kind
        self.detail = detail
    }

    /// Trying again changes nothing until someone does something about it.
    public var isFinal: Bool {
        switch kind {
        case .screenRecording, .outdated, .unsupported, .refused, .replaced: return true
        case .offline, .noPath, .noNetwork, .other: return false
        }
    }

    public init(_ error: Error?, permissions: ScreenPermissions? = nil, networkUp: Bool = true) {
        if let known = error as? ScreenFailure {
            self = known
            return
        }
        let detail = error?.localizedDescription ?? ""
        guard networkUp else { self.init(.noNetwork); return }
        switch error {
        case let punch as PunchFailure:
            switch punch.kind {
            case .offline, .unreachable: self.init(.offline, detail: detail)
            case .symmetric, .blocked, .vpn, .noAnswer: self.init(.noPath, detail: detail)
            }
        case AlcoveError.rpc(let code, let message)?:
            if code == -32040 || code == -32041 {
                self.init(.refused, detail: detail)
            } else {
                self.init(host: message, shown: detail, permissions: permissions)
            }
        case AlcoveError.rejected?: self.init(.refused, detail: detail)
        case AlcoveError.refused(let why)?: self.init(.other, detail: why)
        case AlcoveError.protocolError?: self.init(.other, detail: detail)
        default: self.init(.offline, detail: detail)
        }
    }

    /// From what the desktop wrote: it sends words, not codes.
    public init(host message: String, shown: String? = nil, permissions: ScreenPermissions? = nil) {
        func says(_ needles: String...) -> Bool { needles.contains { message.localizedCaseInsensitiveContains($0) } }
        let detail = shown ?? message
        if says("另一台设备") {
            self.init(.replaced, detail: detail)
        } else if says("unknown remote method", "alcove-screen-helper") {
            self.init(.outdated, detail: detail)
        } else if says("仅支持 macOS") {
            self.init(.unsupported, detail: detail)
        } else if permissions?.screenRecording == false || says("TCC") {
            self.init(.screenRecording, detail: detail)
        } else {
            self.init(.other, detail: detail)
        }
    }
}

extension RemoteMethod {
    static let screenClipboardGet = "remote.screen.clipboard.get"
    static let screenClipboardSet = "remote.screen.clipboard.set"
}

public extension RemoteSession {
    /// Only on a tap: nothing is copied between the two by itself.
    func screenClipboard() async throws -> ScreenClipboard {
        try requireScreenTransport()
        return try await rpc.call(RemoteMethod.screenClipboardGet, RPCConnection.Empty(), as: ScreenClipboard.self)
    }

    func setScreenClipboard(_ text: String) async throws {
        try requireScreenTransport()
        guard text.utf8.count <= ScreenClipboard.limit else {
            throw AlcoveError.refused(String(localized: "内容太长，一次最多 256 KB"))
        }
        _ = try await rpc.call(RemoteMethod.screenClipboardSet, ["text": text], as: OKResponse.self)
    }

    var canStreamScreen: Bool { transport.isDirectOrPunched || isScreenRelay }

    private func requireScreenTransport() throws {
        guard canStreamScreen else {
            throw AlcoveError.refused(String(localized: "远程桌面需要直连、打洞或高速中继"))
        }
    }

    /// Sent by the reader, independent of the UI thread and the decoder.
    func acknowledgeFrame(_ id: UInt64) {
        guard canStreamScreen, id > 0 else { return }
        struct FrameAck: Encodable {
            let kind = "frameAck"
            let probeID: UInt64
        }
        rpc.notify(RemoteMethod.screenInput, FrameAck(probeID: id))
    }

    func screenList(allowFastRelay: Bool = false) async throws -> ScreenListResponse {
        if allowFastRelay && transport.isRelayed && !isScreenRelay {
            return try await rpc.call(RemoteMethod.screenList, ["wantScreenRelay": true], as: ScreenListResponse.self)
        }
        return try await rpc.call(RemoteMethod.screenList, RPCConnection.Empty(), as: ScreenListResponse.self)
    }

    /// Enqueue before leaving the caller's actor. Dismissing a preview
    /// during startup must put its stop after this request on the wire.
    func screenStart(_ req: ScreenStartRequest = ScreenStartRequest(),
                     isolation: isolated (any Actor)? = #isolation) async throws -> ScreenStartResponse {
        try requireScreenTransport()
        let reply = rpc.send(RemoteMethod.screenStart, req, timeout: isScreenRelay && req.fitWidth == nil ? 8 : 30)
        return try rpc.decode(await reply.line, RemoteMethod.screenStart, as: ScreenStartResponse.self)
    }

    /// Leave the shared connection in place for the conversation.
    func postScreenStop() {
        guard canStreamScreen else { return }
        rpc.sendNoReply(RemoteMethod.screenStop, RPCConnection.Empty())
    }

    enum WindowScope: String, Encodable, Sendable { case capture = "", apps, switcher }

    /// Front to back. The dock asks only for app names and icons.
    func screenWindows(thumbnails: Bool = false, scope: WindowScope = .capture) async throws -> [ScreenWindow] {
        try requireScreenTransport()
        struct Answer: Decodable { var windows: [ScreenWindow] }
        struct Request: Encodable { var thumbnails: Bool; var scope: WindowScope }
        let req = Request(thumbnails: thumbnails && scope != .apps, scope: scope)
        return try await rpc.call(RemoteMethod.screenWindows, req, as: Answer.self).windows
    }

    /// Nil selects the foremost window of the previous app on this display.
    func focusScreenWindow(_ id: UInt32?, isolation: isolated (any Actor)? = #isolation) async throws {
        try requireScreenTransport()
        struct Request: Encodable { var windowId: UInt32?; var previous: Bool }
        let reply = rpc.send(RemoteMethod.screenFocus, Request(windowId: id, previous: id == nil), timeout: 8)
        _ = try rpc.decode(await reply.line, RemoteMethod.screenFocus, as: OKResponse.self)
    }

    func screenStop() async throws {
        try requireScreenTransport()
        _ = try await rpc.call(RemoteMethod.screenStop, RPCConnection.Empty(), as: OKResponse.self)
    }

    func screenKeyframe() async throws {
        try requireScreenTransport()
        _ = try await rpc.call(RemoteMethod.screenKeyframe, RPCConnection.Empty(), as: OKResponse.self)
    }

    func screenInput(_ req: ScreenInputRequest) async throws {
        try requireScreenTransport()
        _ = try await rpc.call(RemoteMethod.screenInput, req, as: OKResponse.self)
    }
}

private struct OKResponse: Codable { var ok: Bool? }
