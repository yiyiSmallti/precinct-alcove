import AlcoveKit
import UserNotifications
import WidgetKit

/// What the app tells its extensions (AlertStore), and the badge that comes
/// of it. Files are written in the order told, off the main thread.
@MainActor
final class AlertBoard {
    private let store = AlertStore.shared
    private let q = DispatchQueue(label: "alcove.alert-board", qos: .utility)
    private var named: [String: AlertNames] = [:]
    private var counted: [String: AlertCount] = [:]
    /// Without pushes nothing would lower the badge again, so it stays off.
    private var badged: Bool?

    func names(_ names: AlertNames, of id: String) {
        guard named[id] != names else { return }
        named[id] = names
        change { $0.save(names, of: id) }
    }

    func count(requests: Int, other: Int, of id: String) {
        // The extension writes counts too, so an unchanged one is only
        // left out for a moment.
        if let c = counted[id], c.requests == requests, c.other == other, Date().timeIntervalSince(c.at) < 2 { return }
        let count = AlertCount(requests: requests, other: max(0, other), at: Date())
        counted[id] = count
        change { $0.save(count, of: id) }
    }

    /// Whether another computer's names or count are worth asking for.
    func wants(_ id: String) -> Bool {
        guard let store else { return false }
        return store.names(id) == nil || (store.count(id)?.total ?? 0) > 0
    }

    func badge(on: Bool) {
        guard badged != on else { return }
        badged = on
        change { _ in }
    }

    func forget(_ id: String) {
        named[id] = nil
        counted[id] = nil
        change { $0.forget(id) }
    }

    func keep(only ids: [String]) { change { $0.keep(only: ids) } }

    private func change(_ write: @escaping @Sendable (AlertStore) -> Void) {
        guard let store else { return }
        let badge = badged
        q.async {
            write(store)
            if let badge { UNUserNotificationCenter.current().setBadgeCount(badge ? store.waiting?.total ?? 0 : 0) }
            WidgetCenter.shared.reloadTimelines(ofKind: AlertStore.widget)
        }
    }

    /// Takes delivered notifications off the lock screen.
    nonisolated static func clear(_ stale: @escaping @Sendable (AlertTarget) -> Bool) {
        UNUserNotificationCenter.current().getDeliveredNotifications { all in
            let ids = all.filter { AlertTarget(userInfo: $0.request.content.userInfo).map(stale) ?? false }.map(\.request.identifier)
            if !ids.isEmpty { UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: ids) }
        }
    }
}

extension AlertNames {
    /// The newest conversations are enough: a push is about one that just moved.
    init(_ snap: RemoteSnapshot, name: String) {
        let tasks = snap.tasks.values.joined().sorted { ($0.updatedAt ?? .distantPast) > ($1.updatedAt ?? .distantPast) }.prefix(300)
        self.init(name: name, readOnly: snap.readOnly,
                  sessions: Dictionary(tasks.map { ($0.id, Session(title: String($0.title.prefix(80)), closed: $0.terminal != nil || $0.isHandedOff)) },
                                       uniquingKeysWith: { a, _ in a }),
                  bots: Dictionary(snap.bots.map { ($0.id, $0.name) }, uniquingKeysWith: { a, _ in a }))
    }
}
