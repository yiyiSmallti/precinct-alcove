import AlcoveKit
import SwiftUI
import UIKit

private struct AppIcon: View {
    let window: ScreenWindow
    var size: CGFloat = 42

    var body: some View {
        Group {
            if let data = window.icon, data.count <= 12 * 1024, let image = UIImage(data: data),
               image.size.width <= 64, image.size.height <= 64 {
                Image(uiImage: image).resizable().scaledToFit()
            } else {
                Text(String(window.app.prefix(1))).font(.system(size: size * 0.5, weight: .semibold))
                    .frame(width: size * 0.86, height: size * 0.86)
                    .background(.white.opacity(0.14), in: RoundedRectangle(cornerRadius: size * 0.21))
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

/// Only in the spare space under a wide desktop. This list has no window
/// titles or screenshots. The picker fetches those when opened.
struct RemoteDesktopApps: View {
    let ctrl: RemoteDesktopController
    let open: () -> Void
    @State private var apps: [ScreenWindow]?

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 12) {
                Button(action: open) {
                    Label("切换应用", systemImage: "square.grid.2x2.fill")
                        .font(.subheadline.weight(.semibold)).frame(height: 44)
                }
                .accessibilityIdentifier("desktop-switcher")
                Spacer()
                Button { Task { await ctrl.focusWindow(nil) } } label: {
                    Label("上个应用", systemImage: "arrow.uturn.backward")
                        .font(.footnote.weight(.medium)).frame(height: 44)
                }
                .accessibilityIdentifier("desktop-previous-app")
                .foregroundStyle(RemoteDesktopLook.faint)
            }
            .padding(.horizontal, 12)
            if let apps, !apps.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 4) {
                        ForEach(apps) { app in
                            let front = app.id == apps.first?.id
                            Button {
                                if front { open() } else { Task { await ctrl.focusWindow(app.id) } }
                            } label: {
                                VStack(spacing: 4) {
                                    AppIcon(window: app)
                                    Text(app.app).font(.caption2.weight(.medium)).lineLimit(1)
                                        .foregroundStyle(front ? Color.white : RemoteDesktopLook.faint)
                                }
                                .frame(width: 68, height: 68)
                                .background(front ? Color.white.opacity(0.12) : .clear, in: RoundedRectangle(cornerRadius: 13))
                                .contentShape(Rectangle())
                            }
                            .accessibilityIdentifier("desktop-app-\(app.id)")
                            .accessibilityAddTraits(front ? .isSelected : [])
                        }
                    }
                    .padding(.horizontal, 6)
                }
            } else {
                Button(action: open) {
                    Label("全部窗口", systemImage: "macwindow.on.rectangle")
                        .frame(maxWidth: .infinity, minHeight: 60)
                        .background(RemoteDesktopLook.fill, in: RoundedRectangle(cornerRadius: 14))
                }
                .font(.subheadline)
            }
        }
        .dynamicTypeSize(...DynamicTypeSize.xxLarge)
        .buttonStyle(.plain)
        .foregroundStyle(.white)
        .disabled(!ctrl.canInput)
        .task(id: ctrl.appRevision) {
            while !Task.isCancelled {
                // A first-run gesture guide or an active drag can postpone
                // loading. Check again soon after the controls are free.
                let idle = ctrl.canInput && !ctrl.showingTools && ctrl.canvas?.interacting != true
                if idle, let list = await ctrl.listWindows(scope: .apps), !Task.isCancelled {
                    if list != apps { apps = list }
                }
                do { try await Task.sleep(for: .seconds(idle ? 8 : 1)) } catch { return }
            }
        }
    }
}

struct RemoteDesktopSwitcher: View {
    let ctrl: RemoteDesktopController
    let windows: [ScreenWindow]?
    let failed: Bool
    let height: CGFloat
    let close: () -> Void

    var body: some View {
        VStack(spacing: 10) {
            HStack(spacing: 12) {
                Text("切换应用").font(.headline).accessibilityAddTraits(.isHeader)
                Spacer()
                Button { activate(nil) } label: {
                    Label("上个应用", systemImage: "arrow.uturn.backward")
                        .font(.footnote.weight(.medium)).frame(height: 44)
                }
                .disabled(!ctrl.canInput)
                Button(action: close) { RemoteDesktopIcon("xmark") }.accessibilityLabel("关闭")
            }
            .padding(.leading, 18).padding(.trailing, 8)
            ScrollView {
                if let windows, !windows.isEmpty {
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 145, maximum: 220), spacing: 12)], spacing: 16) {
                        ForEach(windows) { w in
                            let front = w.id == windows.first?.id
                            Button { activate(w.id) } label: {
                                VStack(alignment: .leading, spacing: 6) {
                                    Color.black.opacity(0.35)
                                        .aspectRatio(1.6, contentMode: .fit)
                                        .overlay {
                                            if let data = w.thumbnail, data.count <= 16 * 1024,
                                               let image = UIImage(data: data), image.size.width <= 192, image.size.height <= 120 {
                                                Image(uiImage: image).resizable().scaledToFit()
                                            } else {
                                                AppIcon(window: w)
                                            }
                                        }
                                        .clipShape(RoundedRectangle(cornerRadius: 10))
                                        .overlay(RoundedRectangle(cornerRadius: 10)
                                            .strokeBorder(front ? Color.teal : RemoteDesktopLook.edge, lineWidth: front ? 2 : 0.5))
                                    HStack(spacing: 6) {
                                        AppIcon(window: w, size: 24)
                                        VStack(alignment: .leading, spacing: 1) {
                                            Text(w.app).font(.subheadline.weight(.medium))
                                            if let title = w.title, !title.isEmpty, title != w.app {
                                                Text(title).font(.caption).foregroundStyle(RemoteDesktopLook.faint)
                                            }
                                        }.lineLimit(1)
                                    }
                                }
                                .contentShape(Rectangle())
                            }
                            .disabled(!ctrl.canInput)
                            .accessibilityIdentifier("desktop-window-\(w.id)")
                            .accessibilityAddTraits(front ? .isSelected : [])
                        }
                    }
                    .padding(.horizontal, 14).padding(.bottom, 12)
                } else if failed {
                    Text("窗口列表暂不可用，请重新打开").padding()
                } else if windows != nil {
                    Text("电脑上现在没有打开的窗口").padding()
                } else {
                    ProgressView().tint(.white).padding()
                }
            }
        }
        .dynamicTypeSize(...DynamicTypeSize.xxLarge)
        .padding(.top, 6)
        .foregroundStyle(.white)
        .buttonStyle(.plain)
        .frame(maxWidth: 620).frame(height: height)
        .background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 22))
        .overlay(RoundedRectangle(cornerRadius: 22).strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
        .padding(.horizontal, 8)
        .accessibilityAddTraits(.isModal)
    }

    private func activate(_ id: UInt32?) {
        close()
        Task { await ctrl.focusWindow(id) }
    }
}
