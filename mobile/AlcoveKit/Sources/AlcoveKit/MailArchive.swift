import Foundation

/// The manifest is the commit point. Keep unchanged records (and their attachments)
/// in place so typing in one chat never rewrites the rest of the outbox.
public actor MailArchive {
    private struct Index: Codable {
        var messages: [UUID] = []
        var drafts: [ChatAddress: UUID] = [:]
        /// How far each message got. Kept here: the records, with their
        /// attachments, are written once.
        var attempts: [UUID: SendAttempt]?
    }

    private let url: URL
    private var index = Index()
    private var previous = MessageOutbox()
    private var loaded = false
    private var revision = 0
    /// Some records could not be read; the files are kept in the Damaged folder.
    public private(set) var damaged = false

    public init(url: URL) { self.url = url }

    private func record(_ id: UUID) -> URL {
        url.deletingLastPathComponent().appendingPathComponent(id.uuidString + ".mail")
    }

    private var quarantine: URL { url.deletingLastPathComponent().appendingPathComponent("Damaged", isDirectory: true) }

    private func files(in folder: URL) -> [URL] {
        (try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: [.contentModificationDateKey])) ?? []
    }

    /// nil when there is no such file. Any other failure is thrown: iOS
    /// refuses protected files while the phone is locked, and those must
    /// not be taken for damaged ones.
    private func read(_ file: URL) throws -> Data? {
        do { return try Data(contentsOf: file) } catch CocoaError.fileReadNoSuchFile { return nil }
    }

    private func setAside(_ file: URL, copy: Bool = false) throws {
        try FileManager.default.createDirectory(at: quarantine, withIntermediateDirectories: true)
        let kept = quarantine.appendingPathComponent(UUID().uuidString + "-" + file.lastPathComponent)
        if copy { try FileManager.default.copyItem(at: file, to: kept) }
        else { try FileManager.default.moveItem(at: file, to: kept) }
        damaged = true
    }

    private func restore<T: Decodable>(_ type: T.Type, _ id: UUID) throws -> T? {
        guard let data = try read(record(id)) else { damaged = true; return nil }
        if let value = try? PropertyListDecoder().decode(type, from: data) { return value }
        try setAside(record(id))
        return nil
    }

    /// Reads what can be read. A damaged record is set aside, and costs
    /// neither the other records nor sending. Throws only when the files
    /// cannot be reached now; nothing is changed then, and load can be
    /// called again.
    public func load() throws -> MessageOutbox {
        if loaded { return previous }
        damaged = !files(in: quarantine).isEmpty
        var messages: [OutgoingMessage] = []
        var drafts: [ChatAddress: ChatDraft] = [:]
        var kept = Index()
        if let data = try read(url) {
            if let manifest = try? PropertyListDecoder().decode(Index.self, from: data) {
                for id in manifest.messages {
                    guard var message = try restore(OutgoingMessage.self, id) else { continue }
                    message.attempt = manifest.attempts?[id]
                    messages.append(message)
                    kept.messages.append(id)
                    kept.attempts = kept.attempts ?? [:]
                    kept.attempts?[id] = message.attempt
                }
                for (address, id) in manifest.drafts {
                    guard let draft = try restore(ChatDraft.self, id) else { continue }
                    drafts[address] = draft
                    kept.drafts[address] = id
                }
                if kept.messages != manifest.messages || kept.drafts != manifest.drafts { try store(kept, to: url) }
                previous = MessageOutbox(restoring: messages, drafts: drafts)
                index = kept
            } else if let old = try? MessageOutbox.restore(from: data) {
                previous = old
            } else {
                // Without the manifest a message still says where it goes;
                // a draft does not.
                func modified(_ file: URL) -> Date {
                    (try? file.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
                }
                let records = files(in: url.deletingLastPathComponent()).filter { $0.pathExtension == "mail" }
                for file in records.sorted(by: { modified($0) < modified($1) }) {
                    guard let data = try read(file) else { continue }
                    if var message = try? PropertyListDecoder().decode(OutgoingMessage.self, from: data), record(message.id).lastPathComponent == file.lastPathComponent {
                        message.attempt = nil // The manifest knew.
                        messages.append(message)
                        kept.messages.append(message.id)
                    } else { try setAside(file) }
                }
                // Replaced in one step: without a manifest the records
                // would pass for leftovers at the next write.
                try setAside(url, copy: true)
                try store(kept, to: url)
                previous = MessageOutbox(restoring: messages, drafts: [:])
                index = kept
            }
        }
        loaded = true
        return previous
    }

    public func discardDamaged() throws {
        if FileManager.default.fileExists(atPath: quarantine.path) { try FileManager.default.removeItem(at: quarantine) }
        damaged = false
    }

    private func store<T: Encodable>(_ value: T, to file: URL) throws {
        try PropertyListEncoder().encode(value).write(to: file, options: [.atomic, .completeFileProtection])
    }

    public func write(_ box: MessageOutbox, revision next: Int) throws {
        guard loaded else { throw CocoaError(.fileReadUnknown) }
        guard next > revision else { return }
        var folder = url.deletingLastPathComponent()
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        #if os(iOS)
        var flags = URLResourceValues()
        flags.isExcludedFromBackup = true
        try folder.setResourceValues(flags)
        #endif
        var manifest = Index()
        let ids = Set(index.messages)
        for item in box.queue {
            // A restored message is always paused; how far it got is in the manifest.
            if !ids.contains(item.id) { try store(item, to: record(item.id)) }
            manifest.messages.append(item.id)
            if let attempt = item.attempt { manifest.attempts = (manifest.attempts ?? [:]).merging([item.id: attempt]) { $1 } }
        }
        for (address, draft) in box.drafts {
            if let id = index.drafts[address], previous.drafts[address] == draft {
                manifest.drafts[address] = id
            } else {
                let id = UUID()
                try store(draft, to: record(id))
                manifest.drafts[address] = id
            }
        }
        try store(manifest, to: url)
        index = manifest
        previous = box
        revision = next
        // Includes orphan records left by a failed or interrupted write.
        let live = Set(manifest.messages + Array(manifest.drafts.values))
        for file in files(in: folder) {
            if file.pathExtension == "mail", let id = UUID(uuidString: file.deletingPathExtension().lastPathComponent),
               !live.contains(id) { try? FileManager.default.removeItem(at: file) }
        }
    }
}
