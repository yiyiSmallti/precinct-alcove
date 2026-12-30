import Foundation

/// A one-time pairing code made on the desktop (设置 › 设备 › 生成配对码):
/// "alcove-pair:v1:" + base64url(JSON) of mesh.PairingInvite.
public struct PairingInvite: Codable, Sendable, Equatable {
    public var v: Int
    public var id: String
    public var name: String
    public var pub: String
    public var tok: String
    public var addrs: [String]?
    public var relay: String?
    /// The signaling service the desktop registered at for hole punching,
    /// when that is turned on (mesh.PairingInvite.Signal).
    public var sig: String?
    public var exp: Date?

    public static let prefix = "alcove-pair:v1:"

    public static func decode(_ code: String, now: Date = Date()) throws -> PairingInvite {
        let trimmed = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let start = trimmed.range(of: prefix) else {
            throw AlcoveError.invalidInvite(String(localized: "配对码格式无效（应以 alcove-pair:v1: 开头）"))
        }
        var b64 = String(trimmed[start.upperBound...]).filter { !$0.isWhitespace }
        b64 = b64.replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
        while b64.count % 4 != 0 { b64.append("=") }
        guard let raw = Data(base64Encoded: b64) else {
            throw AlcoveError.invalidInvite(String(localized: "配对码解码失败，请完整复制"))
        }
        let inv: PairingInvite
        do { inv = try GoJSON.decoder.decode(PairingInvite.self, from: raw) } catch {
            throw AlcoveError.invalidInvite(String(localized: "配对码内容无效"))
        }
        guard inv.v == 1, !inv.id.isEmpty, !inv.pub.isEmpty, !inv.tok.isEmpty else {
            throw AlcoveError.invalidInvite(String(localized: "配对码缺少必要字段"))
        }
        if let exp = inv.exp, !exp.isGoZero, now > exp {
            throw AlcoveError.invalidInvite(String(localized: "配对码已过期，请在电脑上重新生成"))
        }
        guard let key = Data(base64Encoded: inv.pub), key.count == 32 else {
            throw AlcoveError.invalidInvite(String(localized: "配对码中的设备公钥无效"))
        }
        return inv
    }

    public var publicKey: Data { Data(base64Encoded: pub) ?? Data() }
}

/// A desktop this phone trusts, kept on the phone after pairing.
public struct TrustedDesktop: Codable, Sendable, Identifiable, Equatable {
    public var deviceID: String
    public var deviceName: String
    public var publicKey: Data
    public var fingerprint: String
    public var safetyNumber: String
    public var directAddrs: [String]
    public var relayAddr: String?
    /// The signaling service to punch through when the addresses do not
    /// answer; nil while the desktop has hole punching off.
    public var signalURL: String?
    public var pairedAt: Date
    public var lastSeen: Date?

    public var id: String { deviceID }

    /// Why a desktop paired for the local network only did not answer, and
    /// how to reach it from outside (the pairing gate of 2026-12-10).
    public static let lanOnlyHint = String(localized: "电脑的地址都没有回应：电脑没开着，或者手机不在电脑所在的局域网里。要在外面（比如 4G/5G）也能连，在电脑上打开 设置 › 设备 ›「通过 Alcove 服务从外网连接」，或者设置中继。")

    /// How this phone reaches the desktop from outside its network.
    public var reachNote: String {
        if isDemo { return "演示电脑，在手机里模拟" }
        switch (!(signalURL ?? "").isEmpty, !(relayAddr ?? "").isEmpty) {
        case (true, true): return "在外面先打洞直连，打不通经 Alcove 服务或你的中继转发"
        case (true, false): return "在外面先打洞直连，打不通经 Alcove 服务转发"
        case (false, true): return "在外面经中继连接"
        case (false, false): return "只在局域网里能连"
        }
    }

    /// Whether the phone can reach the desktop from outside its network
    /// without the user doing more: hole punching or a relay.
    public var reachableOutside: Bool {
        !(signalURL ?? "").isEmpty || !(relayAddr ?? "").isEmpty
    }

    /// The record with hole punching as the desktop's settings say now
    /// (they come with every snapshot).
    public func withSignal(from settings: DesktopSettings) -> TrustedDesktop {
        var d = self
        if settings.punch {
            let u = settings.signalURL
            d.signalURL = u.isEmpty ? Signal.defaultURL : u
        } else {
            d.signalURL = nil
        }
        return d
    }
}

/// How a session reached the desktop.
public enum TransportKind: Sendable, Equatable {
    case direct(String)
    case relay(String)
    /// QUIC over a UDP path punched with the signaling service's help.
    case punched(String)
    /// Relayed by the signaling service at this URL when the punch failed.
    case alcoveRelay(String)
    /// The demo computer simulated inside the app (Demo.swift).
    case demo

    /// True only for LAN / UPnP direct TCP or P2P-punched QUIC connections.
    public var isDirectOrPunched: Bool {
        switch self {
        case .direct, .punched: return true
        case .relay, .alcoveRelay, .demo: return false
        }
    }

    public var label: String {
        switch self {
        case .direct: return "局域网直连"
        case .relay: return "经中继（端到端加密）"
        case .punched: return "直连（打洞）"
        case .alcoveRelay: return "经 Alcove 中继（端到端加密）"
        case .demo: return "演示模式（本机模拟，没有连接真实电脑）"
        }
    }

    /// True for a session through a relay, worth replacing by a direct one.
    public var isRelayed: Bool {
        switch self {
        case .relay, .alcoveRelay: return true
        case .direct, .punched, .demo: return false
        }
    }

    /// True for the bandwidth-limited Alcove service relay.
    public var isAlcoveRelay: Bool {
        if case .alcoveRelay = self { return true }
        return false
    }

    public var endpoint: String {
        switch self {
        case .direct(let a), .relay(let a), .punched(let a), .alcoveRelay(let a): return a
        case .demo: return ""
        }
    }
}

/// An open, authenticated remote-control session with one desktop.
public final class RemoteSession: @unchecked Sendable {
    public let isScreenRelay: Bool
    public let peer: RemotePeer
    public let transport: TransportKind
    let rpc: RPCConnection
    private let lock = NSLock()
    private var handlers: [UUID: @Sendable (RemoteNotification) -> Void] = [:]
    private var closeHandlers: [UUID: @Sendable (Error?) -> Void] = [:]
    private var ended: Error??
    private var heartbeatTask: Task<Void, Never>?
    /// Settings writes run one at a time: each reads the desktop's settings
    /// and saves them whole, so two at once would undo one another.
    private var settingsBusy = false
    private var settingsWaiting: [CheckedContinuation<Void, Never>] = []

    /// Interval between application-level keepalive pings. Keeps cellular NAT
    /// bindings warm, refreshes CF Relay data-activity timers, and detects
    /// half-open connections quickly.
    nonisolated(unsafe) public static var heartbeatInterval: TimeInterval = 15
    nonisolated(unsafe) public static var heartbeatTimeout: TimeInterval = 10

    init(peer: RemotePeer, transport: TransportKind, rpc: RPCConnection, isScreenRelay: Bool = false) {
        self.isScreenRelay = isScreenRelay
        self.peer = peer
        self.transport = transport
        self.rpc = rpc
        rpc.onNotification = { [weak self] method, line in
            guard let self, let n = RemoteNotification.decode(method: method, line: line) else { return }
            if case .screenVideo(let frame) = n, let id = frame.probeID {
                self.acknowledgeFrame(id)
            }
            self.lock.lock()
            let hs = Array(self.handlers.values)
            self.lock.unlock()
            for h in hs { h(n) }
        }
        rpc.onClose = { [weak self] err in
            guard let self else { return }
            self.lock.lock()
            self.ended = .some(err)
            let hb = self.heartbeatTask
            self.heartbeatTask = nil
            let hs = Array(self.closeHandlers.values)
            self.lock.unlock()
            hb?.cancel()
            for h in hs { h(err) }
        }
        rpc.start()
        startHeartbeat()
    }

    private func startHeartbeat() {
        let interval = Self.heartbeatInterval
        let timeout = Self.heartbeatTimeout
        guard interval > 0 else { return }
        let task = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: UInt64(interval * 1e9))
                guard !Task.isCancelled, let self, self.isOpen else { return }
                let alive = await self.ping(timeout: timeout)
                if !alive && !Task.isCancelled {
                    self.close()
                    return
                }
            }
        }
        lock.lock()
        if ended == nil {
            heartbeatTask = task
        } else {
            task.cancel()
        }
        lock.unlock()
    }

    /// Sends a lightweight application-level keepalive ping. Any JSON-RPC
    /// response (including MethodNotFound from older desktops) proves the
    /// encrypted end-to-end tunnel is alive.
    public func ping(timeout: TimeInterval = 8) async -> Bool {
        guard isOpen else { return false }
        let start = Date()
        do {
            _ = try await rpc.call("remote.ping", Optional<RPCConnection.Empty>.none, as: RPCConnection.Empty.self, timeout: timeout)
            return true
        } catch AlcoveError.rpc(let code, _) where code == -32601 || code == -32041 {
            // Older desktops without remote.ping reply with MethodNotFound;
            // the round-trip still proves the connection is healthy.
            return true
        } catch {
            return rpc.isBusy(since: start)
        }
    }

    /// Registers a notification handler; keep the token to remove it.
    @discardableResult
    public func onNotification(_ h: @escaping @Sendable (RemoteNotification) -> Void) -> UUID {
        let id = UUID()
        lock.lock(); handlers[id] = h; lock.unlock()
        return id
    }

    /// Registers a handler for the end of the session; runs at once if it
    /// already ended.
    @discardableResult
    public func onClose(_ h: @escaping @Sendable (Error?) -> Void) -> UUID {
        let id = UUID()
        lock.lock()
        if let e = ended {
            lock.unlock()
            h(e)
            return id
        }
        closeHandlers[id] = h
        lock.unlock()
        return id
    }

    public func removeHandler(_ id: UUID) {
        lock.lock()
        handlers[id] = nil
        closeHandlers[id] = nil
        lock.unlock()
    }

    public var isOpen: Bool {
        lock.lock(); defer { lock.unlock() }
        return ended == nil
    }

    public func close() { rpc.close() }

    /// Nothing sent to the desktop still waits for its answer.
    public var isIdle: Bool {
        lock.lock()
        let busy = settingsBusy
        lock.unlock()
        return !busy && rpc.isIdle
    }

    /// Closes a session another one took over from: not before grace passed
    /// and nothing sent over it waits for an answer, since a caller may have
    /// picked it up just before the switch. Every request times out, so this
    /// ends.
    public func retire(grace: TimeInterval = 5) {
        Task {
            try? await Task.sleep(nanoseconds: UInt64(grace * 1e9))
            while isOpen, !isIdle { try? await Task.sleep(nanoseconds: 200_000_000) }
            close()
        }
    }

    // MARK: alcove-remote/1 calls

    /// Returns whether the desktop leaves out the muted categories; an
    /// older one pushes everything.
    @discardableResult
    public func registerPush(token: String, muted: Set<AlertCategory> = []) async throws -> Bool {
        struct Registration: Encodable { var token: String; var mute: [String] }
        struct Reply: Decodable { var filters: Bool? }
        let mute = AlertCategory.allCases.filter(muted.contains).map(\.rawValue)
        return try await rpc.call("remote.push.register", Registration(token: token, mute: mute), as: Reply.self).filters == true
    }

    /// Only the foreground app asks for photos. Keep this request's own
    /// cache, even if another refresh finishes before the response.
    public func snapshot(withContactsFrom previous: RemoteSnapshot?) async throws -> RemoteSnapshot {
        struct Request: Encodable { let avatarTags: [String: String] }
        let photos = ContactPhotos(previous?.device.deviceId == peer.deviceID ? previous?.bots ?? [] : [])
        var fresh = try await rpc.call(RemoteMethod.snapshot, Request(avatarTags: photos.tags), as: RemoteSnapshot.self)
        if fresh.device.deviceId == peer.deviceID { photos.restore(into: &fresh.bots) }
        return fresh
    }

    public func snapshot() async throws -> RemoteSnapshot {
        try await rpc.call(RemoteMethod.snapshot, Optional<RPCConnection.Empty>.none, as: RemoteSnapshot.self)
    }

    /// A conversation: all of it, or its newest limit entries (those just
    /// before entry before). etag is the one last received for the same
    /// limit. A desktop without pages always answers with everything.
    public func transcript(workspaceID: String, taskID: String, limit: Int? = nil, before: Int? = nil, etag: String? = nil) async throws -> TranscriptResponse {
        struct P: Encodable { var workspaceId: String; var taskId: String; var limit, before: Int?; var etag: String? }
        return try await rpc.call(RemoteMethod.transcriptGet, P(workspaceId: workspaceID, taskId: taskID, limit: limit, before: before, etag: etag),
                                  as: TranscriptResponse.self)
    }

    /// Starts a task (sessionID nil) or continues one with a message.
    /// permission is a new task's tier (Permission.tiers); nil is the
    /// desktop's default. A task continued keeps its own. messageID stays the
    /// same when the message is sent again (RemoteSnapshot.sendOnce).
    public func send(workspaceID: String, sessionID: String?, text: String, runtimeKind: String? = nil, permission: String? = nil,
                     messageID: UUID = UUID()) async throws -> TaskSendResponse {
        struct P: Encodable { var workspaceId: String; var sessionId: String?; var text: String; var runtimeKind: String?; var permission: String?; var messageId: String }
        // Starting a runtime can take a while on a cold desktop.
        return try await rpc.call(RemoteMethod.taskSend,
                                  P(workspaceId: workspaceID, sessionId: sessionID, text: text, runtimeKind: runtimeKind, permission: permission, messageId: messageID.uuidString),
                                  as: TaskSendResponse.self, timeout: 120)
    }

    public func cancel(workspaceID: String, sessionID: String) async throws -> Bool {
        struct P: Encodable { var workspaceId: String; var sessionId: String }
        struct R: Decodable { var cancelled: Bool }
        return try await rpc.call(RemoteMethod.taskCancel, P(workspaceId: workspaceID, sessionId: sessionID), as: R.self).cancelled
    }

    /// outcome: "allowed-once" | "rejected" | "cancelled".
    public func answerApproval(requestID: String, outcome: String) async throws {
        struct P: Encodable { var requestId: String; var outcome: String }
        _ = try await rpc.call(RemoteMethod.approvalAnswer, P(requestId: requestID, outcome: outcome), as: RPCConnection.Empty.self)
    }

    public func answerQuestion(requestID: String, answers: [QuestionAnswer]) async throws {
        struct P: Encodable { var requestId: String; var answers: [QuestionAnswer] }
        _ = try await rpc.call(RemoteMethod.questionAnswer, P(requestId: requestID, answers: answers), as: RPCConnection.Empty.self)
    }

    public func stopRuntime(_ key: RuntimeKey) async throws {
        struct P: Encodable { var key: RuntimeKey }
        _ = try await rpc.call(RemoteMethod.runtimeStop, P(key: key), as: RPCConnection.Empty.self)
    }

    // MARK: panel tasks, diffs and comments (ADR 0019)

    /// A panel task's button, as the desktop panel sends it to its plugin.
    public func taskAction(plugin: String, id: String, action: String) async throws {
        struct P: Encodable { var plugin: String; var id: String; var action: String }
        _ = try await rpc.call(RemoteMethod.taskAction, P(plugin: plugin, id: id, action: action), as: RPCConnection.Empty.self)
    }

    /// A workspace task's changes (workspaceID, taskID), or a panel task's (plugin, panelID).
    public func diff(workspaceID: String? = nil, taskID: String? = nil, plugin: String? = nil, panelID: String? = nil) async throws -> TaskDiff {
        struct P: Encodable { var workspaceId: String?; var taskId: String?; var plugin: String?; var panelId: String? }
        return try await rpc.call(RemoteMethod.diffGet, P(workspaceId: workspaceID, taskId: taskID, plugin: plugin, panelId: panelID), as: TaskDiff.self)
    }

    private struct ReviewResult: Decodable { var comments: [ReviewComment]? }

    public func reviewList(workspaceID: String? = nil, taskID: String? = nil, plugin: String? = nil, panelID: String? = nil) async throws -> [ReviewComment] {
        struct P: Encodable { var workspaceId: String?; var taskId: String?; var plugin: String?; var panelId: String? }
        return try await rpc.call(RemoteMethod.reviewList, P(workspaceId: workspaceID, taskId: taskID, plugin: plugin, panelId: panelID), as: ReviewResult.self).comments ?? []
    }

    /// Adds comments and sends every unsent one to the task's agent as one message.
    public func reviewSend(workspaceID: String? = nil, taskID: String? = nil, plugin: String? = nil, panelID: String? = nil, add: [ReviewComment]) async throws -> [ReviewComment] {
        struct P: Encodable { var workspaceId: String?; var taskId: String?; var plugin: String?; var panelId: String?; var add: [ReviewComment] }
        return try await rpc.call(RemoteMethod.reviewSend, P(workspaceId: workspaceID, taskId: taskID, plugin: plugin, panelId: panelID, add: add), as: ReviewResult.self, timeout: 120).comments ?? []
    }

    /// A task's permission tier: read-only, ask, workspace or full (ADR 0018).
    public func setPermission(workspaceID: String, taskID: String, permission: String) async throws {
        struct P: Encodable { var workspaceId: String; var taskId: String; var permission: String }
        _ = try await rpc.call(RemoteMethod.taskPermissionSet, P(workspaceId: workspaceID, taskId: taskID, permission: permission), as: RPCConnection.Empty.self)
    }

    /// Subscribes or unsubscribes to read-only Mirror VT frames of a terminal
    /// session (ADR 0014 phase 3). The request leaves before this returns,
    /// so a watch and the unwatch called after it reach the desktop in that
    /// order; await the task's value for the answer.
    public func watchTerminal(workspaceID: String, sessionID: String, watch: Bool) -> Task<TerminalWatchResponse, Error> {
        struct P: Encodable { var workspaceId: String; var sessionId: String; var watch: Bool }
        let rpc = rpc
        let reply = rpc.send(RemoteMethod.terminalWatch, P(workspaceId: workspaceID, sessionId: sessionID, watch: watch))
        return Task { try rpc.decode(await reply.line, RemoteMethod.terminalWatch, as: TerminalWatchResponse.self) }
    }

    /// Writes the bytes of keys typed on the phone into a terminal session's
    /// program, as typed into its terminal on the desktop. The desktop
    /// answers requests concurrently: send a session's input one call at a
    /// time (TerminalInputQueue) so that it arrives in order.
    public func terminalInput(workspaceID: String, sessionID: String, data: Data) async throws {
        struct P: Encodable { var workspaceId: String; var sessionId: String; var data: Data }
        _ = try await rpc.call(RemoteMethod.terminalInput, P(workspaceId: workspaceID, sessionId: sessionID, data: data), as: RPCConnection.Empty.self)
    }

    /// Opens again a terminal session whose program ended, as its 继续
    /// button on the desktop does.
    public func resumeTerminal(workspaceID: String, sessionID: String) async throws {
        struct P: Encodable { var workspaceId: String; var sessionId: String }
        _ = try await rpc.call(RemoteMethod.terminalResume, P(workspaceId: workspaceID, sessionId: sessionID), as: RPCConnection.Empty.self)
    }

    // MARK: bots (ADR 0012)

    /// Conversation messages for a bot whose home is the desktop, oldest first.
    public func botHistory(botID: String, before: String? = nil, limit: Int? = nil) async throws -> BotHistoryResponse {
        struct P: Encodable { var botId: String; var before: String?; var limit: Int? }
        return try await rpc.call(RemoteMethod.botHistory, P(botId: botID, before: before, limit: limit), as: BotHistoryResponse.self)
    }

    /// Sends a message to a bot whose home is the desktop.
    public func botSend(botID: String, id: String = UUID().uuidString, text: String, ts: Date = Date()) async throws {
        struct P: Encodable { var botId: String; var id: String; var text: String; var ts: Date }
        _ = try await rpc.call(RemoteMethod.botSend, P(botId: botID, id: id, text: text, ts: ts), as: RPCConnection.Empty.self)
    }

    /// Clicks an action button on a card in a bot's conversation.
    public func botAction(botID: String, messageID: String, action: String) async throws {
        struct P: Encodable { var botId: String; var messageId: String; var action: String }
        _ = try await rpc.call(RemoteMethod.botAction, P(botId: botID, messageId: messageID, action: action), as: RPCConnection.Empty.self)
    }

    // MARK: group chats

    /// The group chats on the desktop. A desktop from before them answers
    /// method-not-found; the caller treats that as "none".
    public func roomList() async throws -> [RoomSummary] {
        try await rpc.call(RemoteMethod.roomList, RPCConnection.Empty(), as: RoomListResponse.self).rooms
    }

    /// The newest messages of a group, oldest first; nil for the default.
    public func roomHistory(_ room: String, limit: Int? = nil) async throws -> RoomHistoryResponse {
        struct P: Encodable { var roomId: String; var limit: Int? }
        return try await rpc.call(RemoteMethod.roomHistory, P(roomId: room, limit: limit), as: RoomHistoryResponse.self)
    }

    /// Sends the owner's message to a group and starts the members' reply.
    /// id stays the same when the message is sent again, so it goes in once.
    public func roomSend(_ room: String, id: String, text: String, ts: Date = Date()) async throws {
        struct P: Encodable { var roomId: String; var id: String; var text: String; var ts: Date }
        _ = try await rpc.call(RemoteMethod.roomSend, P(roomId: room, id: id, text: text, ts: ts), as: RPCConnection.Empty.self)
    }

    /// Stops the members' reply under way.
    public func roomStop(_ room: String) async throws {
        struct P: Encodable { var roomId: String }
        _ = try await rpc.call(RemoteMethod.roomStop, P(roomId: room), as: RPCConnection.Empty.self)
    }

    /// Pauses or resumes the group by the owner.
    public func roomSetPaused(_ room: String, paused: Bool) async throws {
        struct P: Encodable { var roomId: String; var paused: Bool }
        _ = try await rpc.call(RemoteMethod.roomSetPaused, P(roomId: room, paused: paused), as: RPCConnection.Empty.self)
    }

    /// 看过了，继续: confirms the key point that waits, or a named one.
    public func roomConfirmPoint(_ room: String, milestone: String? = nil) async throws {
        struct P: Encodable { var roomId: String; var milestoneId: String? }
        _ = try await rpc.call(RemoteMethod.roomConfirmPoint, P(roomId: room, milestoneId: milestone), as: RPCConnection.Empty.self)
    }

    /// Whether an error is the desktop saying it has no such method: a
    /// desktop older than the call.
    public static func isUnsupported(_ error: Error) -> Bool {
        if case AlcoveError.rpc(let code, _) = error { return code == -32601 }
        return false
    }

    // MARK: projects and settings

    /// The folders in path on the desktop; nil is its home folder.
    public func dirs(path: String?) async throws -> DirsListing {
        struct P: Encodable { var path: String? }
        return try await rpc.call(RemoteMethod.dirs, P(path: path), as: DirsListing.self)
    }

    /// Adds a project on dir, or on a folder newFolder the desktop makes in
    /// dir first (the desktop joins the path in its own format).
    public func createWorkspace(name: String, dir: String, newFolder: String? = nil) async throws -> Workspace {
        struct P: Encodable { var name: String; var dir: String; var newFolder: String? }
        return try await rpc.call(RemoteMethod.workspaceCreate, P(name: name, dir: dir, newFolder: newFolder), as: Workspace.self)
    }

    public func renameWorkspace(id: String, name: String) async throws {
        struct P: Encodable { var id: String; var name: String }
        _ = try await rpc.call(RemoteMethod.workspaceRename, P(id: id, name: name), as: RPCConnection.Empty.self)
    }

    /// Forgets a project on the desktop and stops its runtimes; its folder
    /// and files stay.
    public func removeWorkspace(id: String) async throws {
        struct P: Encodable { var id: String }
        _ = try await rpc.call(RemoteMethod.workspaceRemove, P(id: id), as: RPCConnection.Empty.self, timeout: 60)
    }

    /// Saves the desktop's whole settings object.
    public func saveSettings(_ settings: DesktopSettings) async throws {
        _ = try await rpc.call(RemoteMethod.settingsSave, settings.raw, as: RPCConnection.Empty.self)
    }

    /// Changes the desktop's settings on a copy read just before, so what
    /// was changed on the desktop since the phone's last snapshot stays.
    /// Changes from this phone wait for the one before to be saved.
    public func updateSettings(_ change: (DesktopSettings) -> DesktopSettings) async throws {
        await settingsTurn()
        defer { settingsDone() }
        let fresh = try await snapshot().settings
        try await saveSettings(change(fresh))
    }

    /// Runs tasks on model of credential id (it also becomes the default
    /// credential, a settings write: it waits its turn like updateSettings).
    public func setModel(credentialID: String, model: String) async throws {
        struct P: Encodable { var id: String; var model: String }
        await settingsTurn()
        defer { settingsDone() }
        _ = try await rpc.call(RemoteMethod.credentialSetModel, P(id: credentialID, model: model), as: RPCConnection.Empty.self)
    }

    private func settingsTurn() async {
        await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
            let now: Bool = lock.withLock {
                if settingsBusy { settingsWaiting.append(c); return false }
                settingsBusy = true
                return true
            }
            if now { c.resume() }
        }
    }

    private func settingsDone() {
        let next: CheckedContinuation<Void, Never>? = lock.withLock {
            if settingsWaiting.isEmpty { settingsBusy = false; return nil }
            return settingsWaiting.removeFirst()
        }
        next?.resume()
    }

    /// Gives model of credential id the context size tokens, one of its
    /// ModelChoice.sizes; 0 goes back to the runtime's window.
    public func setContext(credentialID: String, model: String, tokens: Int) async throws {
        struct P: Encodable { var id: String; var model: String; var context: Int }
        _ = try await rpc.call(RemoteMethod.credentialSetContext, P(id: credentialID, model: model, context: tokens), as: RPCConnection.Empty.self)
    }
}

/// Opens sessions: direct addresses first, then the desktop's blind relay,
/// the same order as mesh.Manager.dialAndHandshake.
public enum Connector {
    /// Pairs with a desktop from its one-time code and returns the trust
    /// record to keep along with the open session.
    public static func pair(code: String, local: DeviceIdentity) async throws -> (TrustedDesktop, RemoteSession) {
        if DemoDesktop.isCode(code) { return DemoDesktop.pair(local: local) }
        let inv = try PairingInvite.decode(code)
        let signal = (inv.sig ?? "").isEmpty ? nil : inv.sig
        let session = try await open(
            local: local, deviceID: inv.id, deviceName: inv.name, publicKey: inv.publicKey,
            directAddrs: inv.addrs ?? [], relayAddr: inv.relay, signalURL: signal, pairToken: inv.tok)
        let now = Date()
        let desk = TrustedDesktop(
            deviceID: session.peer.deviceID,
            deviceName: session.peer.deviceName.isEmpty ? inv.name : session.peer.deviceName,
            publicKey: session.peer.publicKey,
            fingerprint: session.peer.fingerprint,
            safetyNumber: session.peer.safetyNumber,
            directAddrs: session.peer.directAddrs.isEmpty ? (inv.addrs ?? []) : session.peer.directAddrs,
            relayAddr: (inv.relay ?? "").isEmpty ? nil : inv.relay,
            signalURL: signal,
            pairedAt: now, lastSeen: now)
        if signal != nil { session.refreshTraversal() }
        return (desk, session)
    }

    /// Connects to a desktop paired earlier. The returned record carries the
    /// addresses the desktop advertised this time.
    public static func connect(_ desk: TrustedDesktop, local: DeviceIdentity, onFailure: ((ConnectionIssue) -> Void)? = nil) async throws -> (TrustedDesktop, RemoteSession) {
        if desk.isDemo {
            var updated = desk
            updated.lastSeen = Date()
            return (updated, DemoDesktop.open(local: local))
        }
        let session = try await open(
            local: local, deviceID: desk.deviceID, deviceName: desk.deviceName, publicKey: desk.publicKey,
            directAddrs: desk.directAddrs, relayAddr: desk.relayAddr, signalURL: desk.signalURL, pairToken: nil, onFailure: onFailure)
        var updated = desk
        if !session.peer.directAddrs.isEmpty { updated.directAddrs = session.peer.directAddrs }
        if !session.peer.deviceName.isEmpty { updated.deviceName = session.peer.deviceName }
        updated.lastSeen = Date()
        if desk.signalURL != nil { session.refreshTraversal() }
        return (updated, session)
    }

    /// How long the direct addresses are tried alone before the punch
    /// starts too: on the same network one answers well within it, and the
    /// signaling service never hears of the connection.
    static let punchStartDelay: TimeInterval = 0.3
    /// How long, once the direct addresses failed, a punch still under way
    /// is waited for before the relay.
    static let punchRelayWait: TimeInterval = 6

    /// When a relayed session looks for a direct way, in seconds each after
    /// the last try. Then it stays on the relay until the network changes:
    /// what did not open by then rarely does, and every try costs battery.
    public static let directRetries: [TimeInterval] = [3, 15, 60, 180]

    /// Connects to a paired desktop strictly over direct TCP (LAN/UPnP) or
    /// P2P-punched QUIC, never falling back to any relay.
    public static func connectDirectOnly(local: DeviceIdentity, to desktop: TrustedDesktop, account: PhoneAccount? = nil) async throws -> RemoteSession {
        try await open(local: local, deviceID: desktop.deviceID, deviceName: desktop.deviceName,
                       publicKey: desktop.publicKey, directAddrs: desktop.directAddrs,
                       relayAddr: nil, signalURL: desktop.signalURL, pairToken: nil, account: account, allowRelay: false)
    }

    static func open(local: DeviceIdentity, deviceID: String, deviceName: String? = nil, publicKey: Data,
                     directAddrs: [String], relayAddr: String?, signalURL: String? = nil,
                     pairToken: String?, account: PhoneAccount? = nil, allowRelay: Bool = true,
                     onFailure: ((ConnectionIssue) -> Void)? = nil) async throws -> RemoteSession {
        var lastIssue: ConnectionIssue?
        var punchIssue: ConnectionIssue?
        var lastErr: Error = AlcoveError.refused(String(localized: "没有可用的直连地址"))
        let addrs = orderedAddrs(directAddrs)
        let signal = signalURL?.trimmingCharacters(in: .whitespaces) ?? ""
        let relay = allowRelay ? (relayAddr?.trimmingCharacters(in: .whitespaces) ?? "") : ""
        let dials = StaggeredDial(addrs)
        defer { dials.finish() }
        if !signal.isEmpty {
            // Runs alongside the direct addresses from punchStartDelay on, or
            // as soon as they all failed.
            dials.add(punchAfter: punchStartDelay) {
                if allowRelay {
                    return try await Outside.dial(signalURL: signal, desktopKey: publicKey, deviceName: deviceName)
                }
                let (addr, stream) = try await Puncher.dial(signalURL: signal, desktopKey: publicKey, deviceName: deviceName)
                return (.punched(addr), stream)
            }
        }
        // Connections come back in the order they come up; handshakes run
        // one at a time, so a one-time pairing token is only ever used on
        // one of them (INV-M4).
        var retryOutsideAfterHandshake = false
        var punchError: Error?
        while let result = await dials.next(relayWait: relay.isEmpty ? nil : punchRelayWait) {
            switch result {
            case .failure(let e):
                lastErr = e
                if e is PunchFailure || e is RelayClosed {
                    punchError = e
                    punchIssue = ConnectionIssue(e, phase: .dial)
                } else {
                    lastIssue = ConnectionIssue(e, phase: .dial, transport: .direct(""))
                }
            case .success(let (kind, stream)):
                do {
                    let timeout: TimeInterval
                    switch kind {
                    // A proxy can accept TCP for a stale LAN address and then
                    // stall the hello while an outside path is already ready.
                    case .direct(let addr) where pairToken == nil && !signal.isEmpty && classify(addr) == .privateV4:
                        timeout = 1.5
                    case .punched: timeout = 8
                    case .alcoveRelay: timeout = 10
                    default: timeout = 6
                    }
                    let ch = try await handshake(stream, StreamReader(stream), local, pairToken, deviceID, publicKey, account: account, timeout: timeout)
                    return RemoteSession(peer: ch.peer, transport: kind, rpc: RPCConnection(channel: ch))
                } catch let e as AlcoveError {
                    lastIssue = ConnectionIssue(e, phase: .handshake, transport: kind)
                    lastErr = e
                    // A punched or relayed stream can disappear after it
                    // wins transport setup but before the E2EE hello. Start
                    // one fresh outside race so a transient path does not
                    // end the entire connection attempt.
                    if isOutsideTransport(kind), allowRelay,
                       !signal.isEmpty, !isRejection(e) {
                        retryOutsideAfterHandshake = true
                    }
                    // A desktop that answered and said no will say no again.
                    if case .rejected = e { onFailure?(ConnectionIssue(e, phase: .handshake, transport: kind)); throw e }
                } catch {
                    lastIssue = ConnectionIssue(error, phase: .handshake, transport: kind)
                    lastErr = error
                    if isOutsideTransport(kind), allowRelay, !signal.isEmpty {
                        retryOutsideAfterHandshake = true
                    }
                }
            }
        }
        if retryOutsideAfterHandshake {
            do {
                let (kind, stream) = try await Outside.dial(signalURL: signal, desktopKey: publicKey, deviceName: deviceName)
                let timeout: TimeInterval
                switch kind {
                case .alcoveRelay: timeout = 10
                case .punched: timeout = 8
                default: timeout = 6
                }
                let ch = try await handshake(stream, StreamReader(stream), local, pairToken, deviceID, publicKey,
                                             account: account, timeout: timeout)
                return RemoteSession(peer: ch.peer, transport: kind, rpc: RPCConnection(channel: ch))
            } catch {
                lastIssue = ConnectionIssue(error, phase: .handshake, transport: .punched("retry"))
                lastErr = error
            }
        }
        if !relay.isEmpty {
            var phase = ConnectionIssue.Phase.dial
            do {
                let (stream, reader) = try await dialRelay(relay, from: local, target: deviceID)
                phase = .handshake
                let ch = try await handshake(stream, reader, local, pairToken, deviceID, publicKey, account: account, timeout: 15)
                return RemoteSession(peer: ch.peer, transport: .relay(relay), rpc: RPCConnection(channel: ch))
            } catch {
                onFailure?(ConnectionIssue(error, phase: phase, transport: .relay(relay)))
                throw error
            }
        }
        // Without a relay, why the punch failed says the most.
        if let issue = punchIssue ?? lastIssue { onFailure?(issue) }
        throw punchError ?? lastErr
    }

    /// How a direct address is tried, best first.
    enum AddrClass: Int, Comparable {
        case privateV4, tailscale, globalV6, other, loopback
        static func < (a: AddrClass, b: AddrClass) -> Bool { a.rawValue < b.rawValue }
    }

    static func classify(_ addr: String) -> AddrClass {
        guard let (host, _) = splitHostPort(addr) else { return .other }
        let h = host.lowercased()
        if h == "localhost" || h == "::1" || h.hasPrefix("127.") { return .loopback }
        if h.contains(":") {
            if h.hasPrefix("fd7a:115c:a1e0:") { return .tailscale }
            // 2000::/3: global unicast, reachable from a phone on 4G/5G when
            // the desktop's router lets it in.
            if let first = h.first, first == "2" || first == "3" { return .globalV6 }
            return .other
        }
        let o = h.split(separator: ".").compactMap { Int($0) }
        guard o.count == 4 else { return .other }
        switch (o[0], o[1]) {
        case (10, _), (192, 168), (172, 16...31): return .privateV4
        case (100, 64...127): return .tailscale
        default: return .other
        }
    }

    /// Private LAN, then Tailscale, then global IPv6, then the rest;
    /// loopback last, it only reaches a desktop on the same machine (the
    /// simulator). Order within a class is kept.
    static func orderedAddrs(_ addrs: [String]) -> [String] {
        var seen = Set<String>()
        let uniq = addrs.filter { !$0.isEmpty && seen.insert($0).inserted }
        return uniq.enumerated()
            .sorted { (classify($0.element), $0.offset) < (classify($1.element), $1.offset) }
            .map(\.element)
    }

    /// A LAN address that does not answer is usually one the phone is not
    /// on; give it less time than an address across the internet.
    static func connectTimeout(_ addr: String) -> TimeInterval {
        switch classify(addr) {
        case .privateV4, .loopback: return 1.5
        default: return 2.5
        }
    }

    static func handshake(_ stream: NWStream, _ reader: StreamReader, _ local: DeviceIdentity,
                          _ pairToken: String?, _ deviceID: String, _ key: Data,
                          account: PhoneAccount? = nil, timeout: TimeInterval) async throws -> SecureChannel {
        // Whoever passes the gate first decides: the handshake finishing, or
        // the timer closing the stream under it.
        let gate = Once()
        var timedOut = false
        let timer = DispatchWorkItem { gate.run { timedOut = true; stream.close() } }
        DispatchQueue.global().asyncAfter(deadline: .now() + timeout, execute: timer)
        defer { timer.cancel() }
        do {
            let ch = try await E2EE.handshake(stream: stream, reader: reader, local: local,
                                              pairToken: pairToken, expectID: deviceID, expectKey: key, account: account)
            var won = false
            gate.run { won = true }
            if !won { throw AlcoveError.timeout(String(localized: "加密握手")) }
            return ch
        } catch {
            gate.run {}
            stream.close()
            if timedOut, !(error is AlcoveError && isRejection(error)) { throw AlcoveError.timeout(String(localized: "加密握手")) }
            throw error
        }
    }

    static func isRejection(_ e: Error) -> Bool {
        if case AlcoveError.rejected = e { return true }
        return false
    }

    static func isOutsideTransport(_ kind: TransportKind) -> Bool {
        switch kind {
        case .direct, .punched, .alcoveRelay: return true
        case .relay, .demo: return false
        }
    }

    struct RelayMsg: Codable {
        var type: String
        var fromDeviceId: String?
        var fromDeviceName: String?
        var targetDeviceId: String?
        var ok: Bool?
        var error: String?
    }

    /// Re-authenticate exactly the desktop that supplied this one-use offer.
    /// No pairing token, account claim or change to the shared session.
    public static func openScreenRelay(_ offer: ScreenRelayOffer, from base: RemoteSession,
                                       local: DeviceIdentity) async throws -> RemoteSession {
        guard base.transport.isRelayed, !base.isScreenRelay, offer.valid else {
            throw AlcoveError.refused(String(localized: "高速中继不可用"))
        }
        // Keep the endpoint out of session metadata and user-visible errors.
        do {
            let (stream, reader) = try await dialRelay(offer.address, from: nil, target: offer.ticket)
            let ch = try await handshake(stream, reader, local, nil, base.peer.deviceID, base.peer.publicKey, timeout: 4)
            return RemoteSession(peer: ch.peer, transport: .relay(""), rpc: RPCConnection(channel: ch), isScreenRelay: true)
        } catch {
            try Task.checkCancellation()
            throw AlcoveError.refused(String(localized: "高速中继不可用"))
        }
    }

    /// Asks the blind relay to splice a stream to the desktop (relay "dial").
    static func dialRelay(_ relay: String, from local: DeviceIdentity?, target: String) async throws -> (NWStream, StreamReader) {
        let stream = try await NWStream.connect(relay, timeout: local == nil ? 3 : 8)
        let reader = StreamReader(stream)
        var req = try JSONEncoder().encode(RelayMsg(type: "dial", fromDeviceId: local?.deviceID,
                                                    fromDeviceName: local?.deviceName, targetDeviceId: target))
        req.append(0x0A)
        let timer = DispatchWorkItem { stream.close() }
        DispatchQueue.global().asyncAfter(deadline: .now() + (local == nil ? 3 : 20), execute: timer)
        defer { timer.cancel() }
        let line: Data
        do {
            try await stream.write(req)
            line = try await reader.readLine(max: 64 * 1024)
        } catch {
            stream.close()
            throw AlcoveError.refused(String(localized: "中继没有回应"))
        }
        guard let ack = try? JSONDecoder().decode(RelayMsg.self, from: line), ack.ok == true, local != nil || ack.type == "ready" else {
            stream.close()
            let why = (try? JSONDecoder().decode(RelayMsg.self, from: line))?.error ?? ""
            switch why {
            case "target device offline": throw AlcoveError.refused(String(localized: "电脑不在线（中继上找不到它）"))
            case "target did not accept in time": throw AlcoveError.refused(String(localized: "电脑没有及时接受中继连接"))
            default: throw AlcoveError.refused(String(localized: "中继拒绝：\(why)"))
            }
        }
        return (stream, reader)
    }
}

/// Starts TCP connections to addrs 200 ms apart (RFC 8305 style), so a
/// silently dropped address does not hold up the next one, and hands them
/// back in the order they connect. A punch may run alongside (add). Streams
/// nobody took are closed by finish().
final class StaggeredDial: @unchecked Sendable {
    typealias Result = Swift.Result<(TransportKind, NWStream), Error>

    private let lock = NSLock()
    private var ready: [Result] = []
    private var waiter: CheckedContinuation<Result?, Never>?
    private var remaining: Int
    private var directLeft: Int
    private var finished = false
    private var tasks: [Task<Void, Never>] = []

    init(_ addrs: [String], stagger: TimeInterval = 0.2) {
        remaining = addrs.count
        directLeft = addrs.count
        for (i, addr) in addrs.enumerated() {
            tasks.append(Task {
                if i > 0 { try? await Task.sleep(nanoseconds: UInt64(Double(i) * stagger * 1e9)) }
                let r: Result
                if Task.isCancelled {
                    r = .failure(CancellationError())
                } else {
                    do { r = .success((.direct(addr), try await NWStream.connect(addr, timeout: Connector.connectTimeout(addr)))) } catch { r = .failure(error) }
                }
                self.deliver(r, direct: true)
            })
        }
    }

    /// Adds a punch, started after delay or once every direct address
    /// failed, whichever comes first.
    func add(punchAfter delay: TimeInterval, _ punch: @escaping @Sendable () async throws -> (TransportKind, NWStream)) {
        lock.lock()
        remaining += 1
        lock.unlock()
        let task = Task {
            let start = Date()
            while Date().timeIntervalSince(start) < delay, !Task.isCancelled, self.directPending {
                try? await Task.sleep(nanoseconds: 50_000_000)
            }
            let r: Result
            if Task.isCancelled {
                r = .failure(CancellationError())
            } else {
                do { r = .success(try await punch()) } catch { r = .failure(error) }
            }
            self.deliver(r, direct: false)
        }
        lock.lock()
        tasks.append(task)
        lock.unlock()
    }

    private var directPending: Bool {
        lock.lock(); defer { lock.unlock() }
        return directLeft > 0
    }

    private func deliver(_ r: Result, direct: Bool) {
        lock.lock()
        remaining -= 1
        if direct { directLeft -= 1 }
        if finished {
            lock.unlock()
            if case .success(let (_, s)) = r { s.close() }
            return
        }
        if let w = waiter {
            waiter = nil
            lock.unlock()
            w.resume(returning: r)
            return
        }
        ready.append(r)
        lock.unlock()
    }

    /// The next attempt to finish, or nil when none are left. With
    /// relayWait, once every direct address is done, a punch still under
    /// way is only waited for so long (the caller then goes to the relay).
    func next(relayWait: TimeInterval? = nil) async -> Result? {
        let timer: Task<Void, Never>? = relayWait.map { wait in
            Task {
                while !Task.isCancelled, self.directPending {
                    try? await Task.sleep(nanoseconds: 50_000_000)
                }
                try? await Task.sleep(nanoseconds: UInt64(wait * 1e9))
                guard !Task.isCancelled else { return }
                self.giveUpWaiting()
            }
        }
        defer { timer?.cancel() }
        return await withTaskCancellationHandler {
            await waitForResult()
        } onCancel: {
            self.finish()
        }
    }

    private func waitForResult() async -> Result? {
        await withCheckedContinuation { (cont: CheckedContinuation<Result?, Never>) in
            lock.lock()
            if !ready.isEmpty {
                let r = ready.removeFirst()
                lock.unlock()
                cont.resume(returning: r)
            } else if remaining == 0 || finished {
                lock.unlock()
                cont.resume(returning: nil)
            } else {
                waiter = cont
                lock.unlock()
            }
        }
    }

    /// Wakes a waiter with nil: the caller stops waiting for what is left.
    private func giveUpWaiting() {
        lock.lock()
        let w = waiter
        waiter = nil
        lock.unlock()
        w?.resume(returning: nil)
    }

    /// Stops attempts not yet started and closes connections not handed out.
    func finish() {
        lock.lock()
        finished = true
        let left = ready
        ready = []
        let w = waiter
        waiter = nil
        let ts = tasks
        tasks.removeAll()
        lock.unlock()
        w?.resume(returning: nil)
        for t in ts { t.cancel() }
        for r in left { if case .success(let (_, s)) = r { s.close() } }
    }
}
