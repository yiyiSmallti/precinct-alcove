import CryptoKit
import Foundation

/// A computer's names and rights, for a notification that carries only ids.
public struct AlertNames: Codable, Equatable, Sendable {
    public struct Session: Codable, Equatable, Sendable {
        public var title: String
        /// It takes no reply from a notification (a terminal program, or a
        /// conversation another device runs).
        public var closed: Bool?
        public init(title: String, closed: Bool = false) {
            self.title = title
            self.closed = closed ? true : nil
        }
    }

    public var name: String
    public var readOnly: Bool
    public var sessions: [String: Session]
    public var bots: [String: String]

    public init(name: String, readOnly: Bool = false, sessions: [String: Session] = [:], bots: [String: String] = [:]) {
        self.name = name
        self.readOnly = readOnly
        self.sessions = sessions
        self.bots = bots
    }
}

/// What waits on the user, for the badge and the widget.
public struct AlertCount: Codable, Equatable, Sendable {
    /// Approvals and questions, as pushes count them.
    public var requests: Int
    /// The rest the app counts too (panel tasks, terminals).
    public var other: Int
    public var at: Date
    public var total: Int { requests + other }
    public init(requests: Int, other: Int, at: Date) {
        self.requests = requests
        self.other = other
        self.at = at
    }
}

/// The names and counts the app shares with its extensions, in their App
/// Group. The notification extension reads it with the phone locked, so it
/// is readable from the first unlock on; it holds computer names and titles,
/// nothing of a conversation. One file per computer and kind, each replaced
/// whole, so the app and the extension need no lock.
public struct AlertStore: Sendable {
    public static let group = "group.com.precinct.alcove.mobile"
    public static let widget = "AlcoveWaiting"

    private let folder: URL

    public init(folder: URL) { self.folder = folder }

    /// nil when the app was signed without the App Group.
    public static var shared: AlertStore? {
        #if os(iOS)
        FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: group).map { AlertStore(folder: $0.appendingPathComponent("Alerts", isDirectory: true)) }
        #else
        nil
        #endif
    }

    private func file(_ desktop: String, _ kind: String) -> URL {
        let name = SHA256.hash(data: Data(desktop.utf8)).map { String(format: "%02x", $0) }.joined()
        return folder.appendingPathComponent(name + "." + kind)
    }

    private func read<T: Decodable>(_ type: T.Type, _ url: URL) -> T? {
        (try? Data(contentsOf: url)).flatMap { try? JSONDecoder().decode(type, from: $0) }
    }

    private func write<T: Encodable>(_ value: T, _ url: URL) {
        do {
            try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
            var options: Data.WritingOptions = .atomic
            #if os(iOS)
            var dir = folder
            var flags = URLResourceValues()
            flags.isExcludedFromBackup = true
            try dir.setResourceValues(flags)
            options.insert(.completeFileProtectionUntilFirstUserAuthentication)
            #endif
            try JSONEncoder().encode(value).write(to: url, options: options)
        } catch {} // Without it notifications keep their plain title.
    }

    public func names(_ desktop: String) -> AlertNames? { read(AlertNames.self, file(desktop, "names")) }
    public func save(_ names: AlertNames, of desktop: String) { write(names, file(desktop, "names")) }

    public func count(_ desktop: String) -> AlertCount? { read(AlertCount.self, file(desktop, "count")) }
    public func save(_ count: AlertCount, of desktop: String) { write(count, file(desktop, "count")) }

    /// A push said how many approvals and questions wait on its computer.
    public func pushed(_ target: AlertTarget, at now: Date = Date()) {
        guard let n = target.waiting else { return }
        save(AlertCount(requests: n, other: count(target.desktop)?.other ?? 0, at: now), of: target.desktop)
    }

    private var files: [URL] { (try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)) ?? [] }

    /// Over every computer; at is when the oldest of the counts came.
    public var waiting: AlertCount? {
        let all = files.filter { $0.pathExtension == "count" }.compactMap { read(AlertCount.self, $0) }
        guard let first = all.first else { return nil }
        return all.dropFirst().reduce(first) {
            AlertCount(requests: $0.requests + $1.requests, other: $0.other + $1.other, at: min($0.at, $1.at))
        }
    }

    public func forget(_ desktop: String) {
        for kind in ["names", "count"] { try? FileManager.default.removeItem(at: file(desktop, kind)) }
    }

    /// Deletes what is left of computers no longer paired.
    public func keep(only desktops: [String]) {
        let known = Set(desktops.flatMap { [file($0, "names").lastPathComponent, file($0, "count").lastPathComponent] })
        for f in files where !known.contains(f.lastPathComponent) { try? FileManager.default.removeItem(at: f) }
    }

    // MARK: what a notification shows

    /// The computer and, where known, the conversation; nil keeps the title.
    public func title(_ t: AlertTarget) -> String? {
        guard let names = names(t.desktop), !names.name.isEmpty else { return nil }
        let what = t.session.flatMap { names.sessions[$0]?.title } ?? t.bot.flatMap { names.bots[$0] } ?? ""
        return what.isEmpty ? names.name : names.name + " · " + what
    }

    /// The buttons it gets: none that this phone may not use or that lack
    /// what they act on.
    public func category(_ t: AlertTarget) -> String {
        let names = names(t.desktop)
        if names?.readOnly == true { return AlertAction.plain }
        switch t.kind {
        case .approval where t.request == nil: return AlertAction.plain
        case .done, .failed:
            guard let s = t.session, t.workspace != nil, names?.sessions[s]?.closed != true else { return AlertAction.plain }
        default: break
        }
        return AlertAction.category(t.kind)
    }
}
