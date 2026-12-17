import SwiftUI

import UserNotifications

final class PushDelegate: NSObject, UIApplicationDelegate {
    static let registration = Notification.Name("AlcovePushRegistration")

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
    @State private var model = AppModel()
    @Environment(\.scenePhase) private var phase

    init() { Pc.installAppearance() }

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(model)
                .onReceive(NotificationCenter.default.publisher(for: PushDelegate.registration)) { note in
                    model.receivedPushToken(note.object as? String)
                }
                .overlay(alignment: .top) {
                    if let message = model.taskAlert {
                        Button { model.taskAlert = nil } label: {
                            HStack(spacing: 12) {
                                Image(systemName: "bell.fill").foregroundStyle(Pc.accent)
                                Text(message).font(.subheadline.weight(.medium)).multilineTextAlignment(.leading)
                                Spacer()
                                Image(systemName: "xmark").foregroundStyle(.secondary)
                            }
                            .padding().background(.regularMaterial, in: RoundedRectangle(cornerRadius: 18))
                            .shadow(color: .black.opacity(0.12), radius: 8, y: 3)
                        }
                        .buttonStyle(.plain).padding(.horizontal)
                        .accessibilityHint("轻点关闭")
                    }
                }
                .tint(Pc.accent)
        }
        .onChange(of: phase, initial: true) { _, p in
            switch p {
            case .active: model.setForeground(true)
            case .background: model.setForeground(false)
            default: break
            }
        }
    }
}

struct RootView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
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
