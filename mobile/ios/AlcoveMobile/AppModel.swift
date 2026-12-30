import AlcoveKit
import Foundation
import Observation
import UIKit
import UserNotifications

/// The phone's state: its identity, the desktops it trusts, and the one
/// session it keeps with the desktop it is looking at. Everything shown is
/// mirrored from that desktop; the phone stores no tasks of its own.
@MainActor @Observable
final class AppModel {
    enum Link: Equatable {
        case idle
        case connecting
        case online(TransportKind)
        /// Will retry by itself unless `rejected`.
        case offline(String, rejected: Bool)
    }

    /// One for the whole process: a notification's button may start the app
    /// without a window.
    static let shared = AppModel()

    var taskAlert: String?
    /// The header and cards already show ordinary updates for this turn.
    /// Keep failures, unrelated alerts and alerts while reading history.
    @ObservationIgnored var readingLatest: OpenConversation?

    func visibleInChat(_ target: AlertTarget?) -> Bool {
        guard let target, target.desktop == activeID, let current = readingLatest,
              target.session == current.session, target.workspace == nil || target.workspace == current.workspace else { return false }
        switch target.kind {
        case .approval, .question, .done, .progress: return true
        case .failed, .other: return false
        }
    }
    /// What it is about, for a tap to open.
    private(set) var taskAlertTarget: AlertTarget?
    /// The notification tapped, until MainTabs has opened it.
    var opening: AlertTarget?
    private var alertTimer: Task<Void, Never>?

    private(set) var identity: DeviceIdentity?
    var desktops: [TrustedDesktop] = []
    private(set) var activeID: String?
    let mail = MobileMail()
    private(set) var connectionEvents: [ConnectionEvent] = []
    private var connectionIssue: ConnectionIssue?
    private var dialStartedAt: TimeInterval?
    private(set) var link: Link = .idle {
        didSet {
            if case .offline = link { stale = true }
            guard oldValue != link, let desk = active else { return }
            let now = ProcessInfo.processInfo.systemUptime
            if case .connecting = link { dialStartedAt = now }
            let elapsed = dialStartedAt.map { Int((now - $0) * 1000) }
            connectionEvents.append(ConnectionEvent(desktop: desk.deviceName, link: link, issue: connectionIssue, elapsed: elapsed))
            if link != .connecting { dialStartedAt = nil }
            if connectionEvents.count > 150 { connectionEvents.removeFirst() }
        }
    }
    var snapshot: RemoteSnapshot?
    /// The snapshot came over the present link. Until it has, new messages
    /// wait in the outbox, for the projects shown may be gone.
    private(set) var synced = false
    /// The computer could not be reached since the snapshot was taken.
    private(set) var stale = false
    /// The snapshot is what the phone saved: projects and titles only.
    private(set) var partial = false
    private(set) var snapshotAt: Date?
    private let saved = DesktopCache(folder: URL.applicationSupportDirectory.appending(path: "Desktops"))
    let chats = ConversationCache(folder: URL.applicationSupportDirectory.appending(path: "Conversations"))
    let board = AlertBoard()
    var pending = PendingRequests()
    var approvals: [PendingApproval] { pending.approvals }
    /// Panel tasks waiting on the user: a start to confirm, a question to answer (ADR 0019).
    var panelWaiting: [PanelTask] { (snapshot?.panelTasks ?? []).filter { $0.waitsOnUser } }
    /// Bots whose home is the active desktop (ADR 0012).
    var bots: [BotSummary] { snapshot?.bots ?? [] }
    var botMessages: [String: [BotMessage]] = [:]
    var botLoading: Set<String> = []
    var botHasMore: Set<String> = []
    // Only live deliveries and sends advance this counter. Loading a page
    // of history must never introduce old bubbles into a clean visit.
    var botArrivals: [String: [String: Int]] = [:]
    var botSequence = 0
    var butlerStart: Int?
    /// The group chats on the active desktop, as remote.room.list gave
    /// them; the posts of the ones read, by room; the page open's room.
    var rooms: [RoomSummary] = []
    var roomPosts: [String: [RoomPost]] = [:]
    var roomOutbox: [String: [RoomOutboxItem]] = [:]
    var openRoom: RoomSummary?
    /// The room whose page is on screen, for loadRooms to keep its header current.
    var roomPageID: String?
    var roomsLoading = false
    var roomHistoryLoading: Set<String> = []
    /// The desktop said it has no remote.room.*: show no group chats, ask
    /// no more, until another desktop is picked.
    var roomsUnsupported = false
    var questions: [PendingQuestion] { pending.questions }
    /// Status per session ("running", "idle", …): as reported, corrected
    /// by each snapshot.
    private(set) var statuses = SessionStatuses()
    private(set) var startupError: String?
    /// The first pairing stays on screen until its safety number is
    /// acknowledged, instead of jumping home as soon as it is trusted.
    private(set) var onboarding = false
    /// A short message for the latest failed action.
    var notice: String?
    /// The account a paired desktop handed this phone, if any.
    var account: PhoneAccount?
    /// Why the desktop in front has not handed the account over (shown
    /// while the phone has none).
    var accountHint: String?
    /// The account's desktops online now, from the last look in its group.
    var myComputers: [AccountGroup.Member] = []
    var myComputersLoaded = false
    var myComputersBusy = false
    var myComputersError: String?
    var joining: String?

    var session: RemoteSession?
    var pushEnabled = false
    var pushBusy = false
    var pushStatus = ""
    var pushRequested = false
    var pushToken: String?
    var pushSync: Task<Void, Never>?
    var pushSyncDirty = false
    var pushRevocations = Set<String>()
    var mutedAlerts = AlertCategory.muted()
    /// Computers too old to leave out the muted categories.
    var unfiltered = Set<String>()
    @ObservationIgnored var foregroundAlerts = ForegroundAlerts()
    static let globalPushKey = "alcove.pushEnabled"
    static let pushRevocationsKey = "alcove.pushRevocations"

    /// The conversations opened last. Older ones are let go of, unless they
    /// run or a page still shows them, and are read again when opened.
    var transcripts = RecentShelf<TaskTranscript>(limit: 8)
    private(set) var terminalInfos: [String: TerminalSessionInfo] = [:]
    private var terminalInfoClock = 0
    private var terminalInfoMarks: [String: Int] = [:]
    private var terminalMirrors: [String: TerminalMirrorState] = [:]
    @ObservationIgnored var terminalInputs: [String: TerminalInputQueue] = [:]
    private var terminalSnapClock = 0
    private var latestTerminalSnapshots: [String: (snap: TranscriptSnapshot, alive: Bool, clock: Int)] = [:]
    /// Events of sessions nobody opened yet, so opening one mid-turn still
    /// shows the turn so far. The saved transcript plus these, deduplicated
    /// by seq, is the whole conversation.
    private var buffers: [String: [(String, JSONValue)]] = [:]
    var generation = 0
    private var connectTask: Task<Void, Never>?
    private var retry: Task<Void, Never>?
    private var retryDelay: Double = 1
    private var refreshing: Task<Void, Never>?
    var foreground = true
    private let networkMonitor = NetworkPathMonitor()
    private var networkDebounce: Task<Void, Never>?
    /// Incremented whenever the device switches to a new usable network path
    /// (e.g. LAN Wi-Fi <-> cellular) so views holding their own direct session
    /// (such as RemoteDesktopView) can re-establish it immediately.
    private(set) var networkGeneration = 0
    /// Latest system network path snapshot reported by NWPathMonitor.
    private(set) var currentNetworkPath: NetworkPathSnapshot?

    let defaults = UserDefaults.standard
    private static let deviceIDKey = "alcove.deviceID"
    private static let nameKey = "alcove.phoneName"
    private static let activeKey = "alcove.activeDesktop"

    init() {
        do {
            let key = try TrustStore.loadOrCreateKey()
            var id = defaults.string(forKey: Self.deviceIDKey) ?? ""
            if id.isEmpty {
                id = DeviceIdentity.generate(name: "").deviceID
                defaults.set(id, forKey: Self.deviceIDKey)
            }
            identity = DeviceIdentity(deviceID: id, deviceName: Self.storedName(defaults), signingKey: key)
        } catch {
            startupError = String(localized: "无法读取钥匙串里的设备密钥：\(error.localizedDescription)")
        }
        desktops = (try? TrustStore.decode(Data(contentsOf: Self.desktopsURL))) ?? []
        activeID = defaults.string(forKey: Self.activeKey)
        if activeID.flatMap({ id in desktops.first { $0.id == id } }) == nil {
            activeID = desktops.first?.id
        }
        onboarding = desktops.isEmpty
        account = TrustStore.loadAccount()
        loadPushPreferences()
        if !desktops.isEmpty {
            saved.keep(only: desktops.map(\.id))
            chats.keep(onlyDesktops: desktops.map(\.id))
            board.keep(only: desktops.map(\.id))
        }
        if !keepsChats { chats.removeAll() }
        loadSaved()
        networkMonitor.start(
            onSnapshot: { [weak self] snap in
                DispatchQueue.main.async {
                    MainActor.assumeIsolated {
                        self?.currentNetworkPath = snap
                    }
                }
            },
            onChange: { [weak self] change in
                DispatchQueue.main.async {
                    MainActor.assumeIsolated {
                        self?.handleNetworkChange(change)
                    }
                }
            }
        )
    }

    private(set) var pairingReview = PairingReview()
    /// Paired, but the safety number is not confirmed yet. RootView shows
    /// the question until it is answered.
    var unverified: TrustedDesktop? { desktops.first { pairingReview.holds($0.id) } }

    func finishPairing() {
        onboarding = false
        pairingReview.finish()
        saveSnapshot()
        noteNames()
        noteWaiting()
        mail.drain(self)
    }

    // MARK: what is kept for offline

    /// Shows what the phone saved of the desktop in front, until it answers.
    private func loadSaved() {
        guard snapshot == nil, let desk = active, !pairingReview.holds(desk.id), let kept = saved.load(desk) else { return }
        snapshot = kept.snapshot(of: desk)
        snapshotAt = kept.savedAt
        partial = true
        stale = true
    }

    private func saveSnapshot() {
        guard synced, let snapshot, let desk = active, !pairingReview.holds(desk.id) else { return }
        saved.save(snapshot, of: desk)
    }

    /// Whether conversations opened are kept for reading offline.
    var keepsChats: Bool { !defaults.bool(forKey: PhoneSetting.noOfflineChats) }

    func keepChats(_ on: Bool) {
        defaults.set(!on, forKey: PhoneSetting.noOfflineChats)
        guard on else { chats.removeAll(); return }
        for t in transcripts.all { t.saveAgain(); keepCopy(t) }
    }

    private func keepCopy(_ t: TaskTranscript) {
        guard keepsChats, let desk = active, !desk.isDemo, !pairingReview.holds(desk.id), let copy = t.copy(of: desk.publicKey) else { return }
        chats.save(copy, of: desk)
    }

    /// Whether a new conversation can be written now, to go out at once or
    /// when the computer is back.
    var canCompose: Bool {
        guard let active, snapshot != nil, !readOnly else { return false }
        return synced || (mail.ready && !active.isDemo)
    }

    // MARK: identity and trust

    var phoneName: String { identity?.deviceName ?? Self.storedName(defaults) }

    /// Takes effect on the next connection: the desktop learns the name from
    /// the handshake.
    func rename(_ name: String) {
        let n = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !n.isEmpty else { return }
        defaults.set(n, forKey: Self.nameKey)
        identity?.deviceName = n
    }

    private static func storedName(_ d: UserDefaults) -> String {
        if let n = d.string(forKey: nameKey), !n.isEmpty { return n }
        return UIDevice.current.userInterfaceIdiom == .pad ? String(localized: "我的 iPad") : String(localized: "我的 iPhone")
    }

    var active: TrustedDesktop? { activeID.flatMap { id in desktops.first { $0.id == id } } }

    var readOnly: Bool { snapshot?.readOnly ?? false }

    var online: Bool { if case .online = link { return true } else { return false } }

    /// Relayed control sessions only negotiate the dedicated screen stream.
    var activeRemoteSession: RemoteSession? { session }

    /// Opens a fresh control session using the normal direct-first policy.
    func openRemoteSession() async throws -> RemoteSession {
        guard let local = identity else { throw AlcoveError.refused(String(localized: "设备密钥未就绪")) }
        guard let desktop = active else { throw AlcoveError.refused(String(localized: "未选择已配对的电脑")) }
        if desktop.isDemo { throw AlcoveError.refused(String(localized: "演示模式不支持远程桌面")) }
        return try await Connector.connect(desktop, local: local).1
    }

    private static var desktopsURL: URL {
        let dir = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir.appendingPathComponent("desktops.json")
    }

    private func saveDesktops() {
        do {
            try TrustStore.encode(desktops).write(to: Self.desktopsURL, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        } catch {
            notice = String(localized: "保存已配对的电脑失败：\(error.localizedDescription)")
        }
    }

    private func remember(_ desk: TrustedDesktop) {
        if let i = desktops.firstIndex(where: { $0.id == desk.id }) {
            desktops[i] = desk
        } else {
            desktops.append(desk)
        }
        saveDesktops()
    }

    func acceptPairing(_ desk: TrustedDesktop, _ session: RemoteSession) throws {
        guard !desktops.contains(where: { $0.id == desk.id && $0.publicKey != desk.publicKey }) else {
            session.close()
            throw AlcoveError.refused(String(localized: "电脑公钥已更改。请先核实设备并处理旧电脑的草稿和待发送消息，再忘记旧电脑后配对。"))
        }
        remember(desk)
        select(desk.id, connect: false)
        attach(session, desk: desk, generation: generation)
    }

    /// Pairs with a desktop from its one-time code and switches to it.
    func pair(code: String) async throws {
        guard let identity else { throw AlcoveError.notConnected }
        let (desk, s) = try await Connector.pair(code: code.trimmingCharacters(in: .whitespacesAndNewlines), local: identity)
        try acceptPairing(desk, s)
        pairingReview.begin(desk.id)
    }

    /// Forgets a desktop on this phone. The desktop keeps trusting the phone
    /// until it is revoked there.
    func forget(_ id: String) {
        pairingReview.forget(id)
        mail.forget(id)
        saved.forget(id)
        chats.forget(id)
        board.forget(id)
        unfiltered.remove(id)
        let forgotten = desktops.first { $0.id == id }
        if let forgotten, !forgotten.isDemo, let identity, pushEnabled || pushRevocations.contains(id) {
            Task {
                do {
                    let (_, connection) = try await Connector.connect(forgotten, local: identity)
                    defer { connection.close() }
                    try await connection.registerPush(token: "")
                } catch {
                    notice = String(localized: "未能从电脑撤回推送；可以在电脑上撤销这部手机的配对。")
                }
            }
        }
        pushRevocations.remove(id)
        savePushRevocations()
        desktops.removeAll { $0.id == id }
        saveDesktops()
        if desktops.isEmpty { onboarding = true }
        if activeID == id {
            select(desktops.first?.id, connect: true)
        }
    }

    func select(_ id: String?, connect: Bool = true) {
        guard id != activeID || !connect else { return }
        for t in transcripts.all { keepCopy(t) }
        disconnect()
        activeID = id
        defaults.set(id, forKey: Self.activeKey)
        snapshot = nil
        snapshotAt = nil
        partial = false
        stale = false
        pending = PendingRequests()
        statuses = SessionStatuses()
        transcripts.removeAll()
        terminalInfos = [:]
        terminalInfoMarks = [:]
        terminalMirrors = [:]
        latestTerminalSnapshots = [:]
        buffers = [:]
        botMessages = [:]
        botArrivals = [:]
        botHasMore = []
        butlerStart = nil
        botLoading = []
        rooms = []
        roomPosts = [:]
        roomOutbox = [:]
        openRoom = nil
        roomPageID = nil
        roomsUnsupported = false
        roomsLoading = false
        roomHistoryLoading = []
        loadSaved()
        if connect { self.connect() }
    }

    // MARK: connection

    func connect() {
        guard let desk = active, let identity, foreground else { return }
        disconnect()
        let gen = generation
        connectionIssue = nil
        link = .connecting
        connectTask = Task {
            var failure: ConnectionIssue?
            do {
                let (updated, s) = try await Connector.connect(desk, local: identity) { issue in
                    failure = issue
                }
                guard !Task.isCancelled, gen == generation else { s.close(); return }
                var kept = updated
                kept.pairedAt = desk.pairedAt
                remember(kept)
                attach(s, desk: kept, generation: gen)
            } catch {
                guard !Task.isCancelled, gen == generation else { return }
                connectionIssue = failure ?? ConnectionIssue(error, phase: .dial)
                var rejected = false
                if case AlcoveError.rejected = error { rejected = true }
                var why = error.localizedDescription
                // A desktop paired for the local network only: say how to
                // reach it from outside rather than which address timed out.
                if !rejected, !(error is PunchFailure), !desk.reachableOutside { why = TrustedDesktop.lanOnlyHint }
                link = .offline(why, rejected: rejected)
                if !rejected { scheduleRetry(gen) }
            }
        }
    }

    /// Drops the session; the next connect starts a new generation so late
    /// callbacks of the old one are ignored.
    func disconnect() {
        alertTimer?.cancel()
        taskAlert = nil
        readingLatest = nil
        generation += 1
        connectTask?.cancel()
        connectTask = nil
        retry?.cancel()
        retry = nil
        refreshing?.cancel()
        session?.close()
        session = nil
        synced = false
        link = .idle
    }

    func setForeground(_ on: Bool) {
        if !on {
            mail.flush()
            for t in transcripts.all { keepCopy(t) }
        }
        foreground = on
        if on {
            mail.load()
            loadSaved() // It could not be read if the phone was locked.
            retryDelay = 1
            if let s = session, online {
                let gen = generation
                Task { [weak self] in
                    let alive = await s.ping(timeout: 4)
                    guard let self, gen == self.generation, self.foreground else { return }
                    if !alive {
                        self.connect()
                    }
                }
            } else if !online, link != .connecting {
                connect()
            }
            if pushEnabled { requestPushToken() }
            else if !pushRevocations.isEmpty { UIApplication.shared.unregisterForRemoteNotifications() }
            schedulePushSync()
        } else {
            // iOS suspends the app soon anyway; let the desktop know now.
            networkDebounce?.cancel()
            networkDebounce = nil
            disconnect()
        }
    }

    /// Reacts to network interface switches (e.g. LAN Wi-Fi <-> cellular) and
    /// connectivity loss. Debounced briefly so rapid intermediate states during
    /// Wi-Fi teardown + cellular activation collapse into a single reconnect.
    private func handleNetworkChange(_ change: NetworkPathChange) {
        networkDebounce?.cancel()
        guard foreground else { return }
        networkDebounce = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(250))
            guard let self, !Task.isCancelled, self.foreground else { return }
            guard let desk = self.active, !desk.isDemo else { return }
            switch change {
            case .none:
                break
            case .lost:
                if self.online || self.link == .connecting {
                    self.connectionIssue = ConnectionIssue(nil, phase: .networkLost, transport: self.session?.transport)
                    self.disconnect()
                    self.link = .offline(String(localized: "当前无网络连接"), rejected: false)
                }
            case .switched:
                if case .offline(_, rejected: true) = self.link { return }
                self.networkGeneration += 1
                self.retryDelay = 1
                self.connect()
            }
        }
    }

    private func scheduleRetry(_ gen: Int) {
        let delay = retryDelay
        retryDelay = min(retryDelay * 2, 30)
        retry = Task { [weak self] in
            try? await Task.sleep(for: .seconds(delay))
            guard let self, !Task.isCancelled, gen == self.generation, self.foreground else { return }
            self.connect()
        }
    }

    private func attach(_ s: RemoteSession, desk: TrustedDesktop, generation gen: Int) {
        session = s
        link = .online(s.transport)
        requestPushToken()
        schedulePushSync()
        retryDelay = 1
        s.onNotification { [weak self] n in
            // One FIFO queue keeps the desktop's order.
            DispatchQueue.main.async { MainActor.assumeIsolated { self?.handle(n, generation: gen) } }
        }
        s.onClose { [weak self] err in
            DispatchQueue.main.async { MainActor.assumeIsolated { self?.closed(err, generation: gen) } }
        }
        // Statuses and events may have been missed while away: take the
        // running sessions from the snapshot, reset cached terminal snapshots
        // (the desktop may have restarted), refold open tasks, and re-subscribe
        // any open raw terminal mirror views.
        latestTerminalSnapshots = [:]
        terminalInfoMarks = [:]
        for t in transcripts.all {
            t.gapped = true
            if isTerminal(t.workspaceID, t.sessionID) || t.sessionID.hasPrefix("term-") {
                t.resetForReload()
            }
        }
        for state in terminalMirrors.values {
            resubscribeTerminalMirror(state, on: s)
        }
        Task {
            await refresh()
            for t in transcripts.all { Task { await load(t) } }
        }
        Task { await syncAccount(s, desk: desk, generation: gen) }
        // Keep a working relay session in place. A direct session can pass
        // the E2EE handshake and still fail as soon as the first sustained
        // traffic reaches the NAT mapping. Replacing the relay in the
        // background turns that transient failure into a full reconnect loop.
        // Direct-only connections are still selected by Connector.open when
        // they win the initial race, and the explicit direct action remains
        // available to callers that require it.
    }

    private func closed(_ err: Error?, generation gen: Int) {
        guard gen == generation else { return }
        connectionIssue = ConnectionIssue(err, phase: .connected, transport: session?.transport)
        session = nil
        synced = false
        link = .offline(err?.localizedDescription ?? String(localized: "连接已断开"), rejected: false)
        generation += 1
        scheduleRetry(generation)
    }

    // MARK: mirrored state

    func refresh() async {
        guard let s = session else { return }
        let mark = statuses.mark, asked = pending.mark, termMark = terminalInfoClock
        do {
            let previous = snapshot?.taskAlerts.first?.id
            var snap = try await s.snapshot(withContactsFrom: snapshot)
            guard s === session else { return }
            // Preserve alerts delivered while this snapshot was in flight.
            let arrivals = (snapshot?.taskAlerts ?? []).prefix { $0.id != previous }
            let ids = Set(snap.taskAlerts.map(\.id))
            snap.taskAlerts = Array((arrivals.filter { !ids.contains($0.id) } + snap.taskAlerts).prefix(50))
            snapshot = snap
            snapshotAt = Date()
            synced = true
            stale = false
            partial = false
            saveSnapshot()
            noteNames()
            if let id = activeID {
                sendsOnce(id, snap.sendOnce)
                chats.keep(only: snap.tasks.values.flatMap { $0.map(\.id) } + (snap.terminalSessions ?? []).map(\.sessionId)
                    + transcripts.all.map(\.sessionID), of: id)
            }
            mail.drain(self)
            // Hole punching follows the desktop's switch, which comes with
            // every snapshot.
            if let desk = active {
                let updated = desk.withSignal(from: snap.settings)
                if updated.signalURL != desk.signalURL { remember(updated) }
            }
            var infos: [String: TerminalSessionInfo] = [:]
            for info in snap.terminalSessions ?? [] {
                infos[info.sessionId] = info
            }
            // Keep terminal updates pushed while this snapshot was in flight
            // so a stale snapshot never wipes newer flags such as needsTerminal.
            for (sid, existing) in terminalInfos where (terminalInfoMarks[sid] ?? 0) > termMark {
                infos[sid] = existing
            }
            terminalInfos = infos
            // If an actively watched exited mirror became alive again (desktop
            // clicked 继续 while the phone stayed on the raw screen), re-subscribe.
            for (sid, state) in terminalMirrors where !state.alive && !state.loading && infos[sid]?.alive == true {
                resubscribeTerminalMirror(state, on: s)
            }
            pending.apply(snap, mark: asked)
            noteWaiting()
            // A session that stopped unheard (the phone was away, or its
            // runtime exited mid-turn) shows as stopped, then as saved.
            for sid in statuses.reconcile(snap, mark: mark) {
                buffers[sid] = nil
                if let t = transcripts[sid] {
                    t.stopped()
                    t.gapped = true
                    Task { await load(t) }
                }
            }
            // The group chats change on the desktop too (remote.stateChanged
            // reason "rooms" comes through here): read them again with the
            // snapshot, and the open page's messages.
            await loadRooms()
            if let open = roomPageID { await loadRoomHistory(open) }
        } catch {
            report(error)
            // Until one arrives nothing can be sent.
            if s === session, !synced { scheduleRefresh(after: .seconds(8)) }
        }
    }

    /// Coalesces refreshes asked for by a burst of notifications.
    func scheduleRefresh(after delay: Duration = .milliseconds(400)) {
        refreshing?.cancel()
        refreshing = Task { [weak self] in
            try? await Task.sleep(for: delay)
            guard !Task.isCancelled else { return }
            await self?.refresh()
        }
    }

    // MARK: notifications

    private func handle(_ n: RemoteNotification, generation gen: Int) {
        guard gen == generation else { return }
        switch n {
        case .event(let e):
            route(e)
        case .botMessage(let push):
            upsertBotMessage(botID: push.botID, message: push.message)
        case .runtimeExit(let x):
            // Only its own conversations: another runtime of the same
            // folder may still be running subagents.
            for t in transcripts.all where t.runs(on: x.runtimeId, statuses) {
                t.exited()
            }
            // Its sessions stop without a status of their own: the
            // snapshot no longer lists them running (refresh settles them).
            scheduleRefresh()
        case .approvalNew(let a):
            if pending.opened(a) { nudge() }
            noteWaiting()
        case .approvalResolved(let id), .questionResolved(let id):
            pending.resolved(id)
            noteWaiting()
        case .questionNew(let q):
            if pending.opened(q) { nudge() }
            noteWaiting()
        case .taskAlert(let alert):
            guard snapshot?.taskAlerts.contains(where: { $0.id == alert.id }) != true else { return }
            snapshot?.taskAlerts.insert(alert, at: 0)
            if (snapshot?.taskAlerts.count ?? 0) > 50 { snapshot?.taskAlerts.removeLast() }
            guard foregroundAlerts.show(alert, muted: mutedAlerts, quiet: quietInApp) else { return }
            let message = String(alert.message.prefix(100))
            UIAccessibility.post(notification: .announcement, argument: message)
            let target = alert.target(on: activeID)
            guard !visibleInChat(target) else { return }
            alertTimer?.cancel()
            taskAlert = message
            taskAlertTarget = target
            alertTimer = Task { [weak self] in
                try? await Task.sleep(for: .seconds(7))
                if !Task.isCancelled { self?.taskAlert = nil }
            }
        case .stateChanged:
            scheduleRefresh()
        case .terminalUpdate(let u):
            let wasAlive = terminalInfos[u.sessionId]?.alive ?? false
            let wasStatus = terminalInfos[u.sessionId]?.status
            let wasNeeds = terminalInfos[u.sessionId]?.needsTerminal ?? false
            terminalInfoClock += 1
            terminalInfoMarks[u.sessionId] = terminalInfoClock
            terminalInfos[u.sessionId] = u.info
            statuses.note(u.sessionId, u.info.status)
            if u.info.needsTerminal == true && !wasNeeds {
                nudge()
            }
            if (u.info.needsTerminal == true) != wasNeeds { noteWaiting() }
            // Desktop resumed an exited session with the same sessionId (继续):
            // the previous Mirror watcher ended on exit, so re-subscribe now.
            if u.info.alive, let state = terminalMirrors[u.sessionId], (!wasAlive || !state.alive), !state.loading, let s = session {
                resubscribeTerminalMirror(state, on: s)
            }
            if let snap = u.snapshot {
                terminalSnapClock += 1
                latestTerminalSnapshots[u.sessionId] = (snap, u.info.alive, terminalSnapClock)
                if let t = transcripts[u.sessionId] {
                    t.applyTerminalSnapshot(snap, alive: u.info.alive, status: u.info.status)
                }
            } else if let t = transcripts[u.sessionId] {
                t.applyTerminalStatus(u.info.status, alive: u.info.alive)
            }
            if wasStatus != u.info.status {
                if u.info.status != "running", let t = transcripts[u.sessionId] { keepCopy(t) }
                scheduleRefresh()
            }
        case .terminalFrame(let f):
            terminalMirrors[f.sessionId]?.applyFrame(f)
        case .screenVideo, .screenAudio, .screenState, .screenPulse:
            break
        }
    }

    private func route(_ e: RuntimeEventPush) {
        let sid = TranscriptSession.sessionOf(e.params)
        // Checked first: an observed write on every streamed chunk would
        // redraw whatever reads statuses.
        if !e.runtimeID.isEmpty, !statuses.runs(sid, on: e.runtimeID) { statuses.ran(sid, on: e.runtimeID) }
        if e.method == "session.status" {
            let st = e.params["status"].string
            let was = statuses[sid]
            statuses.note(sid, st)
            if st != was { scheduleRefresh() } // a new task, a new title, a finished turn
            if st != "running", transcripts[sid] == nil {
                // The desktop saves the transcript at the end of a turn.
                let key = sid
                Task { [weak self] in
                    try? await Task.sleep(for: .seconds(10))
                    if self?.statuses[key] != "running" { self?.buffers[key] = nil }
                }
            }
        }
        if let t = transcripts[sid] {
            t.receive(e.method, e.params)
            if e.method == "session.status", !t.running { keepCopy(t) }
            if e.method == "session.status", !t.running, t.gapped {
                Task { [weak self] in
                    try? await Task.sleep(for: .milliseconds(800))
                    if let self { await self.load(t) }
                }
            }
            return
        }
        if isTaskSession(sid) {
            var b = buffers[sid] ?? []
            b.append((e.method, e.params))
            if b.count > 4000 { b.removeFirst(b.count - 4000) }
            buffers[sid] = b
            return
        }
        // A subagent's progress goes to the task that started it.
        for t in transcripts.all where t.workspaceID == e.workspaceID {
            if t.receive(e.method, e.params) { return }
        }
    }

    private func isTaskSession(_ id: String) -> Bool {
        id.hasPrefix("chat-") || id.hasPrefix("task-") || id.hasPrefix("main-") || id.hasPrefix("term-")
    }

    // MARK: transcripts

    func transcript(workspace ws: String, session sid: String) -> TaskTranscript {
        clearDelivered(session: sid)
        if let t = transcripts[sid] {
            transcripts.use(t, id: sid)
            return t
        }
        let t = TaskTranscript(workspaceID: ws, sessionID: sid)
        t.fetch = { [weak self] before in
            try await self?.session?.transcript(workspaceID: ws, taskID: sid, limit: TranscriptResponse.page + 1, before: before)
        }
        t.reload = { [weak self, weak t] in if let t { await self?.load(t) } }
        t.callsLive = { [weak self] in
            TranscriptSession.callsLive(alive: self?.terminalInfos[sid]?.alive ?? false, status: self?.terminalInfos[sid]?.status)
        }
        if keepsChats, let desk = active, !desk.isDemo, let copy = chats.load(desk, workspace: ws, session: sid) { t.show(copy) }
        transcripts.use(t, id: sid)
        transcripts.trim { $0.running }
        Task { await load(t) }
        return t
    }

    /// Restores the desktop's saved transcript, then folds what arrived
    /// since. Events during the fetch queue on the transcript.
    func load(_ t: TaskTranscript) async {
        guard let s = session else { return }
        let snapMark = terminalSnapClock
        let token = t.beginLoad()
        do {
            let r = try await s.transcript(workspaceID: t.workspaceID, taskID: t.sessionID, limit: t.limit, etag: t.etag)
            // A load started after this one answers instead, even if this
            // answer comes last; its events stay buffered for it.
            guard s === session, t.isCurrentLoad(token) else { return }
            let pending = buffers.removeValue(forKey: t.sessionID) ?? []
            let alive = terminalInfos[t.sessionID]?.alive ?? false
            // Only let a pushed terminal snapshot beat the RPC response if it
            // arrived while this fetch was in flight (clock > snapMark).
            let liveSnap = latestTerminalSnapshots[t.sessionID]
            let useLive = liveSnap != nil && liveSnap!.clock > snapMark && (!r.found || liveSnap!.snap.seq >= r.snapshot.seq)
            let chosen = useLive ? liveSnap!.snap : (r.found ? r.snapshot : nil)
            let unchanged = !useLive && r.unchanged == true
            let liveStatus = terminalInfos[t.sessionID]?.status ?? statuses[t.sessionID]
            // Replaces what is shown only when at least as new, or right
            // after a reconnect (resetForReload): a terminal's sequence goes
            // on across desktop restarts (seeded from conversation.json).
            t.finishLoad(token, saved: chosen, at: useLive ? 0 : r.first, etag: useLive ? nil : r.etag, unchanged: unchanged,
                         buffered: pending, status: liveStatus, alive: alive)
            keepCopy(t)
        } catch {
            t.failLoad(token, error.localizedDescription)
        }
    }

    /// Starts watching a terminal session's raw VT frames (read-only Mirror).
    func startWatchingTerminal(workspace ws: String, session sid: String) -> TerminalMirrorState {
        let state = TerminalMirrorState(workspaceID: ws, sessionID: sid)
        terminalMirrors[sid] = state
        guard let s = session else {
            state.fail(String(localized: "尚未连接到电脑"))
            return state
        }
        resubscribeTerminalMirror(state, on: s)
        return state
    }

    private func resubscribeTerminalMirror(_ state: TerminalMirrorState, on s: RemoteSession) {
        let gen = state.beginWatch()
        let mark = terminalInfoClock
        let ws = state.workspaceID
        let sid = state.sessionID
        let watching = s.watchTerminal(workspaceID: ws, sessionID: sid, watch: true)
        Task { [weak self] in
            do {
                let res = try await watching.value
                guard let self, self.session === s, self.terminalMirrors[sid] === state else { return }
                state.applyInitial(res, gen: gen)
                if !res.alive, (self.terminalInfoMarks[sid] ?? 0) > mark, self.terminalInfos[sid]?.alive == true {
                    self.resubscribeTerminalMirror(state, on: s)
                }
            } catch {
                guard let self, self.session === s, self.terminalMirrors[sid] === state else { return }
                state.fail(error.localizedDescription, gen: gen)
            }
        }
    }

    /// Stops watching a terminal session's raw VT frames so desktop frees the Mirror.
    func stopWatchingTerminal(workspace ws: String, session sid: String) {
        terminalMirrors[sid] = nil
        // Sent at once, after any watch still waiting on its answer.
        _ = session?.watchTerminal(workspaceID: ws, sessionID: sid, watch: false)
    }

    func report(_ error: Error) {
        notice = error.localizedDescription
    }
}
