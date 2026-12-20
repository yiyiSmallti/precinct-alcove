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

    var taskAlert: String?
    private var alertTimer: Task<Void, Never>?

    private(set) var identity: DeviceIdentity?
    private(set) var desktops: [TrustedDesktop] = []
    private(set) var activeID: String?
    let mail = MobileMail()
    private(set) var connectionEvents: [ConnectionEvent] = []
    private var connectionIssue: ConnectionIssue?
    private(set) var link: Link = .idle {
        didSet {
            if case .offline = link { stale = true }
            guard oldValue != link, let desk = active else { return }
            connectionEvents.append(ConnectionEvent(desktop: desk.deviceName, link: link, issue: connectionIssue))
            if connectionEvents.count > 150 { connectionEvents.removeFirst() }
        }
    }
    private(set) var snapshot: RemoteSnapshot?
    /// The snapshot came over the present link. Until it has, new messages
    /// wait in the outbox, for the projects shown may be gone.
    private(set) var synced = false
    /// The computer could not be reached since the snapshot was taken.
    private(set) var stale = false
    /// The snapshot is what the phone saved: projects and titles only.
    private(set) var partial = false
    private(set) var snapshotAt: Date?
    private let saved = DesktopCache(folder: URL.applicationSupportDirectory.appending(path: "Desktops"))
    private(set) var pending = PendingRequests()
    var approvals: [PendingApproval] { pending.approvals }
    /// Panel tasks waiting on the user: a start to confirm, a question to answer (ADR 0019).
    var panelWaiting: [PanelTask] { (snapshot?.panelTasks ?? []).filter { $0.waitsOnUser } }
    /// Bots whose home is the active desktop (ADR 0012).
    var bots: [BotSummary] { snapshot?.bots ?? [] }
    private(set) var botMessages: [String: [BotMessage]] = [:]
    private(set) var botLoading: Set<String> = []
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
    private(set) var account: PhoneAccount?
    /// Why the desktop in front has not handed the account over (shown
    /// while the phone has none).
    private(set) var accountHint: String?
    /// The account's desktops online now, from the last look in its group.
    private(set) var myComputers: [AccountGroup.Member] = []
    private(set) var myComputersLoaded = false
    private(set) var myComputersBusy = false
    private(set) var myComputersError: String?
    private(set) var joining: String?

    private var session: RemoteSession?
    private(set) var pushEnabled = false
    private(set) var pushBusy = false
    private(set) var pushStatus = ""
    private var pushRequested = false
    private var pushToken: String?
    private var pushSync: Task<Void, Never>?
    private var pushSyncDirty = false
    private var pushRevocations = Set<String>()
    private(set) var mutedAlerts = AlertCategory.muted()
    /// Computers too old to leave out the muted categories.
    private var unfiltered = Set<String>()
    @ObservationIgnored private var foregroundAlerts = ForegroundAlerts()
    private static let globalPushKey = "alcove.pushEnabled"
    private static let pushRevocationsKey = "alcove.pushRevocations"

    /// An old opt-in was for one computer only. Do not silently widen it.
    private func loadPushPreferences() {
        pushEnabled = defaults.bool(forKey: Self.globalPushKey)
        pushRevocations = Set(defaults.stringArray(forKey: Self.pushRevocationsKey) ?? [])
        for desk in desktops {
            let key = "pushEnabled." + desk.id
            if !pushEnabled && defaults.bool(forKey: key) { pushRevocations.insert(desk.id) }
            defaults.removeObject(forKey: key)
        }
        savePushRevocations()
    }

    private func savePushRevocations() {
        defaults.set(pushRevocations.sorted(), forKey: Self.pushRevocationsKey)
    }

    func changePush(_ enable: Bool) async {
        guard !pushBusy, enable != pushEnabled else { return }
        pushStatus = ""
        if enable {
            pushBusy = true
            defer { pushBusy = false }
            do {
                guard try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) else {
                    pushStatus = String(localized: "请在 iPhone 的系统设置中允许 AlcoveGO 发送通知。")
                    return
                }
            } catch {
                pushStatus = String(localized: "未能请求系统通知权限。")
                return
            }
            pushEnabled = true
            defaults.set(true, forKey: Self.globalPushKey)
            requestPushToken()
        } else {
            pushEnabled = false
            defaults.set(false, forKey: Self.globalPushKey)
            pushRequested = false
            pushToken = nil
            UIApplication.shared.unregisterForRemoteNotifications()
            pushRevocations.formUnion(desktops.filter { !$0.isDemo }.map(\.id))
            savePushRevocations()
            schedulePushSync()
        }
    }

    func setAlerts(_ category: AlertCategory, on: Bool) {
        if on { mutedAlerts.remove(category) } else { mutedAlerts.insert(category) }
        AlertCategory.mute(mutedAlerts)
        if pushEnabled { schedulePushSync() }
    }

    /// Paired computers that push every category whatever is chosen here.
    var unfilteredNames: [String] { desktops.filter { unfiltered.contains($0.id) }.map(\.deviceName) }

    private var quietInApp: Bool { defaults.bool(forKey: PhoneSetting.quietInApp) }

    /// Whether a push that arrived with the app open shows.
    func showsPush(_ message: String) -> Bool { foregroundAlerts.showPush(message, quiet: quietInApp) }

    /// Something new waits on the user.
    private func nudge() {
        guard !quietInApp, !mutedAlerts.contains(.needsYou) else { return }
        UINotificationFeedbackGenerator().notificationOccurred(.warning)
    }

    /// Sends this phone a notification of its own; returns why it cannot.
    func testAlert() async -> String? {
        let center = UNUserNotificationCenter.current()
        guard (try? await center.requestAuthorization(options: [.alert, .sound])) == true else {
            return String(localized: "请在 iPhone 的系统设置中允许 AlcoveGO 发送通知。")
        }
        let content = UNMutableNotificationContent()
        content.title = "AlcoveGO"
        content.body = String(localized: "这是一条测试通知")
        content.sound = .default
        do {
            try await center.add(UNNotificationRequest(identifier: PushDelegate.testID, content: content, trigger: nil))
            return nil
        } catch { return error.localizedDescription }
    }

    private func requestPushToken() {
        guard foreground, pushEnabled, !pushRequested, pushToken == nil else { return }
        pushRequested = true
        UIApplication.shared.registerForRemoteNotifications()
    }

    func receivedPushToken(_ token: String?) {
        guard pushRequested, pushEnabled else { return }
        pushRequested = false
        guard let token else {
            pushStatus = String(localized: "无法注册 Apple 推送，请检查网络和应用签名。")
            return
        }
        pushToken = token
        schedulePushSync()
    }

    /// Use short, authenticated sessions to register other paired computers
    /// without changing the one selected for live mirroring.
    private func schedulePushSync() {
        pushSyncDirty = true
        guard foreground, pushSync == nil, pushEnabled ? pushToken != nil : !pushRevocations.isEmpty else { return }
        pushSync = Task { [weak self] in await self?.syncPushSubscriptions() }
    }

    private func syncPushSubscriptions() async {
        defer { pushSync = nil }
        guard let identity else { return }
        while foreground && pushSyncDirty {
            pushSyncDirty = false
            let enable = pushEnabled
            guard let token = enable ? pushToken : "" else { break }
            let targets = PushSubscriptionPlan.targets(desktops, enabled: enable, pendingRevocations: pushRevocations)
            var successes = 0
            for desk in targets {
                guard foreground, pushEnabled == enable else { break }
                guard desktops.contains(where: { $0.id == desk.id }) else { continue }
                do {
                    let reuse = activeID == desk.id && session?.isOpen == true ? session : nil
                    let connection: RemoteSession
                    if let reuse { connection = reuse }
                    else { connection = try await Connector.connect(desk, local: identity).1 }
                    defer { if reuse == nil { connection.close() } }
                    guard foreground, pushEnabled == enable else { break }
                    guard desktops.contains(where: { $0.id == desk.id }) else { continue }
                    // The desktop enforces full trust and a configured provider.
                    let filters = try await connection.registerPush(token: token, muted: mutedAlerts)
                    if enable, !filters { unfiltered.insert(desk.id) } else { unfiltered.remove(desk.id) }
                    if enable && !desktops.contains(where: { $0.id == desk.id }) {
                        try? await connection.registerPush(token: "")
                        continue
                    }
                    successes += 1
                    if !enable {
                        pushRevocations.remove(desk.id)
                        savePushRevocations()
                    }
                } catch {
                    // Keep other computers independent. Failed revocations
                    // retry on the next foreground or network reconnect.
                }
            }
            guard foreground, pushEnabled == enable else { continue }
            if enable {
                let missed = targets.count - successes
                pushStatus = missed > 0 ? String(localized: "已登记 \(successes) 台，\(missed) 台尚未登记。重新打开 App 时会重试。") : String(localized: "已在 \(successes) 台电脑登记。")
            } else {
                pushStatus = pushRevocations.isEmpty ? "" : String(localized: "已在手机关闭；离线电脑会在重新连通时清除登记。")
            }
        }
    }
    private var transcripts: [String: TaskTranscript] = [:]
    private(set) var terminalInfos: [String: TerminalSessionInfo] = [:]
    private var terminalInfoClock = 0
    private var terminalInfoMarks: [String: Int] = [:]
    private var terminalMirrors: [String: TerminalMirrorState] = [:]
    @ObservationIgnored private var terminalInputs: [String: TerminalInputQueue] = [:]
    private var terminalSnapClock = 0
    private var latestTerminalSnapshots: [String: (snap: TranscriptSnapshot, alive: Bool, clock: Int)] = [:]
    /// Events of sessions nobody opened yet, so opening one mid-turn still
    /// shows the turn so far. The saved transcript plus these, deduplicated
    /// by seq, is the whole conversation.
    private var buffers: [String: [(String, JSONValue)]] = [:]
    private var generation = 0
    private var connectTask: Task<Void, Never>?
    /// Looks for a direct way while the session is relayed.
    private var seeking: Task<Void, Never>?
    private var retry: Task<Void, Never>?
    private var retryDelay: Double = 1
    private var refreshing: Task<Void, Never>?
    private var foreground = true
    private let networkMonitor = NetworkPathMonitor()
    private var networkDebounce: Task<Void, Never>?
    /// Incremented whenever the device switches to a new usable network path
    /// (e.g. LAN Wi-Fi <-> cellular) so views holding their own direct session
    /// (such as RemoteDesktopView) can re-establish it immediately.
    private(set) var networkGeneration = 0
    /// Latest system network path snapshot reported by NWPathMonitor.
    private(set) var currentNetworkPath: NetworkPathSnapshot?

    private let defaults = UserDefaults.standard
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
        if !desktops.isEmpty { saved.keep(only: desktops.map(\.id)) }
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

    /// Returns the active session only if it is already direct (LAN/UPnP) or
    /// P2P-punched — never a relayed session.
    var activeDirectSession: RemoteSession? {
        guard let s = session, s.transport.isDirectOrPunched else { return nil }
        return s
    }

    /// Opens a fresh session strictly over direct TCP or P2P-punched QUIC,
    /// without ever falling back to a relay.
    func openDirectOnlySession() async throws -> RemoteSession {
        guard let local = identity else { throw AlcoveError.refused(String(localized: "设备密钥未就绪")) }
        guard let desktop = active else { throw AlcoveError.refused(String(localized: "未选择已配对的电脑")) }
        if desktop.isDemo { throw AlcoveError.refused(String(localized: "演示模式不支持远程桌面")) }
        return try await Connector.connectDirectOnly(local: local, to: desktop, account: account)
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

    private func acceptPairing(_ desk: TrustedDesktop, _ session: RemoteSession) throws {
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
        disconnect()
        activeID = id
        defaults.set(id, forKey: Self.activeKey)
        snapshot = nil
        snapshotAt = nil
        partial = false
        stale = false
        pending = PendingRequests()
        statuses = SessionStatuses()
        transcripts = [:]
        terminalInfos = [:]
        terminalInfoMarks = [:]
        terminalMirrors = [:]
        latestTerminalSnapshots = [:]
        buffers = [:]
        botMessages = [:]
        botLoading = []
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
        seeking?.cancel()
        seeking = nil
        alertTimer?.cancel()
        taskAlert = nil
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
        if !on { mail.flush() }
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
        for t in transcripts.values {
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
            for t in transcripts.values { Task { await load(t) } }
        }
        Task { await syncAccount(s, desk: desk, generation: gen) }
        if s.transport.isRelayed { seekDirect(s, generation: gen) }
    }

    /// Tries in the background to replace the relayed session s by a direct
    /// one. The relay keeps working until the direct session is open and
    /// nothing sent over the relay waits for its answer, so no action is cut
    /// off; then the views reload as after a reconnect.
    private func seekDirect(_ s: RemoteSession, generation gen: Int) {
        seeking?.cancel()
        seeking = Task { [weak self] in
            for delay in Connector.directRetries {
                try? await Task.sleep(for: .seconds(delay))
                guard let self, !Task.isCancelled, gen == self.generation,
                      let local = self.identity, let desk = self.active else { return }
                let direct: RemoteSession
                do {
                    direct = try await Connector.connectDirectOnly(local: local, to: desk)
                } catch {
                    if case AlcoveError.rejected = error { return }
                    continue
                }
                while !Task.isCancelled, gen == self.generation, direct.isOpen, !s.isIdle {
                    try? await Task.sleep(for: .milliseconds(100))
                }
                guard !Task.isCancelled, gen == self.generation, var kept = self.active else {
                    direct.close()
                    return
                }
                guard direct.isOpen else { continue }
                if !direct.peer.directAddrs.isEmpty { kept.directAddrs = direct.peer.directAddrs }
                self.remember(kept)
                // Late callbacks of the relayed session are ignored.
                self.generation += 1
                self.attach(direct, desk: kept, generation: self.generation)
                s.retire()
                return
            }
        }
    }

    // MARK: the account

    /// Picks up the account if the desktop in front was told to hand it to
    /// this phone, and drops it if the desktop that handed it took it back.
    private func syncAccount(_ s: RemoteSession, desk: TrustedDesktop, generation gen: Int) async {
        guard let identity, let g = try? await s.accountGrant(), gen == generation else { return }
        if let a = PhoneAccount(g, from: desk, local: identity) {
            if a != account {
                try? TrustStore.saveAccount(a)
                account = a
            }
            accountHint = nil
        } else {
            if !g.granted, account?.grantedBy == desk.id {
                TrustStore.deleteAccount()
                account = nil
                myComputers = []
            }
            accountHint = g.reason
        }
    }

    /// Lists the account's desktops online now.
    func findMyComputers() async {
        guard let account, !myComputersBusy else { return }
        guard let signal = account.signalURL, !signal.isEmpty else {
            myComputersError = String(localized: "交出账号的电脑「\(account.grantedByName)」没打开「通过 Alcove 服务从外网连接」")
            return
        }
        guard !account.groupSecrets.isEmpty else {
            myComputersError = String(localized: "这个账号暂时不能在外网找到其他电脑：在「\(account.grantedByName)」上收回再重新把账号交给这部手机试试")
            return
        }
        myComputersBusy = true
        defer { myComputersBusy = false }
        do {
            myComputers = try await AccountGroup.list(signalURL: signal, secrets: account.groupSecrets)
            myComputersError = nil
        } catch {
            myComputersError = error.localizedDescription
        }
        myComputersLoaded = true
    }

    func isPaired(_ m: AccountGroup.Member) -> Bool {
        desktops.contains { $0.id == m.deviceID && $0.publicKey == m.publicKey }
    }

    /// Connects to one of the account's desktops: one already paired is
    /// just selected; another is joined on the account and then kept.
    @discardableResult
    func join(_ m: AccountGroup.Member) async -> Bool {
        if isPaired(m) {
            select(m.deviceID)
            return true
        }
        guard let identity, let account, joining == nil else { return false }
        joining = m.deviceID
        defer { joining = nil }
        do {
            let (desk, s) = try await Connector.join(m, account: account, local: identity)
            try acceptPairing(desk, s)
            return true
        } catch {
            notice = String(localized: "连接「\(m.name)」失败：\(error.localizedDescription)")
            return false
        }
    }

    /// Forgets the account on this phone. Desktops that accepted the phone
    /// keep trusting it until it is removed there.
    func forgetAccount() {
        TrustStore.deleteAccount()
        account = nil
        myComputers = []
        myComputersLoaded = false
    }

    private func closed(_ err: Error?, generation gen: Int) {
        guard gen == generation else { return }
        seeking?.cancel()
        seeking = nil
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
            var snap = try await s.snapshot()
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
        } catch {
            report(error)
            // Until one arrives nothing can be sent.
            if s === session, !synced { scheduleRefresh(after: .seconds(8)) }
        }
    }

    /// Coalesces refreshes asked for by a burst of notifications.
    private func scheduleRefresh(after delay: Duration = .milliseconds(400)) {
        refreshing?.cancel()
        refreshing = Task { [weak self] in
            try? await Task.sleep(for: delay)
            guard !Task.isCancelled else { return }
            await self?.refresh()
        }
    }

    /// The agent's name from the desktop's SOUL.md (Index unless renamed).
    var agentName: String {
        let n = snapshot?.soul?.name.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return n.isEmpty ? "Index" : n
    }

    /// The workspace of conversations outside a project (最近会话).
    /// The desktop's default folder; nil when it has none (an empty id).
    var scratchID: String? { snapshot?.scratchId.flatMap { $0.isEmpty ? nil : $0 } }

    /// The workspaces but 最近会话's, by name.
    var projects: [Workspace] { workspaces.filter { $0.id != scratchID } }

    /// Conversations running now, newest first, across all workspaces.
    var runningConversations: [(workspace: String, task: TaskMeta)] {
        guard let snap = snapshot else { return [] }
        return snap.tasks.flatMap { ws, ts in ts.filter { isRunning($0.id) }.map { (ws, $0) } }
            .sorted { ($0.task.updatedAt ?? .distantPast) > ($1.task.updatedAt ?? .distantPast) }
    }

    /// The conversations that moved last, across all workspaces: running
    /// ones first, then by when they last moved.
    func recentConversations(limit: Int) -> [(workspace: String, task: TaskMeta)] {
        guard let snap = snapshot else { return [] }
        let all = snap.tasks.flatMap { ws, ts in ts.map { (workspace: ws, task: $0) } }
        return Array(all.sorted { a, b in
            let ra = isRunning(a.task.id), rb = isRunning(b.task.id)
            if ra != rb { return ra }
            return (a.task.updatedAt ?? .distantPast) > (b.task.updatedAt ?? .distantPast)
        }.prefix(limit))
    }

    /// Where a conversation is, as the phone names it.
    func place(_ ws: String) -> String {
        ws == scratchID ? String(localized: "默认文件夹") : workspace(ws)?.name ?? ""
    }

    /// Whether a conversation waits on the user (an approval, a question, or
    /// a terminal session waiting on TUI input).
    func waiting(_ sessionID: String) -> Bool {
        approvals.contains { $0.request.sessionId == sessionID }
            || questions.contains { $0.request.sessionId == sessionID }
            || terminalInfos[sessionID]?.needsTerminal == true
    }

    func terminalInfo(_ sessionID: String) -> TerminalSessionInfo? {
        terminalInfos[sessionID]
    }

    func isTerminal(_ ws: String, _ sessionID: String) -> Bool {
        task(ws, sessionID)?.isTerminal == true || terminalInfos[sessionID] != nil
    }

    func terminalTitle(_ ws: String, _ sessionID: String) -> String {
        if let info = terminalInfos[sessionID] { return info.programTitle }
        if let meta = task(ws, sessionID)?.terminal { return meta.programTitle }
        return String(localized: "终端")
    }

    var workspaces: [Workspace] {
        guard let snap = snapshot else { return [] }
        // 最近会话 (tasks outside a project) first, then the rest by name.
        return snap.workspaces.sorted { a, b in
            if (a.id == snap.scratchId) != (b.id == snap.scratchId) { return a.id == snap.scratchId }
            return a.name.localizedStandardCompare(b.name) == .orderedAscending
        }
    }

    func workspace(_ id: String) -> Workspace? { snapshot?.workspaces.first { $0.id == id } }

    func tasks(in ws: String) -> [TaskMeta] {
        (snapshot?.tasks[ws] ?? []).sorted { ($0.updatedAt ?? .distantPast) > ($1.updatedAt ?? .distantPast) }
    }

    func task(_ ws: String, _ id: String) -> TaskMeta? { snapshot?.tasks[ws]?.first { $0.id == id } }

    func isRunning(_ sessionID: String) -> Bool {
        if let info = terminalInfos[sessionID] {
            return info.status == "running"
        }
        return transcripts[sessionID]?.running ?? (statuses[sessionID] == "running")
    }

    var runtimes: [RuntimeInfo] { snapshot?.runningRuntimes ?? [] }

    var providers: [RuntimeProvider] { (snapshot?.availableRuntimes ?? []).filter { $0.ready } }

    /// The workspace a runtime works in, by its directory.
    func workspace(of r: RuntimeInfo) -> Workspace? {
        snapshot?.workspaces.first { $0.dir == r.key.Cwd } ?? snapshot?.workspaces.first { r.key.Cwd.hasPrefix($0.dir + "/") }
    }

    func runtimeTitle(_ kind: String) -> String {
        snapshot?.availableRuntimes?.first { $0.kind == kind }?.title ?? kind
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
            for t in transcripts.values where t.runs(on: x.runtimeId, statuses) {
                t.exited()
            }
            // Its sessions stop without a status of their own: the
            // snapshot no longer lists them running (refresh settles them).
            scheduleRefresh()
        case .approvalNew(let a):
            if pending.opened(a) { nudge() }
        case .approvalResolved(let id), .questionResolved(let id):
            pending.resolved(id)
        case .questionNew(let q):
            if pending.opened(q) { nudge() }
        case .taskAlert(let alert):
            guard snapshot?.taskAlerts.contains(where: { $0.id == alert.id }) != true else { return }
            snapshot?.taskAlerts.insert(alert, at: 0)
            if (snapshot?.taskAlerts.count ?? 0) > 50 { snapshot?.taskAlerts.removeLast() }
            guard foregroundAlerts.show(alert, muted: mutedAlerts, quiet: quietInApp) else { return }
            let message = String(alert.message.prefix(100))
            alertTimer?.cancel()
            taskAlert = message
            UIAccessibility.post(notification: .announcement, argument: message)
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
                scheduleRefresh()
            }
        case .terminalFrame(let f):
            terminalMirrors[f.sessionId]?.applyFrame(f)
        case .screenVideo, .screenAudio, .screenState:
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
        for t in transcripts.values where t.workspaceID == e.workspaceID {
            if t.receive(e.method, e.params) { return }
        }
    }

    private func isTaskSession(_ id: String) -> Bool {
        id.hasPrefix("chat-") || id.hasPrefix("task-") || id.hasPrefix("main-") || id.hasPrefix("term-")
    }

    // MARK: transcripts

    func transcript(workspace ws: String, session sid: String) -> TaskTranscript {
        if let t = transcripts[sid] { return t }
        let t = TaskTranscript(workspaceID: ws, sessionID: sid)
        transcripts[sid] = t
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
            let r = try await s.transcript(workspaceID: t.workspaceID, taskID: t.sessionID)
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
            let liveStatus = terminalInfos[t.sessionID]?.status ?? statuses[t.sessionID]
            // Replaces what is shown only when at least as new, or right
            // after a reconnect (resetForReload): a terminal's sequence goes
            // on across desktop restarts (seeded from conversation.json).
            t.finishLoad(token, saved: chosen, buffered: pending, status: liveStatus, alive: alive)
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

    // MARK: actions

    func live() throws -> RemoteSession {
        guard let s = session else { throw AlcoveError.notConnected }
        return s
    }

    /// Starts a task (sessionID nil) or sends a follow-up. Returns the
    /// session the message went to.
    @discardableResult
    func send(workspace ws: String, session sid: String?, text: String, runtimeKind: String? = nil, permission: String? = nil) async throws -> String {
        let r = try await live().send(workspaceID: ws, sessionID: sid, text: text, runtimeKind: runtimeKind, permission: permission)
        if transcripts[r.sessionId] == nil {
            _ = transcript(workspace: r.workspaceId, session: r.sessionId)
        }
        scheduleRefresh()
        return r.sessionId
    }

    /// The tier new tasks get on the desktop.
    var defaultPermission: String { settings?.defaultPermission ?? Permission.workspace }

    /// Whether a new conversation of kind ("" the desktop's default) runs on Index.
    func runsOnIndex(_ kind: String) -> Bool {
        let k = kind.isEmpty ? (settings?.defaultRuntime ?? "") : kind
        return k.isEmpty || k == Permission.indexKind
    }

    /// Changes a task's permission tier or Index mode on the desktop; an
    /// Index session running there takes it from its next tool call.
    func setPermission(workspace ws: String, task id: String, to tier: String) async {
        if var snap = snapshot, let i = snap.tasks[ws]?.firstIndex(where: { $0.id == id }) {
            snap.tasks[ws]?[i].permission = tier == Permission.workspace ? nil : tier
            snapshot = snap
        }
        do { try await live().setPermission(workspaceID: ws, taskID: id, permission: tier) } catch { report(error) }
        await refresh()
    }

    func cancel(workspace ws: String, session sid: String) async {
        do { _ = try await live().cancel(workspaceID: ws, sessionID: sid) } catch { report(error) }
    }

    /// Types into a terminal session as its keyboard would. Keys go in the
    /// order typed, one send at a time (see TerminalInputQueue); a send that
    /// fails drops what was queued behind it and says why.
    func typeIntoTerminal(workspace ws: String, session sid: String, _ data: Data) {
        let queue: TerminalInputQueue
        if let q = terminalInputs[sid] {
            queue = q
        } else {
            queue = TerminalInputQueue(send: { [weak self] data in
                guard let self else { return }
                let s = try await self.live()
                try await s.terminalInput(workspaceID: ws, sessionID: sid, data: data)
            }, onError: { [weak self] error in
                Task { @MainActor in self?.report(error) }
            })
            terminalInputs[sid] = queue
        }
        Task { await queue.enqueue(data) }
    }

    /// Opens again a terminal session whose program exited, as the
    /// desktop's 继续 button does.
    func resumeTerminal(workspace ws: String, session sid: String) async {
        do {
            try await live().resumeTerminal(workspaceID: ws, sessionID: sid)
        } catch {
            report(error)
        }
        await refresh()
    }

    func answer(_ a: PendingApproval, allow: Bool) async {
        do {
            try await live().answerApproval(requestID: a.id, outcome: allow ? "allowed-once" : "rejected")
            pending.resolved(a.id)
        } catch {
            report(error)
        }
    }

    /// A task's changes and the comments on them (ADR 0018, 0019).
    func diff(workspace: String, task: String) async throws -> (TaskDiff, [ReviewComment]) {
        let r = try live()
        let d = try await r.diff(workspaceID: workspace, taskID: task)
        let cs = try await r.reviewList(workspaceID: workspace, taskID: task)
        return (d, cs)
    }

    /// Adds comments and sends every unsent one to the task's agent.
    func sendReview(workspace: String, task: String, add: [ReviewComment]) async -> [ReviewComment]? {
        do {
            let cs = try await live().reviewSend(workspaceID: workspace, taskID: task, add: add)
            scheduleRefresh()
            return cs
        } catch {
            report(error)
            return nil
        }
    }

    /// A panel task's button, as the desktop panel presses it.
    func press(_ t: PanelTask, _ a: PanelAction) async {
        do {
            try await live().taskAction(plugin: t.plugin, id: t.id, action: a.id)
            scheduleRefresh()
        } catch {
            report(error)
        }
    }

    func answer(_ q: PendingQuestion, _ answers: [QuestionAnswer]) async -> Bool {
        do {
            try await live().answerQuestion(requestID: q.id, answers: answers)
            pending.resolved(q.id)
            return true
        } catch {
            report(error)
            return false
        }
    }

    func stop(_ r: RuntimeInfo) async {
        do {
            try await live().stopRuntime(r.key)
            scheduleRefresh()
        } catch {
            report(error)
        }
    }

    // MARK: bots (ADR 0012)

    func bot(id: String) -> BotSummary? { bots.first { $0.id == id } }

    func upsertBotMessage(botID: String, message: BotMessage) {
        var list = botMessages[botID] ?? []
        if let i = list.firstIndex(where: { $0.id == message.id }) {
            list[i] = message
        } else {
            list.append(message)
        }
        botMessages[botID] = list
    }

    func loadBotHistory(_ botID: String) async {
        guard let s = session, !botLoading.contains(botID) else { return }
        let desk = activeID
        botLoading.insert(botID)
        defer { botLoading.remove(botID) }
        do {
            let res = try await s.botHistory(botID: botID)
            // The same desktop's answer holds after its session was replaced.
            guard desk == activeID else { return }
            var merged = res.messages
            for existing in botMessages[botID] ?? [] where !merged.contains(where: { $0.id == existing.id }) {
                merged.append(existing)
            }
            botMessages[botID] = merged
        } catch {
            // Older desktop without remote.bot.history: keep any live pushed messages.
        }
    }

    func sendToBot(_ botID: String, text: String) async -> Bool {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return false }
        let id = UUID().uuidString
        let now = Date()
        upsertBotMessage(botID: botID, message: BotMessage(id: id, from: "me", kind: "message", text: trimmed, ts: now, status: "queued"))
        do {
            try await live().botSend(botID: botID, id: id, text: trimmed, ts: now)
            upsertBotMessage(botID: botID, message: BotMessage(id: id, from: "me", kind: "message", text: trimmed, ts: now, status: "sent"))
            return true
        } catch {
            report(error)
            return false
        }
    }

    // MARK: projects and desktop settings

    var settings: DesktopSettings? { snapshot?.settings }
    var credentials: [CredentialInfo] { snapshot?.credentials ?? [] }
    var models: [ModelChoice] { snapshot?.models ?? [] }
    /// The model tasks run on, as the desktop picks it.
    var currentModel: ModelChoice? { snapshot?.currentModel }

    /// The folders in path on the desktop; nil is its home folder.
    func dirs(_ path: String?) async throws -> DirsListing {
        try await live().dirs(path: path)
    }

    /// Adds a project on dir, or on a new folder in dir; throws so the
    /// sheet can say what went wrong where it was asked.
    func createProject(name: String, dir: String, newFolder: String? = nil) async throws -> Workspace {
        let w = try await live().createWorkspace(name: name, dir: dir, newFolder: newFolder)
        await refresh()
        return w
    }

    func renameProject(_ id: String, to name: String) async {
        let name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty, var snap = snapshot, let i = snap.workspaces.firstIndex(where: { $0.id == id }) else { return }
        snap.workspaces[i].name = name
        snapshot = snap
        do { try await live().renameWorkspace(id: id, name: name) } catch { report(error) }
        await refresh()
    }

    /// Forgets a project on the desktop: its runtimes stop and its
    /// conversations go; the folder stays.
    func removeProject(_ id: String) async {
        do {
            try await live().removeWorkspace(id: id)
            transcripts = transcripts.filter { $0.value.workspaceID != id }
        } catch {
            report(error)
        }
        await refresh()
    }

    /// Changes the desktop's settings; the phone shows the change at once.
    func changeSettings(_ change: @escaping (DesktopSettings) -> DesktopSettings) async {
        if var snap = snapshot {
            snap.settings = change(snap.settings)
            snapshot = snap
        }
        do { try await live().updateSettings(change) } catch { report(error) }
        await refresh()
    }

    /// Runs tasks on m (its credential becomes the default one).
    func setModel(_ m: ModelChoice) async {
        if var snap = snapshot {
            snap.settings = snap.settings.setting("defaultCredential", .string(m.credential))
            if let i = snap.credentials.firstIndex(where: { $0.id == m.credential }) { snap.credentials[i].model = m.model }
            for i in snap.models.indices where snap.models[i].credential == m.credential {
                snap.models[i].current = snap.models[i].model == m.model
            }
            snapshot = snap
        }
        do { try await live().setModel(credentialID: m.credential, model: m.model) } catch { report(error) }
        await refresh()
    }

    /// Gives m the context size tokens, one of its sizes; 0 is automatic.
    func setContext(_ m: ModelChoice, tokens: Int) async {
        if var snap = snapshot, let i = snap.models.firstIndex(where: { $0.credential == m.credential && $0.model == m.model }) {
            snap.models[i].context = tokens
            snapshot = snap
        }
        do { try await live().setContext(credentialID: m.credential, model: m.model, tokens: tokens) } catch { report(error) }
        await refresh()
    }

    func report(_ error: Error) {
        notice = error.localizedDescription
    }
}

/// One task's conversation, folded on the phone the way the desktop folds it.
@MainActor @Observable
final class TaskTranscript {
    let workspaceID: String
    let sessionID: String
    private(set) var rows: [TranscriptRow] = []
    private(set) var title = ""
    private(set) var status = ""
    private(set) var loading = true
    private(set) var loadError: String?
    /// Events may have been missed (reconnect): refetch when the turn ends.
    var gapped = false

    private let fold: TranscriptSession
    @ObservationIgnored private var queued: [(String, JSONValue)] = []
    /// Subagents started while loading, before the fold knows them.
    @ObservationIgnored private var loadingAgents: Set<String> = []
    @ObservationIgnored private var syncScheduled = false
    /// Drops the answers of superseded loads; after a reconnect, lets a
    /// restarted desktop's snapshot in even if its sequence started lower.
    @ObservationIgnored private var loads = TranscriptLoadGate()

    init(workspaceID: String, sessionID: String) {
        self.workspaceID = workspaceID
        self.sessionID = sessionID
        fold = TranscriptSession(id: sessionID)
    }

    var running: Bool {
        status == "running" || rows.contains { $0.streaming || $0.busy }
    }

    func resetForReload() {
        loads.resetForReload()
    }

    /// Starts a load; its token goes with its answer.
    func beginLoad() -> Int {
        loading = true
        loadError = nil
        return loads.begin()
    }

    /// Whether the load of token is still the newest: a later one's answer
    /// is the one to take, even if this one's comes last.
    func isCurrentLoad(_ token: Int) -> Bool { loads.current(token) }

    func finishLoad(_ token: Int, saved: TranscriptSnapshot?, buffered: [(String, JSONValue)], status liveStatus: String?, alive: Bool = false) {
        // Keep what is shown unless the desktop's copy is at least as new:
        // mid-turn it is the previous turn's, and what was heard since
        // before this load is in neither buffered nor queued.
        guard let replace = loads.answer(token, seq: saved?.seq, shown: fold.lastSeq) else { return }
        if let saved, replace {
            fold.restore(saved, alive: TranscriptSession.callsLive(alive: alive, status: liveStatus))
        }
        for (m, p) in buffered + queued { _ = fold.apply(method: m, params: p) }
        queued = []
        loadingAgents = []
        // The app's status is corrected by each snapshot; the
        // fold's may predate a turn that ended while away.
        if let liveStatus { fold.status = liveStatus }
        loading = false
        sync()
        // Opened or refolded mid-turn: the start of the turn may be missing
        // until the desktop saves it at the end.
        gapped = running
    }

    func applyTerminalSnapshot(_ snap: TranscriptSnapshot, alive: Bool, status liveStatus: String) {
        if loads.pushed(seq: snap.seq, shown: fold.lastSeq, empty: rows.isEmpty) {
            fold.restore(snap, alive: TranscriptSession.callsLive(alive: alive, status: liveStatus))
        }
        fold.status = liveStatus
        loading = false
        loadError = nil
        sync()
    }

    func applyTerminalStatus(_ liveStatus: String, alive: Bool) {
        fold.status = liveStatus
        if !TranscriptSession.callsLive(alive: alive, status: liveStatus) { _ = fold.stopped(alive: alive) }
        sync()
    }

    func failLoad(_ token: Int, _ message: String) {
        guard loads.current(token) else { return }
        loadError = message
        loading = false
        for (m, p) in queued { _ = fold.apply(method: m, params: p) }
        queued = []
        loadingAgents = []
        sync()
    }

    /// Folds one live event; true if it was this task's.
    @discardableResult
    func receive(_ method: String, _ params: JSONValue) -> Bool {
        if loading {
            guard claims(method, params) else { return false }
            queued.append((method, params))
            return true
        }
        guard fold.apply(method: method, params: params) else { return false }
        scheduleSync(immediate: method != "session.live")
        return true
    }

    /// Whether a notification heard while loading is this conversation's:
    /// its session's, or a subagent's it started (whose lifecycle carries
    /// parent and child, not sessionId) and that subagent's progress.
    private func claims(_ method: String, _ params: JSONValue) -> Bool {
        let ours = { (sid: String) in sid == self.sessionID || self.loadingAgents.contains(sid) || self.fold.hasAgent(sid) }
        if method == "subagent.started" || method == "subagent.finished" {
            let child = params["childSessionId"].string
            guard ours(params["parentSessionId"].string) || ours(child) else { return false }
            if method == "subagent.started" { loadingAgents.insert(child) }
            return true
        }
        return ours(TranscriptSession.sessionOf(params))
    }

    func exited() {
        if fold.exited() { sync() }
    }

    /// Whether the conversation or one of its running subagents is on
    /// runtimeID.
    func runs(on runtimeID: String, _ statuses: SessionStatuses) -> Bool {
        statuses.runs(sessionID, on: runtimeID) || fold.runningAgents.contains { statuses.runs($0, on: runtimeID) }
    }

    /// The session stopped without its turn's end reaching the phone.
    func stopped() {
        if fold.stopped() { sync() }
    }

    /// Streaming chunks arrive many times a second; redraw at most ~20 fps.
    private func scheduleSync(immediate: Bool) {
        if immediate { sync(); return }
        guard !syncScheduled else { return }
        syncScheduled = true
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) { [weak self] in
            MainActor.assumeIsolated { self?.sync() }
        }
    }

    private func sync() {
        syncScheduled = false
        rows = fold.rows
        title = fold.title
        status = fold.status
    }
}
