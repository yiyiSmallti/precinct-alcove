import AlcoveShared
import UserNotifications
import WidgetKit

/// Runs before a push shows, also with the phone locked: puts the names the
/// app left in the App Group where the push has only ids, the count on the
/// badge, and takes away buttons this phone may not use.
final class NotificationService: UNNotificationServiceExtension {
    private var deliver: ((UNNotificationContent) -> Void)?
    private var content: UNMutableNotificationContent?

    override func didReceive(_ request: UNNotificationRequest, withContentHandler handler: @escaping (UNNotificationContent) -> Void) {
        guard let content = request.content.mutableCopy() as? UNMutableNotificationContent,
              let target = AlertTarget(userInfo: content.userInfo) else { return handler(request.content) }
        deliver = handler
        self.content = content
        if let store = AlertStore.shared {
            if let title = store.title(target) { content.title = title }
            content.categoryIdentifier = store.category(target)
            store.pushed(target)
            if let waiting = store.waiting { content.badge = NSNumber(value: waiting.total) }
            WidgetCenter.shared.reloadTimelines(ofKind: AlertStore.widget)
        }
        finish()
    }

    override func serviceExtensionTimeWillExpire() { finish() }

    private func finish() {
        if let content { deliver?(content) }
        deliver = nil
    }
}
