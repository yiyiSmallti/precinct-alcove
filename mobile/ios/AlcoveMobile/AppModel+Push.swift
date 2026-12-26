import AlcoveKit
import Foundation
import UIKit
import UserNotifications

/// Notifications: registering this phone at its computers, which kinds show,
/// and what is told to the badge, the widget and the extension.
extension AppModel {
    /// An old opt-in was for one computer only. Do not silently widen it.
    func loadPushPreferences() {
        pushEnabled = defaults.bool(forKey: Self.globalPushKey)
        pushRevocations = Set(defaults.stringArray(forKey: Self.pushRevocationsKey) ?? [])
        for desk in desktops {
            let key = "pushEnabled." + desk.id
            if !pushEnabled && defaults.bool(forKey: key) { pushRevocations.insert(desk.id) }
            defaults.removeObject(forKey: key)
        }
        savePushRevocations()
    }

    func savePushRevocations() {
        defaults.set(pushRevocations.sorted(), forKey: Self.pushRevocationsKey)
    }

    func changePush(_ enable: Bool) async {
        guard !pushBusy, enable != pushEnabled else { return }
        pushStatus = ""
        if enable {
            pushBusy = true
            defer { pushBusy = false }
            do {
                guard try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge]) else {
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
            board.badge(on: false)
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

    var quietInApp: Bool { defaults.bool(forKey: PhoneSetting.quietInApp) }

    /// Whether a push that arrived with the app open shows.
    func showsPush(_ message: String, about target: AlertTarget?) -> Bool {
        // One of another computer never came over this link.
        foregroundAlerts.showPush(message, about: target?.desktop == activeID ? target : nil, quiet: quietInApp || visibleInChat(target))
    }

    /// Something new waits on the user.
    func nudge() {
        guard !quietInApp, !mutedAlerts.contains(.needsYou) else { return }
        UINotificationFeedbackGenerator().notificationOccurred(.warning)
    }

    /// Sends this phone a notification of its own; returns why it cannot.
    func testAlert() async -> String? {
        let center = UNUserNotificationCenter.current()
        guard (try? await center.requestAuthorization(options: [.alert, .sound, .badge])) == true else {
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

    func requestPushToken() {
        guard foreground, pushEnabled, !pushRequested, pushToken == nil else { return }
        pushRequested = true
        // Allowed before there was a badge: this adds it without asking.
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge]) { _, _ in }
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
    func schedulePushSync() {
        pushSyncDirty = true
        guard foreground, pushSync == nil, pushEnabled ? pushToken != nil : !pushRevocations.isEmpty else { return }
        pushSync = Task { [weak self] in await self?.syncPushSubscriptions() }
    }

    func syncPushSubscriptions() async {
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
                    if enable, reuse == nil, board.wants(desk.id), let snap = try? await connection.snapshot() {
                        board.names(AlertNames(snap, name: desk.deviceName), of: desk.id)
                        let requests = (snap.pendingApprovals ?? []).count + (snap.pendingQuestions ?? []).count
                        board.count(requests: requests, other: DesktopSummary(snap).waiting - requests, of: desk.id)
                        sendsOnce(desk.id, snap.sendOnce)
                    }
                    successes += 1
                    if !enable {
                        pushRevocations.remove(desk.id)
                        savePushRevocations()
                    }
                } catch {
                    // What it last said waits cannot be looked at now, so
                    // it leaves the badge until its next push.
                    if enable, activeID != desk.id || session == nil { board.count(requests: 0, other: 0, of: desk.id) }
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

    // MARK: the badge, the widget and the notification extension

    private var tellsBoard: TrustedDesktop? {
        guard synced, let desk = active, !desk.isDemo, !pairingReview.holds(desk.id) else { return nil }
        return desk
    }

    /// The names a push's ids stand for.
    func noteNames() {
        guard let desk = tellsBoard, let snapshot else { return }
        board.names(AlertNames(snapshot, name: desk.deviceName), of: desk.id)
    }

    /// What waits on the user changed, or was just read.
    func noteWaiting() {
        guard let desk = tellsBoard else { return }
        board.badge(on: pushEnabled)
        let requests = approvals.count + questions.count
        board.count(requests: requests, other: waitingCount - requests, of: desk.id)
        // Notifications of requests answered since.
        let open = Set(approvals.map(\.id) + questions.map(\.id)), id = desk.id
        AlertBoard.clear { $0.desktop == id && $0.request.map { !open.contains($0) } ?? false }
    }

    func clearDelivered(session sid: String) {
        guard let id = activeID, foreground else { return }
        AlertBoard.clear { $0.desktop == id && $0.session == sid && $0.request == nil }
    }

    /// Whether a computer sends a message given twice only once, as it last said.
    func sendsOnce(_ id: String) -> Bool { defaults.stringArray(forKey: "alcove.sendOnce")?.contains(id) == true }

    func sendsOnce(_ id: String, _ once: Bool) {
        guard sendsOnce(id) != once else { return }
        var ids = Set(defaults.stringArray(forKey: "alcove.sendOnce") ?? [])
        if once { ids.insert(id) } else { ids.remove(id) }
        defaults.set(ids.sorted(), forKey: "alcove.sendOnce")
    }
}
