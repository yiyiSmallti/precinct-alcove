import Foundation

/// The manifest is the commit point. Keep unchanged records (and their attachments)
/// in place so typing in one chat never rewrites the rest of the outbox.
public actor MailArchive {
    private struct Index: Codable {
        var messages: [UUID] = []
        var drafts: [ChatAddress: UUID] = [:]
    }

    private let url: URL
    private var index = Index()
    private var previous = MessageOutbox()
    private var loaded = false
    private var revision = 0

    public init(url: URL) { self.url = url }

    private func record(_ id: UUID) -> URL {
        url.deletingLastPathComponent().appendingPathComponent(id.uuidString + ".mail")
    }

    public func load() throws -> MessageOutbox {
        if loaded { return previous }
        let decoder = PropertyListDecoder()
        if FileManager.default.fileExists(atPath: url.path) {
            let data = try Data(contentsOf: url)
            if let manifest = try? decoder.decode(Index.self, from: data) {
                let messages = try manifest.messages.map { try decoder.decode(OutgoingMessage.self, from: Data(contentsOf: record($0))) }
                let drafts = try manifest.drafts.mapValues { try decoder.decode(ChatDraft.self, from: Data(contentsOf: record($0))) }
                previous = MessageOutbox(restoring: messages, drafts: drafts)
                index = manifest
            } else {
                previous = try MessageOutbox.restore(from: data)
            }
        }
        loaded = true
        return previous
    }

    public func write(_ store: MessageOutbox, revision next: Int) throws {
        guard loaded else { throw CocoaError(.fileReadUnknown) }
        guard next > revision else { return }
        var folder = url.deletingLastPathComponent()
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        #if os(iOS)
        var flags = URLResourceValues()
        flags.isExcludedFromBackup = true
        try folder.setResourceValues(flags)
        #endif
        let encoder = PropertyListEncoder()
        func save<T: Encodable>(_ value: T, to file: URL) throws {
            try encoder.encode(value).write(to: file, options: [.atomic, .completeFileProtection])
        }
        var manifest = Index()
        let ids = Set(index.messages)
        for item in store.queue {
            // A restored message is always paused, so retry state is memory-only.
            if !ids.contains(item.id) { try save(item, to: record(item.id)) }
            manifest.messages.append(item.id)
        }
        for (address, draft) in store.drafts {
            if let id = index.drafts[address], previous.drafts[address] == draft {
                manifest.drafts[address] = id
            } else {
                let id = UUID()
                try save(draft, to: record(id))
                manifest.drafts[address] = id
            }
        }
        try save(manifest, to: url)
        index = manifest
        previous = store
        revision = next
        // Includes orphan records left by a failed or interrupted write.
        let live = Set(manifest.messages + Array(manifest.drafts.values))
        for file in (try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)) ?? [] {
            if file.pathExtension == "mail", let id = UUID(uuidString: file.deletingPathExtension().lastPathComponent),
               !live.contains(id) { try? FileManager.default.removeItem(at: file) }
        }
    }
}
