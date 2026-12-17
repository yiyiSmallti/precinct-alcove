import Foundation

public struct ChatFile: Codable, Equatable, Sendable {
    public let name: String
    public let data: Data
    public init(name: String, data: Data) {
        self.name = name
        self.data = data
    }
}

public struct ChatAddress: Codable, Hashable, Sendable {
    public let desktop, workspace: String
    public let session, runtime, permission: String?
    public init(desktop: String, workspace: String, session: String?, runtime: String? = nil, permission: String? = nil) {
        self.desktop = desktop
        self.workspace = workspace
        self.session = session
        self.runtime = runtime
        self.permission = permission
    }
}

public struct ChatDraft: Codable, Equatable, Sendable {
    public var text: String
    public var files: [ChatFile]
    public init(_ text: String = "", files: [ChatFile] = []) {
        self.text = text
        self.files = files
    }

    public mutating func add(_ file: ChatFile) throws {
        guard files.count < 10, files.reduce(file.data.count, { $0 + $1.data.count }) <= 8 << 20,
              !file.name.isEmpty, !file.name.hasPrefix("."), file.name.utf8.count <= 200,
              file.name.rangeOfCharacter(from: CharacterSet(charactersIn: "/\\:\n\r\0")) == nil
        else { throw AlcoveError.refused(String(localized: "附件名称无效或超过 10 个、合计 8 MB 的限制")) }
        files.append(file)
    }
}

public struct OutgoingMessage: Identifiable, Codable, Equatable, Sendable {
    public let id: UUID
    public let address: ChatAddress
    public let draft: ChatDraft
    public var paused: Bool
}

/// A failed or interrupted send may already have arrived. Never replay it
/// without a tap, and hold later messages to that conversation behind it.
public struct MessageOutbox: Codable, Sendable {
    public private(set) var queue: [OutgoingMessage] = []
    public private(set) var drafts: [ChatAddress: ChatDraft] = [:]
    public init() {}

    public mutating func save(_ draft: ChatDraft, at address: ChatAddress) {
        drafts[address] = draft == ChatDraft() ? nil : draft
    }

    public mutating func enqueue(_ draft: ChatDraft, at address: ChatAddress) {
        queue.append(OutgoingMessage(id: UUID(), address: address, draft: draft, paused: false))
        drafts[address] = nil
    }

    public func next(for desktop: String) -> OutgoingMessage? {
        var seen = Set<ChatAddress>()
        return queue.first { item in
            item.address.desktop == desktop && seen.insert(item.address).inserted && !item.paused
        }
    }

    public mutating func pause(_ id: UUID, _ paused: Bool) {
        if let index = queue.firstIndex(where: { $0.id == id }) { queue[index].paused = paused }
    }

    public mutating func remove(_ id: UUID) { queue.removeAll { $0.id == id } }

    public mutating func forget(_ desktop: String) {
        queue.removeAll { $0.address.desktop == desktop }
        drafts = drafts.filter { $0.key.desktop != desktop }
    }

    public static func restore(from data: Data) throws -> Self {
        var store = try PropertyListDecoder().decode(Self.self, from: data)
        for i in store.queue.indices { store.queue[i].paused = true }
        return store
    }
}

public extension RemoteSession {
    func deliver(_ draft: ChatDraft, to address: ChatAddress, queued: Bool) async throws -> TaskSendResponse {
        struct Params: Encodable {
            var workspaceId: String
            var sessionId, runtimeKind, permission, mode: String?
            var text: String
            var attachments: [ChatFile]
        }
        let request = Params(workspaceId: address.workspace, sessionId: address.session, runtimeKind: address.runtime,
                             permission: address.permission, mode: queued ? "queue" : nil,
                             text: draft.text, attachments: draft.files)
        // An older host must fail explicitly instead of sending just the text.
        return try await rpc.call(draft.files.isEmpty ? RemoteMethod.taskSend : "remote.task.sendFiles",
                                  request, as: TaskSendResponse.self, timeout: 120)
    }
}
