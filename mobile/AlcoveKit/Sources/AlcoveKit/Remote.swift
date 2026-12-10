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
    public var exp: Date?

    public static let prefix = "alcove-pair:v1:"

    public static func decode(_ code: String, now: Date = Date()) throws -> PairingInvite {
        let trimmed = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let start = trimmed.range(of: prefix) else {
            throw AlcoveError.invalidInvite("配对码格式无效（应以 alcove-pair:v1: 开头）")
        }
        var b64 = String(trimmed[start.upperBound...]).filter { !$0.isWhitespace }
        b64 = b64.replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
        while b64.count % 4 != 0 { b64.append("=") }
        guard let raw = Data(base64Encoded: b64) else {
            throw AlcoveError.invalidInvite("配对码解码失败，请完整复制")
        }
        let inv: PairingInvite
        do { inv = try GoJSON.decoder.decode(PairingInvite.self, from: raw) } catch {
            throw AlcoveError.invalidInvite("配对码内容无效")
        }
        guard inv.v == 1, !inv.id.isEmpty, !inv.pub.isEmpty, !inv.tok.isEmpty else {
            throw AlcoveError.invalidInvite("配对码缺少必要字段")
        }
        if let exp = inv.exp, !exp.isGoZero, now > exp {
            throw AlcoveError.invalidInvite("配对码已过期，请在电脑上重新生成")
        }
        guard let key = Data(base64Encoded: inv.pub), key.count == 32 else {
            throw AlcoveError.invalidInvite("配对码中的设备公钥无效")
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
    public var pairedAt: Date
    public var lastSeen: Date?

    public var id: String { deviceID }
}

/// How a session reached the desktop.
public enum TransportKind: Sendable, Equatable {
    case direct(String)
    case relay(String)

    public var label: String {
        switch self {
        case .direct: return "局域网直连"
        case .relay: return "经中继（端到端加密）"
        }
    }
}

/// An open, authenticated remote-control session with one desktop.
public final class RemoteSession: @unchecked Sendable {
    public let peer: RemotePeer
    public let transport: TransportKind
    private let rpc: RPCConnection
    private let lock = NSLock()
    private var handlers: [UUID: @Sendable (RemoteNotification) -> Void] = [:]
    private var closeHandlers: [UUID: @Sendable (Error?) -> Void] = [:]
    private var ended: Error??
    /// Settings writes run one at a time: each reads the desktop's settings
    /// and saves them whole, so two at once would undo one another.
    private var settingsBusy = false
    private var settingsWaiting: [CheckedContinuation<Void, Never>] = []

    init(peer: RemotePeer, transport: TransportKind, rpc: RPCConnection) {
        self.peer = peer
        self.transport = transport
        self.rpc = rpc
        rpc.onNotification = { [weak self] method, line in
            guard let self, let n = RemoteNotification.decode(method: method, line: line) else { return }
            self.lock.lock()
            let hs = Array(self.handlers.values)
            self.lock.unlock()
            for h in hs { h(n) }
        }
        rpc.onClose = { [weak self] err in
            guard let self else { return }
            self.lock.lock()
            self.ended = .some(err)
            let hs = Array(self.closeHandlers.values)
            self.lock.unlock()
            for h in hs { h(err) }
        }
        rpc.start()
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

    // MARK: alcove-remote/1 calls

    public func snapshot() async throws -> RemoteSnapshot {
        try await rpc.call(RemoteMethod.snapshot, Optional<RPCConnection.Empty>.none, as: RemoteSnapshot.self)
    }

    public func transcript(workspaceID: String, taskID: String) async throws -> TranscriptResponse {
        struct P: Encodable { var workspaceId: String; var taskId: String }
        return try await rpc.call(RemoteMethod.transcriptGet, P(workspaceId: workspaceID, taskId: taskID), as: TranscriptResponse.self)
    }

    /// Starts a task (sessionID nil) or continues one with a message.
    /// permission is a new task's tier (Permission.tiers); nil is the
    /// desktop's default. A task continued keeps its own.
    public func send(workspaceID: String, sessionID: String?, text: String, runtimeKind: String? = nil, permission: String? = nil) async throws -> TaskSendResponse {
        struct P: Encodable { var workspaceId: String; var sessionId: String?; var text: String; var runtimeKind: String?; var permission: String? }
        // Starting a runtime can take a while on a cold desktop.
        return try await rpc.call(RemoteMethod.taskSend,
                                  P(workspaceId: workspaceID, sessionId: sessionID, text: text, runtimeKind: runtimeKind, permission: permission),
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
        let inv = try PairingInvite.decode(code)
        let session = try await open(
            local: local, deviceID: inv.id, publicKey: inv.publicKey,
            directAddrs: inv.addrs ?? [], relayAddr: inv.relay, pairToken: inv.tok)
        let now = Date()
        let desk = TrustedDesktop(
            deviceID: session.peer.deviceID,
            deviceName: session.peer.deviceName.isEmpty ? inv.name : session.peer.deviceName,
            publicKey: session.peer.publicKey,
            fingerprint: session.peer.fingerprint,
            safetyNumber: session.peer.safetyNumber,
            directAddrs: session.peer.directAddrs.isEmpty ? (inv.addrs ?? []) : session.peer.directAddrs,
            relayAddr: (inv.relay ?? "").isEmpty ? nil : inv.relay,
            pairedAt: now, lastSeen: now)
        return (desk, session)
    }

    /// Connects to a desktop paired earlier. The returned record carries the
    /// addresses the desktop advertised this time.
    public static func connect(_ desk: TrustedDesktop, local: DeviceIdentity) async throws -> (TrustedDesktop, RemoteSession) {
        let session = try await open(
            local: local, deviceID: desk.deviceID, publicKey: desk.publicKey,
            directAddrs: desk.directAddrs, relayAddr: desk.relayAddr, pairToken: nil)
        var updated = desk
        if !session.peer.directAddrs.isEmpty { updated.directAddrs = session.peer.directAddrs }
        if !session.peer.deviceName.isEmpty { updated.deviceName = session.peer.deviceName }
        updated.lastSeen = Date()
        return (updated, session)
    }

    static func open(local: DeviceIdentity, deviceID: String, publicKey: Data,
                     directAddrs: [String], relayAddr: String?, pairToken: String?) async throws -> RemoteSession {
        var lastErr: Error = AlcoveError.refused("没有可用的直连地址或中继服务")
        let addrs = orderedAddrs(directAddrs)
        if !addrs.isEmpty {
            let dials = StaggeredDial(addrs)
            defer { dials.finish() }
            // Connections come back in the order they connect; handshakes run
            // one at a time, so a one-time pairing token is only ever used on
            // one of them (INV-M4).
            while let result = await dials.next() {
                switch result {
                case .failure(let e):
                    lastErr = e
                case .success(let (addr, stream)):
                    do {
                        let ch = try await handshake(stream, StreamReader(stream), local, pairToken, deviceID, publicKey, timeout: 6)
                        return RemoteSession(peer: ch.peer, transport: .direct(addr), rpc: RPCConnection(channel: ch))
                    } catch let e as AlcoveError {
                        lastErr = e
                        // A desktop that answered and said no will say no again.
                        if case .rejected = e { throw e }
                    } catch {
                        lastErr = error
                    }
                }
            }
        }
        if let relay = relayAddr?.trimmingCharacters(in: .whitespaces), !relay.isEmpty {
            let (stream, reader) = try await dialRelay(relay, from: local, target: deviceID)
            let ch = try await handshake(stream, reader, local, pairToken, deviceID, publicKey, timeout: 15)
            return RemoteSession(peer: ch.peer, transport: .relay(relay), rpc: RPCConnection(channel: ch))
        }
        throw lastErr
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

    static func handshake(_ stream: TCPStream, _ reader: StreamReader, _ local: DeviceIdentity,
                          _ pairToken: String?, _ deviceID: String, _ key: Data, timeout: TimeInterval) async throws -> SecureChannel {
        // Whoever passes the gate first decides: the handshake finishing, or
        // the timer closing the stream under it.
        let gate = Once()
        var timedOut = false
        let timer = DispatchWorkItem { gate.run { timedOut = true; stream.close() } }
        DispatchQueue.global().asyncAfter(deadline: .now() + timeout, execute: timer)
        defer { timer.cancel() }
        do {
            let ch = try await E2EE.handshake(stream: stream, reader: reader, local: local,
                                              pairToken: pairToken, expectID: deviceID, expectKey: key)
            var won = false
            gate.run { won = true }
            if !won { throw AlcoveError.timeout("加密握手") }
            return ch
        } catch {
            gate.run {}
            stream.close()
            if timedOut, !(error is AlcoveError && isRejection(error)) { throw AlcoveError.timeout("加密握手") }
            throw error
        }
    }

    static func isRejection(_ e: Error) -> Bool {
        if case AlcoveError.rejected = e { return true }
        return false
    }

    struct RelayMsg: Codable {
        var type: String
        var fromDeviceId: String?
        var fromDeviceName: String?
        var targetDeviceId: String?
        var ok: Bool?
        var error: String?
    }

    /// Asks the blind relay to splice a stream to the desktop (relay "dial").
    static func dialRelay(_ relay: String, from local: DeviceIdentity, target: String) async throws -> (TCPStream, StreamReader) {
        let stream = try await TCPStream.connect(relay, timeout: 8)
        let reader = StreamReader(stream)
        var req = try JSONEncoder().encode(RelayMsg(type: "dial", fromDeviceId: local.deviceID,
                                                    fromDeviceName: local.deviceName, targetDeviceId: target))
        req.append(0x0A)
        try await stream.write(req)
        let timer = DispatchWorkItem { stream.close() }
        DispatchQueue.global().asyncAfter(deadline: .now() + 20, execute: timer)
        defer { timer.cancel() }
        let line: Data
        do { line = try await reader.readLine(max: 64 * 1024) } catch {
            stream.close()
            throw AlcoveError.refused("中继没有回应")
        }
        guard let ack = try? JSONDecoder().decode(RelayMsg.self, from: line), ack.ok == true else {
            stream.close()
            let why = (try? JSONDecoder().decode(RelayMsg.self, from: line))?.error ?? ""
            switch why {
            case "target device offline": throw AlcoveError.refused("电脑不在线（中继上找不到它）")
            case "target did not accept in time": throw AlcoveError.refused("电脑没有及时接受中继连接")
            default: throw AlcoveError.refused("中继拒绝：\(why)")
            }
        }
        return (stream, reader)
    }
}

/// Starts TCP connections to addrs 200 ms apart (RFC 8305 style), so a
/// silently dropped address does not hold up the next one, and hands them
/// back in the order they connect. Streams nobody took are closed by finish().
final class StaggeredDial: @unchecked Sendable {
    typealias Result = Swift.Result<(String, TCPStream), Error>

    private let lock = NSLock()
    private var ready: [Result] = []
    private var waiter: CheckedContinuation<Result?, Never>?
    private var remaining: Int
    private var finished = false
    private var tasks: [Task<Void, Never>] = []

    init(_ addrs: [String], stagger: TimeInterval = 0.2) {
        remaining = addrs.count
        for (i, addr) in addrs.enumerated() {
            tasks.append(Task {
                if i > 0 { try? await Task.sleep(nanoseconds: UInt64(Double(i) * stagger * 1e9)) }
                let r: Result
                if Task.isCancelled {
                    r = .failure(CancellationError())
                } else {
                    do { r = .success((addr, try await TCPStream.connect(addr, timeout: Connector.connectTimeout(addr)))) } catch { r = .failure(error) }
                }
                self.deliver(r)
            })
        }
    }

    private func deliver(_ r: Result) {
        lock.lock()
        remaining -= 1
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

    /// The next connection attempt to finish, or nil when none are left.
    func next() async -> Result? {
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

    /// Stops attempts not yet started and closes connections not handed out.
    func finish() {
        lock.lock()
        finished = true
        let left = ready
        ready = []
        let w = waiter
        waiter = nil
        let ts = tasks
        lock.unlock()
        w?.resume(returning: nil)
        for t in ts { t.cancel() }
        for r in left { if case .success(let (_, s)) = r { s.close() } }
    }
}
