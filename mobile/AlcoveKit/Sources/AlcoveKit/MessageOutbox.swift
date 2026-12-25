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
    // Absent only in legacy archives. Never infer the recipient of old mail from an ID.
    public let publicKey: Data?
    public let session, runtime, permission: String?
    public init(desktop: String, publicKey: Data, workspace: String, session: String?, runtime: String? = nil, permission: String? = nil) {
        self.desktop = desktop
        self.publicKey = publicKey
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

/// How far sending a message got.
public enum SendAttempt: String, Codable, Sendable {
    /// Not tried.
    case waiting
    /// Tried on a computer that sends a repeat (same messageId) only once,
    /// or on one that would send it again; whether it arrived is unknown.
    case once, plain
    /// The computer said no.
    case refused
}

public struct OutgoingMessage: Identifiable, Codable, Equatable, Sendable {
    public let id: UUID
    public let address: ChatAddress
    public let draft: ChatDraft
    public var paused: Bool
    public let permission: String?
    /// nil in messages of versions that sent no messageId.
    public var attempt: SendAttempt?

    public var destination: ChatAddress? {
        guard let key = address.publicKey, !key.isEmpty else { return nil }
        if address.session != nil { return address }
        guard let tier = permission ?? address.permission, Permission.tiers.contains(tier) else { return nil }
        return ChatAddress(desktop: address.desktop, publicKey: key, workspace: address.workspace,
                           session: nil, runtime: address.runtime, permission: tier)
    }
}

/// A failed or interrupted send may already have arrived. Never replay it
/// without a tap, unless the computer drops repeats (sendOnce), and hold
/// later messages to that conversation behind it.
public struct MessageOutbox: Codable, Sendable {
    public private(set) var queue: [OutgoingMessage] = []
    public private(set) var drafts: [ChatAddress: ChatDraft] = [:]
    public init() {}

    init(restoring messages: [OutgoingMessage], drafts: [ChatAddress: ChatDraft]) {
        queue = messages
        self.drafts = drafts
        for i in queue.indices { queue[i].paused = true }
    }

    public mutating func save(_ draft: ChatDraft, at address: ChatAddress) {
        drafts[address] = draft == ChatDraft() ? nil : draft
    }

    public func draft(for address: ChatAddress, switchingFrom old: ChatAddress?, current: ChatDraft) -> ChatDraft {
        if let saved = drafts[address] { return saved }
        guard let old else { return current }
        guard old.desktop == address.desktop, old.publicKey == address.publicKey,
              old.workspace == address.workspace, old.session == address.session else { return ChatDraft() }
        return current
    }

    /// What the composer holds once saved drafts can be read after all: both
    /// the saved draft and what was typed meanwhile.
    public func draft(for address: ChatAddress, adding typed: ChatDraft) -> ChatDraft {
        guard var saved = drafts[address], saved != typed else { return typed }
        saved.text = [saved.text, typed.text].filter { !$0.isEmpty }.joined(separator: "\n\n")
        for file in typed.files where !saved.files.contains(file) { try? saved.add(file) }
        return saved
    }

    public mutating func enqueue(_ draft: ChatDraft, at address: ChatAddress, defaultPermission: String,
                                 id: UUID = UUID(), attempt: SendAttempt = .waiting) {
        guard !queue.contains(where: { $0.id == id }) else { return }
        queue.append(OutgoingMessage(id: id, address: address, draft: draft, paused: false,
                                     permission: address.session == nil ? address.permission ?? defaultPermission : nil, attempt: attempt))
        drafts[address] = nil
    }

    /// The next message to send to desktop. sendOnce: it drops repeats, so
    /// a paused message whose attempt it would recognize goes by itself.
    public func next(for desktop: String, publicKey: Data, sendOnce: Bool = false) -> OutgoingMessage? {
        var seen = Set<ChatAddress>()
        return queue.first { item in
            item.address.desktop == desktop && item.address.publicKey == publicKey &&
                seen.insert(item.address).inserted && item.destination != nil &&
                (!item.paused || sendOnce && (item.attempt == .waiting || item.attempt == .once))
        }
    }

    public mutating func pause(_ id: UUID, _ paused: Bool) {
        if let index = queue.firstIndex(where: { $0.id == id }) { queue[index].paused = paused }
    }

    /// A send is about to start.
    public mutating func sending(_ id: UUID, once: Bool) {
        guard let i = queue.firstIndex(where: { $0.id == id }) else { return }
        // Once sent where a repeat counts, its fate stays unknown.
        if queue[i].attempt != .plain || !once { queue[i].attempt = once ? .once : .plain }
    }

    /// The send failed: refused by the computer, or cut off with no answer.
    /// Only one cut off that cannot arrive twice stays ready to go again.
    public mutating func failed(_ id: UUID, refused: Bool) {
        guard let i = queue.firstIndex(where: { $0.id == id }) else { return }
        if refused { queue[i].attempt = .refused }
        queue[i].paused = queue[i].attempt != .once
    }

    /// Whether error means the computer answered no, rather than that the
    /// answer never came.
    public static func refused(_ error: Error) -> Bool {
        switch error as? AlcoveError {
        case .rpc, .refused, .rejected, .protocolError, .invalidInvite: return true
        default: return false
        }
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
    func deliver(_ draft: ChatDraft, to address: ChatAddress, queued: Bool, messageID: UUID = UUID()) async throws -> TaskSendResponse {
        guard address.desktop == peer.deviceID, address.publicKey == peer.publicKey,
              !peer.publicKey.isEmpty, !queued || address.session != nil || Permission.tiers.contains(address.permission ?? "")
        else { throw AlcoveError.refused(String(localized: "无法核实收件电脑或任务权限，请重新撰写消息")) }
        struct Params: Encodable {
            var workspaceId: String
            var sessionId, runtimeKind, permission, mode: String?
            var text: String
            var attachments: [ChatFile]
            var messageId: String
        }
        let request = Params(workspaceId: address.workspace, sessionId: address.session, runtimeKind: address.runtime,
                             permission: address.permission, mode: queued ? "queue" : nil,
                             text: draft.text, attachments: draft.files, messageId: messageID.uuidString)
        // An older host must fail explicitly instead of sending just the text.
        return try await rpc.call(draft.files.isEmpty ? RemoteMethod.taskSend : "remote.task.sendFiles",
                                  request, as: TaskSendResponse.self, timeout: 120)
    }
}
