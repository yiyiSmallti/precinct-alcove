import AlcoveKit
import UIKit
import UserNotifications

/// A notification's buttons. Refusing and replying work without opening the
/// app: it connects to that computer for as long as iOS lets it run.
///
/// There is no 允许 button: a push does not carry the command, and allowing
/// what is not shown would be blind.
@MainActor
enum AlertResponder {
    nonisolated static let prefix = "alcove.reply."
    /// iOS gives about 30 seconds; the rest is for saving and saying so.
    private static let budget = 22.0

    nonisolated static var categories: Set<UNNotificationCategory> {
        let reject = UNNotificationAction(identifier: AlertAction.reject, title: String(localized: "拒绝"), options: [.destructive, .authenticationRequired])
        let view = UNNotificationAction(identifier: AlertAction.view, title: String(localized: "查看"), options: .foreground)
        let reply = UNTextInputNotificationAction(identifier: AlertAction.reply, title: String(localized: "写回复"), options: .authenticationRequired,
                                                  textInputButtonTitle: String(localized: "发送"), textInputPlaceholder: String(localized: "接着说…"))
        let buttons: [(AlertTarget.Kind, [UNNotificationAction])] = [
            (.approval, [reject, view]), (.question, [view]), (.done, [reply, view]), (.failed, [reply, view]), (.progress, []), (.other, []),
        ]
        return Set(buttons.map { UNNotificationCategory(identifier: AlertAction.category($0), actions: $1, intentIdentifiers: []) })
    }

    static func respond(_ action: String, to target: AlertTarget, text: String, model: AppModel) async {
        switch action {
        case AlertAction.reject: await reject(target, model)
        case AlertAction.reply: await reply(text, to: target, model)
        case UNNotificationDismissActionIdentifier: break
        default: model.opening = target
        }
    }

    private static func reject(_ target: AlertTarget, _ model: AppModel) async {
        guard let id = target.request else { return }
        do {
            try await reach(target.desktop, model) { try await $0.answerApproval(requestID: id, outcome: "rejected") }
            if model.activeID == target.desktop { model.scheduleRefresh() }
        } catch {
            await say(String(localized: "没能拒绝"), String(localized: "\(error.localizedDescription)。点这里打开查看。"), about: target)
        }
    }

    private static func reply(_ text: String, to target: AlertTarget, _ model: AppModel) async {
        let text = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, let ws = target.workspace, let sid = target.session else { return }
        let unsent = String(localized: "回复没有发出去")
        guard let desk = model.desktops.first(where: { $0.id == target.desktop }) else {
            return await say(unsent, String(localized: "这条通知来自一台已经忘记的电脑"), about: target)
        }
        let address = ChatAddress(desktop: desk.id, publicKey: desk.publicKey, workspace: ws, session: sid)
        let message = ChatDraft(text), id = UUID(), once = model.sendsOnce(desk.id)
        let ready = await model.mail.becomeReady()
        var attempt = SendAttempt.waiting
        do {
            // Behind what already waits for that conversation, in order.
            if model.mail.store.queue.contains(where: { $0.address == address }) { throw AlcoveError.notConnected }
            try await reach(desk.id, model) { session in
                attempt = once ? .once : .plain
                _ = try await session.deliver(message, to: address, queued: true, messageID: id)
            }
            if model.activeID == desk.id { model.scheduleRefresh() }
        } catch {
            guard ready else {
                return await say(unsent, String(localized: "也没能保存，请打开后重新发送：\(text)"), about: target)
            }
            model.mail.enqueue(message, at: address, defaultPermission: Permission.ask, id: id, attempt: attempt, failure: error)
            await model.mail.persist()
            let again = model.mail.store.queue.first { $0.id == id }?.paused == false
            await say(unsent, again ? String(localized: "已放进待发送，打开 AlcoveGO 连上这台电脑后会自动发出。")
                                    : String(localized: "已放进待发送，请打开 AlcoveGO 查看后重新发送。"), about: target)
            model.mail.drain(model)
        }
    }

    private static func say(_ title: String, _ body: String, about target: AlertTarget) async {
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        content.sound = .default
        content.userInfo = target.userInfo
        try? await UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: prefix + UUID().uuidString, content: content, trigger: nil))
    }

    /// Runs work on a connection of its own to a paired computer, and gives
    /// up in time whatever the network does.
    private static func reach(_ id: String, _ model: AppModel, _ work: @escaping @MainActor (RemoteSession) async throws -> Void) async throws {
        guard let identity = model.identity, let desk = model.desktops.first(where: { $0.id == id }), !model.pairingReview.holds(id)
        else { throw AlcoveError.notConnected }
        let background = UIApplication.shared.beginBackgroundTask(withName: "Answer notification")
        defer { if background != .invalid { UIApplication.shared.endBackgroundTask(background) } }
        var connection: RemoteSession?
        defer { connection?.close() }
        var over = false
        let job = Task { @MainActor in
            let s = try await Connector.connect(desk, local: identity).1
            guard !over else { s.close(); throw AlcoveError.closed }
            connection = s
            try await work(s)
        }
        try await withCheckedThrowingContinuation { (c: CheckedContinuation<Void, Error>) in
            var waiting = true
            @MainActor func finish(_ r: Result<Void, Error>) {
                guard waiting else { return }
                waiting = false
                c.resume(with: r)
            }
            let timer = Task { @MainActor in
                do { try await Task.sleep(for: .seconds(budget)) } catch { return }
                over = true
                job.cancel()
                finish(.failure(AlcoveError.timeout(String(localized: "连接电脑"))))
            }
            Task { @MainActor in
                let r = await job.result
                timer.cancel()
                finish(r)
            }
        }
    }
}
