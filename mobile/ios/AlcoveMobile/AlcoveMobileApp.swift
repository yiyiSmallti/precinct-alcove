import SwiftUI

@main
struct AlcoveMobileApp: App {
    @State private var model = AppModel()
    @Environment(\.scenePhase) private var phase

    init() { Pc.installAppearance() }

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(model)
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
        } else if model.desktops.isEmpty || model.onboarding {
            NavigationStack { PairView(onboarding: true) }
        } else {
            AgentView()
        }
    }
}
