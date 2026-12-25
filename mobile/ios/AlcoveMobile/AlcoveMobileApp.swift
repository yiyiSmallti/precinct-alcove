import AlcoveKit
import SafariServices
import SwiftUI
import UserNotifications

final class PushDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    static let registration = Notification.Name("AlcovePushRegistration")
    static let testID = "alcove.test"

    func application(_ application: UIApplication, didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        center.setNotificationCategories(AlertResponder.categories)
        return true
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        let id = notification.request.identifier, body = notification.request.content.body
        let target = AlertTarget(userInfo: notification.request.content.userInfo)
        Task { @MainActor in
            let ours = id == Self.testID || id.hasPrefix(AlertResponder.prefix)
            done(ours || AppModel.shared.showsPush(body, about: target) ? [.banner, .list, .sound] : [])
        }
    }

    // Not the async variant: UIKit wants its completion on the main thread.
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler done: @escaping () -> Void) {
        let action = response.actionIdentifier
        let target = AlertTarget(userInfo: response.notification.request.content.userInfo)
        let text = (response as? UNTextInputNotificationResponse)?.userText ?? ""
        Task { @MainActor in
            if let target { await AlertResponder.respond(action, to: target, text: text, model: .shared) }
            done()
        }
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) {
        let hex = token.map { String(format: "%02x", $0) }.joined()
        NotificationCenter.default.post(name: Self.registration, object: hex)
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        NotificationCenter.default.post(name: Self.registration, object: nil)
    }
}

@main
struct AlcoveMobileApp: App {
    @UIApplicationDelegateAdaptor(PushDelegate.self) private var pushDelegate
    @State private var model = AppModel.shared
    @Environment(\.scenePhase) private var phase
    @AppStorage(PhoneSetting.appearance) private var appearance = Appearance.system

    init() { Pc.installAppearance() }

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(model)
                .modifier(MobileEffects())
                .onReceive(NotificationCenter.default.publisher(for: PushDelegate.registration)) { note in
                    model.receivedPushToken(note.object as? String)
                }
                .overlay(alignment: .top) {
                    if let message = model.taskAlert {
                        HStack(spacing: 0) {
                            Button {
                                model.opening = model.taskAlertTarget
                                model.taskAlert = nil
                            } label: {
                                HStack(spacing: 12) {
                                    Image(systemName: "bell.fill").foregroundStyle(Pc.accent)
                                    Text(message).font(.subheadline.weight(.medium)).multilineTextAlignment(.leading)
                                    Spacer()
                                }
                                .padding().contentShape(Rectangle())
                            }
                            .accessibilityHint(model.taskAlertTarget == nil ? "轻点关闭" : "轻点打开")
                            .accessibilityIdentifier("task-alert")
                            Button { model.taskAlert = nil } label: {
                                Image(systemName: "xmark").foregroundStyle(.secondary)
                                    .frame(width: 44, height: 44).contentShape(Rectangle())
                            }
                            .accessibilityLabel("关闭")
                        }
                        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 18))
                        .shadow(color: .black.opacity(0.12), radius: 8, y: 3)
                        .buttonStyle(.plain).padding(.horizontal)
                    }
                }
                .tint(Pc.accent)
                .environment(\.openURL, OpenURLAction { PhoneLinks.open($0) })
                .onAppear {
                    appearance.apply()
                }
                .onChange(of: appearance) { appearance.apply() }
                .onOpenURL { url in
                    // The widget.
                    guard url.scheme == "alcove-go", let id = model.activeID else { return }
                    model.opening = AlertTarget(desktop: id)
                }
        }
        .onChange(of: phase, initial: true) { _, p in
            switch p {
            case .active:
                appearance.apply()
                model.setForeground(true)
            case .background: model.setForeground(false)
            default: break
            }
        }
    }
}

struct RootView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        #if DEBUG
        if let scene = RemoteDesktopDemo.requested { RemoteDesktopView(demo: scene) } else { content }
        #else
        content
        #endif
    }

    @ViewBuilder private var content: some View {
        if let err = model.startupError {
            EmptyState(symbol: "key.slash", title: "无法启动", text: err) {}
                .frame(maxHeight: .infinity)
                .background(Pc.ground.ignoresSafeArea())
        } else if model.desktops.isEmpty || model.onboarding || model.unverified != nil {
            // The safety check replaces the tabs: switching to the new
            // computer closes every sheet and stack it could sit in.
            NavigationStack { PairView(onboarding: model.desktops.isEmpty || model.onboarding) }
        } else {
            MainTabs()
        }
    }
}

extension Appearance {
    /// On the windows, so sheets already open change too.
    @MainActor func apply() {
        let style: UIUserInterfaceStyle = self == .light ? .light : self == .dark ? .dark : .unspecified
        for case let scene as UIWindowScene in UIApplication.shared.connectedScenes {
            for window in scene.windows where window.overrideUserInterfaceStyle != style { window.overrideUserInterfaceStyle = style }
        }
    }
}

/// Opens links as 设置 › 链接 says.
@MainActor
enum PhoneLinks {
    static func open(_ url: URL) -> OpenURLAction.Result {
        guard LinkTarget.isWeb(url) else { return .systemAction }
        switch UserDefaults.standard.string(forKey: PhoneSetting.links).flatMap(LinkTarget.init) ?? .system {
        case .system: return .systemAction
        case .inApp:
            guard let top else { return .systemAction }
            top.present(SFSafariViewController(url: url), animated: true)
        case .ask:
            guard let top else { return .systemAction }
            let sheet = UIAlertController(title: String(localized: "打开链接"), message: url.absoluteString, preferredStyle: .alert)
            sheet.addAction(UIAlertAction(title: String(localized: "在 App 内打开"), style: .default) { _ in
                Self.top?.present(SFSafariViewController(url: url), animated: true)
            })
            sheet.addAction(UIAlertAction(title: String(localized: "用系统浏览器打开"), style: .default) { _ in UIApplication.shared.open(url) })
            sheet.addAction(UIAlertAction(title: String(localized: "复制链接"), style: .default) { _ in UIPasteboard.general.string = url.absoluteString })
            sheet.addAction(UIAlertAction(title: String(localized: "取消"), style: .cancel))
            top.present(sheet, animated: true)
        }
        return .handled
    }

    /// Closes what a page put over itself.
    static func dismissSheets() {
        let scene = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first { $0.activationState != .background }
        guard let root = scene?.keyWindow?.rootViewController, root.presentedViewController != nil else { return }
        root.dismiss(animated: false)
    }

    private static var top: UIViewController? {
        let scene = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first { $0.activationState == .foregroundActive }
        var top = scene?.keyWindow?.rootViewController
        while let next = top?.presentedViewController, !next.isBeingDismissed { top = next }
        return top
    }
}
