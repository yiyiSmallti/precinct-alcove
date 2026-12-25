import Foundation

/// What a push is about: opaque ids only, which the phone turns into names
/// itself (services/push/README.md).
public struct AlertTarget: Codable, Hashable, Sendable {
    public enum Kind: String, Codable, Sendable {
        case approval, question, done, failed, progress, other
    }

    public var desktop: String
    public var workspace, session, request, bot: String?
    public var kind: Kind
    /// The computer's approvals and questions waiting; nil when unknown.
    public var waiting: Int?

    public init(desktop: String, workspace: String? = nil, session: String? = nil, request: String? = nil,
                bot: String? = nil, kind: Kind = .other, waiting: Int? = nil) {
        self.desktop = desktop
        self.workspace = workspace
        self.session = session
        self.request = request
        self.bot = bot
        self.kind = kind
        self.waiting = waiting
    }

    static let key = "alcove"

    /// nil for a push without data (an older computer or service).
    public init?(userInfo: [AnyHashable: Any]) {
        guard let d = userInfo[Self.key] as? [String: Any] else { return nil }
        func id(_ k: String) -> String? {
            guard let s = d[k] as? String, !s.isEmpty, s.utf8.count <= 200,
                  s.unicodeScalars.allSatisfy({ $0.value > 0x20 && $0.value != 0x7F }) else { return nil }
            return s
        }
        guard let desktop = id("d") else { return nil }
        self.init(desktop: desktop, workspace: id("w"), session: id("s"), request: id("r"), bot: id("b"),
                  kind: (d["k"] as? String).flatMap(Kind.init) ?? .other,
                  // An empty value is left out: no count means none waits.
                  waiting: min(max((d["n"] as? NSNumber)?.intValue ?? 0, 0), 999))
    }

    /// For a notification of the phone's own about the same thing.
    public var userInfo: [String: Any] {
        var d: [String: Any] = ["d": desktop, "k": kind.rawValue]
        for (k, v) in [("w", workspace), ("s", session), ("r", request), ("b", bot)] { if let v { d[k] = v } }
        if let waiting { d["n"] = waiting }
        return [Self.key: d]
    }
}

/// The notification categories, and with them the buttons, the app registers.
public enum AlertAction {
    public static let reject = "ALCOVE_REJECT"
    public static let view = "ALCOVE_VIEW"
    public static let reply = "ALCOVE_REPLY"
    /// Without buttons.
    public static let plain = "ALCOVE_OTHER"

    public static func category(_ kind: AlertTarget.Kind) -> String { "ALCOVE_" + kind.rawValue.uppercased() }
}
