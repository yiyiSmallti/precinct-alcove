import CryptoKit
import Foundation

/// A conversation as the phone last had it.
public struct SavedConversation: Codable, Sendable {
    /// The computer it is of. One with another key is another computer.
    public let publicKey: Data
    public let savedAt: Date
    public let workspace, session: String
    public let snapshot: TranscriptSnapshot
    /// Where the snapshot's entries begin in the conversation.
    public let start: Int
    /// The computer's name for exactly these entries; nil when the copy is
    /// shorter than, or made otherwise than from, its answer.
    public let etag: String?

    public init(publicKey: Data, savedAt: Date, workspace: String, session: String, snapshot: TranscriptSnapshot, start: Int, etag: String?) {
        self.publicKey = publicKey
        self.savedAt = savedAt
        self.workspace = workspace
        self.session = session
        self.snapshot = snapshot
        self.start = start
        self.etag = etag
    }
}

/// The latest conversations opened, to read while their computer cannot be
/// reached: a folder per computer, protected while the phone is locked and
/// left out of backups. Bounded; the ones saved longest ago go first. Calls
/// take effect in the order made.
public final class ConversationCache: @unchecked Sendable {
    public struct Limits: Sendable {
        public var conversations = 40, entries = 120, field = 32 << 10, conversation = 512 << 10, total = 10 << 20
        public init() {}
    }

    private let folder: URL
    private let limits: Limits
    private let q = DispatchQueue(label: "alcove.conversation-cache", qos: .utility)

    public init(folder: URL, limits: Limits = Limits()) {
        self.folder = folder
        self.limits = limits
    }

    private func name(_ id: String) -> String {
        SHA256.hash(data: Data(id.utf8)).map { String(format: "%02x", $0) }.joined()
    }

    private func home(_ desktop: String) -> URL { folder.appendingPathComponent(name(desktop), isDirectory: true) }
    private func file(_ desktop: String, _ session: String) -> URL { home(desktop).appendingPathComponent(name(session) + ".chat") }

    private func contents(_ dir: URL) -> [URL] {
        (try? FileManager.default.contentsOfDirectory(at: dir, includingPropertiesForKeys: [.contentModificationDateKey, .fileSizeKey])) ?? []
    }

    /// nil when there is none, when it cannot be read now (the phone is
    /// locked), or when it is of another key: that is deleted.
    public func load(_ desktop: TrustedDesktop, workspace: String, session: String) -> SavedConversation? {
        q.sync {
            let file = file(desktop.id, session)
            guard !desktop.publicKey.isEmpty, let data = try? Data(contentsOf: file) else { return nil }
            guard let saved = try? PropertyListDecoder().decode(SavedConversation.self, from: data),
                  saved.publicKey == desktop.publicKey, saved.workspace == workspace, saved.session == session else {
                try? FileManager.default.removeItem(at: file)
                return nil
            }
            return saved
        }
    }

    public func save(_ conversation: SavedConversation, of desktop: TrustedDesktop) {
        guard !desktop.isDemo, !desktop.publicKey.isEmpty, conversation.publicKey == desktop.publicKey,
              conversation.snapshot.entries?.isEmpty == false else { return }
        q.async { [self] in
            do {
                guard let data = try bounded(conversation) else { return }
                try FileManager.default.createDirectory(at: home(desktop.id), withIntermediateDirectories: true)
                #if os(iOS)
                var dir = folder
                var flags = URLResourceValues()
                flags.isExcludedFromBackup = true
                try dir.setResourceValues(flags)
                #endif
                try data.write(to: file(desktop.id, conversation.session), options: [.atomic, .completeFileProtection])
                trim()
            } catch {} // Missing it only means not reading it offline.
        }
    }

    /// The conversation within the limits: long fields cut, oldest entries
    /// dropped. nil when not even one entry fits.
    private func bounded(_ c: SavedConversation) throws -> Data? {
        var whole = true
        func cut(_ s: String?) -> String? {
            guard let s, s.utf8.count > limits.field else { return s }
            whole = false
            // Decoding again drops a character cut in half.
            return String(decoding: s.utf8.prefix(limits.field), as: UTF8.self) + "…"
        }
        var entries = (c.snapshot.entries ?? []).map { e in
            var e = e
            e.text = cut(e.text); e.args = cut(e.args); e.result = cut(e.result); e.agentResult = cut(e.agentResult)
            return e
        }
        let all = entries.count
        entries = Array(entries.suffix(limits.entries))
        let encoder = PropertyListEncoder()
        encoder.outputFormat = .binary
        while !entries.isEmpty {
            var snapshot = c.snapshot
            snapshot.entries = entries
            let data = try encoder.encode(SavedConversation(
                publicKey: c.publicKey, savedAt: c.savedAt, workspace: c.workspace, session: c.session, snapshot: snapshot,
                start: c.start + all - entries.count, etag: whole && entries.count == all ? c.etag : nil))
            if data.count <= limits.conversation { return data }
            entries = Array(entries.suffix(entries.count / 2))
        }
        return nil
    }

    private func trim() {
        var kept = 0, bytes = 0
        let files = contents(folder).flatMap(contents).map { f -> (URL, Date, Int) in
            let v = try? f.resourceValues(forKeys: [.contentModificationDateKey, .fileSizeKey])
            return (f, v?.contentModificationDate ?? .distantPast, v?.fileSize ?? 0)
        }
        for (f, _, size) in files.sorted(by: { $0.1 > $1.1 }) {
            kept += 1
            bytes += size
            if kept > limits.conversations || bytes > limits.total { try? FileManager.default.removeItem(at: f) }
        }
    }

    public func forget(_ desktop: String) {
        q.sync { try? FileManager.default.removeItem(at: home(desktop)) }
    }

    /// Deletes the copies of conversations the computer no longer has.
    public func keep(only sessions: [String], of desktop: String) {
        q.async { [self] in
            let known = Set(sessions.map { file(desktop, $0).lastPathComponent })
            for f in contents(home(desktop)) where !known.contains(f.lastPathComponent) { try? FileManager.default.removeItem(at: f) }
        }
    }

    /// Deletes what is left of computers no longer paired.
    public func keep(onlyDesktops ids: [String]) {
        q.async { [self] in
            let known = Set(ids.map(name))
            for d in contents(folder) where !known.contains(d.lastPathComponent) { try? FileManager.default.removeItem(at: d) }
        }
    }

    public func removeAll() {
        q.sync { try? FileManager.default.removeItem(at: folder) }
    }
}
