import Foundation

/// What this phone remembers about itself, in UserDefaults. Every value
/// missing or unknown is the default, which is how the app behaved before
/// the setting existed.
public enum PhoneSetting {
    public static let appearance = "settings.appearance"
    public static let chatSize = "chat.size"
    public static let chatSpacing = "chat.spacing"
    public static let chatCodeSize = "chat.codeSize"
    public static let sessionView = "chat.sessionView"
    public static let returnKey = "chat.returnKey"
    public static let mutedAlerts = "alerts.muted"
    public static let quietInApp = "alerts.quietInApp"
    public static let voiceLanguage = "voice.language"
    public static let voiceGesture = "voice.gesture"
    public static let voiceSilence = "voice.silence"
    public static let voiceEngine = "voice.engine"
    public static let terminalSize = "terminal.points"
    public static let terminalFont = "terminal.font"
    public static let terminalCursor = "terminal.cursor"
    public static let terminalKeys = "terminal.keys"
    public static let links = "links.open"
    /// Conversations are not kept for reading offline; off (they are) by default.
    public static let noOfflineChats = "chat.noOfflineCopies"
}

public enum Appearance: String, CaseIterable, Sendable {
    case system, light, dark
}

public enum ChatText {
    public static let sizes = 13.0...24.0
    public static let defaultSize = 17.0
    public static let codeSizes = 10.0...20.0
    public static let defaultCodeSize = 13.0

    public enum Spacing: String, CaseIterable, Sendable {
        case compact, standard, relaxed
        /// Between the lines of a paragraph.
        public var line: Double {
            switch self {
            case .compact: return 2
            case .standard: return 5
            case .relaxed: return 9
            }
        }
        /// Between paragraphs, lists and code.
        public var block: Double {
            switch self {
            case .compact: return 8
            case .standard: return 12
            case .relaxed: return 18
            }
        }
    }
}

/// What a terminal agent's conversation opens on.
public enum SessionView: String, CaseIterable, Sendable {
    case chat, terminal
}

/// What the keyboard's return key does in a message.
public enum ReturnKey: String, CaseIterable, Sendable {
    case newline, send

    /// Whether going from old to new is return being pressed: one line
    /// break typed and nothing else changed. A paste is not.
    public static func pressed(_ old: String, _ new: String) -> Bool {
        let a = Array(old), b = Array(new)
        guard b.count == a.count + 1 else { return false }
        let same = zip(a, b).prefix { $0 == $1 }.count
        // In a run of line breaks the first that differs is not the typed
        // one, but dropping either gives the same text.
        return b[same] == "\n" && Array(b[(same + 1)...]) == Array(a[same...])
    }
}

public enum LinkTarget: String, CaseIterable, Sendable {
    case system, inApp, ask

    /// Only web pages open in the app; everything else is the system's.
    public static func isWeb(_ url: URL) -> Bool {
        ["http", "https"].contains(url.scheme?.lowercased() ?? "") && url.host?.isEmpty == false
    }
}

// MARK: - Alerts

/// The kinds of alert the phone can turn off, by the names the computer
/// knows them (internal/app/push.go).
public enum AlertCategory: String, CaseIterable, Sendable {
    case needsYou, done, failed, progress, other

    /// The categories turned off, as UserDefaults keeps them.
    public static func muted(_ defaults: UserDefaults = .standard) -> Set<AlertCategory> {
        Set((defaults.stringArray(forKey: PhoneSetting.mutedAlerts) ?? []).compactMap(AlertCategory.init))
    }

    public static func mute(_ off: Set<AlertCategory>, _ defaults: UserDefaults = .standard) {
        defaults.set(allCases.filter(off.contains).map(\.rawValue), forKey: PhoneSetting.mutedAlerts)
    }
}

public extension TaskAlert {
    /// An older computer sends no kind, and its alerts are .other.
    var category: AlertCategory {
        switch kind {
        case "approval", "question": return .needsYou
        case "done": return .done
        case "failed", "stopped": return .failed
        case "started", "followUp": return .progress
        default: return needsUser == true ? .needsYou : .other
        }
    }
}

public extension TaskAlert {
    /// What the alert is about, when it says.
    func target(on desktop: String?) -> AlertTarget? {
        guard let desktop, session != nil || workspace != nil || bot != nil || request != nil else { return nil }
        let what: AlertTarget.Kind
        switch category {
        case .needsYou: what = kind == "question" ? .question : .approval
        case .done: what = .done
        case .failed: what = .failed
        case .progress: what = .progress
        case .other: what = .other
        }
        return AlertTarget(desktop: desktop, workspace: workspace, session: session, request: request, bot: bot, kind: what)
    }
}

/// Which alerts show while the app is open. The computer in front sends its
/// alerts over the link and may push the same ones; each shows once.
public struct ForegroundAlerts: Sendable {
    private var shown: [(message: String, about: AlertTarget?, at: Date)] = []
    public init() {}

    /// Whether an alert from the link is shown in the app.
    public mutating func show(_ alert: TaskAlert, muted: Set<AlertCategory>, quiet: Bool, at now: Date = Date()) -> Bool {
        shown.removeAll { now.timeIntervalSince($0.at) > 30 }
        shown.append((alert.message, alert.target(on: ""), now))
        return !quiet && !muted.contains(alert.category)
    }

    /// Whether a push that arrived with the app open is shown: not when the
    /// link already brought it. A push may word it without names, so what it
    /// is about counts too.
    public mutating func showPush(_ message: String, about target: AlertTarget? = nil, quiet: Bool, at now: Date = Date()) -> Bool {
        shown.removeAll { now.timeIntervalSince($0.at) > 30 }
        var about = target
        about?.desktop = ""
        about?.waiting = nil
        if let i = shown.firstIndex(where: { $0.message == message || about != nil && $0.about == about }) {
            shown.remove(at: i)
            return false
        }
        return !quiet
    }
}

// MARK: - Voice

public enum VoiceGesture: String, CaseIterable, Sendable {
    case tap, hold
}

public enum VoiceEngine: String, CaseIterable, Sendable {
    case phone, computer
}

/// Seconds without speech after which listening ends; 0 is never.
public enum VoiceSilence {
    public static let choices = [0, 2, 3, 5]
}

/// Ends listening after a silence. Speech is a new word while the phone
/// recognizes, for noise is loud too; before the first word, and for a
/// recording made for the computer, it is the level.
public struct SilenceGate: Sendable {
    private let limit: TimeInterval
    private var last: Date
    private var words = ""

    public init(seconds: Int, at now: Date) {
        limit = TimeInterval(seconds)
        last = now
    }

    /// level is the loudness (RMS) of what was just recorded, 0 to 1.
    public mutating func heard(level: Float, at now: Date) {
        if words.isEmpty, level > 0.015 { last = now }
    }

    public mutating func heard(words new: String, at now: Date) {
        if new != words { words = new; last = now }
    }

    public func expired(at now: Date) -> Bool { limit > 0 && now.timeIntervalSince(last) >= limit }
}

/// Whether the computer can recognize the phone's recordings.
public struct VoiceStatus: Decodable, Sendable, Equatable {
    public var ready: Bool
    /// The computer sends recordings to an online service of its user's.
    public var cloud: Bool?
    public var reason: String?
}

public extension RemoteSession {
    /// nil when the computer is too old to recognize recordings.
    func voiceStatus() async throws -> VoiceStatus? {
        do {
            return try await rpc.call("remote.voice.status", RPCConnection.Empty(), as: VoiceStatus.self)
        } catch AlcoveError.rpc(let code, _) where code == -32601 {
            return nil
        }
    }

    /// The words in audio: mono 16 kHz PCM, 16-bit little endian, at most
    /// four minutes.
    func transcribe(_ audio: Data, workspace: String) async throws -> String {
        struct Params: Encodable { let workspaceId: String; let audio: Data }
        struct Reply: Decodable { let text: String }
        return try await rpc.call("remote.voice.transcribe", Params(workspaceId: workspace, audio: audio),
                                  as: Reply.self, timeout: 120).text
    }
}
