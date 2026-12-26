import AlcoveKit
import AVFoundation
import SwiftUI

/// Only the paired computer on this page. Read-only accounts are not screen viewers.
extension AppModel {
    var desktopTarget: TrustedDesktop? {
        guard let active, !active.isDemo, !readOnly else { return nil }
        return active
    }
}

struct DesktopPresentation: Identifiable {
    let id = UUID()
    let controller: RemoteDesktopController
}

struct DesktopButton: View {
    let target: TrustedDesktop
    let preview: Bool
    let action: () -> Void

    var body: some View {
        Button {
            dismissKeyboard()
            action()
        } label: {
            HStack(spacing: 4) {
                Image(systemName: "desktopcomputer")
                Text("桌面")
            }
            .font(.subheadline.weight(.semibold))
            .lineLimit(1)
            .fixedSize()
        }
        .tint(Pc.accent)
        .accessibilityIdentifier(preview ? "conversation-desktop" : "home-desktop")
        .accessibilityLabel(preview ? "预览电脑桌面" : "远程桌面")
        .accessibilityValue(target.deviceName)
    }
}

/// A user-requested, silent picture pinned above the messages. It has no
/// keyboard or input surface. The same viewer changes hands on expansion.
struct ConversationDesktop: ViewModifier {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @Environment(\.scenePhase) private var phase
    @State private var preview: DesktopPresentation?

    private func close() {
        guard let current = preview else { return }
        preview = nil
        if current.id != nav.remoteDesktop?.id { current.controller.stop() }
    }

    func body(content: Content) -> some View {
        // One stable host for the video. A safeAreaInset propagates into
        // multiple scroll views, which would compete for the same AV layer.
        VStack(spacing: 0) {
            if let preview, let target = model.desktopTarget {
                DesktopPeek(ctrl: preview.controller, name: target.deviceName) {
                    guard self.preview?.id == preview.id else { return }
                    dismissKeyboard()
                    nav.remoteDesktop = preview
                    self.preview = nil
                } close: { close() }
                .id(preview.id)
            }
            content
        }
        .toolbar {
            if let target = model.desktopTarget {
                ToolbarItem(placement: .topBarTrailing) {
                    DesktopButton(target: target, preview: true) {
                        if preview != nil { close() }
                        else {
                            preview = DesktopPresentation(controller: RemoteDesktopController(target: target, preview: true))
                        }
                    }
                }
            }
        }
        .task(id: preview?.id) {
            guard let ctrl = preview?.controller, ctrl.state == .idle, !Task.isCancelled else { return }
            await ctrl.start(model: model)
        }
        .onChange(of: model.networkGeneration) {
            guard let ctrl = preview?.controller else { return }
            Task { if ctrl.previewing { await ctrl.resume(model: model) } }
        }
        .onChange(of: phase) { _, p in
            if p == .background { close() }
        }
        .onChange(of: model.desktopTarget?.publicKey) { close() }
        .onChange(of: model.desktopTarget?.deviceID) { close() }
        .onDisappear { close() }
    }
}

private struct DesktopPeek: View {
    @Environment(AppModel.self) private var model
    @State private var waiting = false
    @Environment(\.verticalSizeClass) private var height
    let ctrl: RemoteDesktopController
    let name: String
    let expand: () -> Void
    let close: () -> Void

    private var failed: Bool {
        if case .failed = ctrl.state { return true }
        return false
    }

    private var ready: Bool { ctrl.state == .streaming && ctrl.hasPicture }

    private var status: LocalizedStringKey {
        if failed { return "预览暂不可用" }
        if waiting && !ready { return "还没有画面" }
        if ready { return ctrl.frozen ? "画面卡住" : "只看画面" }
        return ctrl.state == .reconnecting ? "重连中" : "连接中…"
    }

    var body: some View {
        HStack(spacing: 12) {
            if ctrl.fullScreenOnly {
                Image(systemName: "desktopcomputer")
                    .font(.title2).foregroundStyle(Pc.ink2)
                VStack(alignment: .leading, spacing: 3) {
                    Text(name).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                    Text("更新电脑端可预览").font(.caption).foregroundStyle(Pc.ink2)
                    Text("全屏连接可能中断其他设备的画面")
                        .font(.caption).foregroundStyle(Pc.ink2).fixedSize(horizontal: false, vertical: true)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                Button(action: expand) {
                    Text("全屏连接").font(.subheadline.weight(.semibold)).frame(minHeight: 44)
                }
                .buttonStyle(.plain).foregroundStyle(Pc.accent)
                .accessibilityIdentifier("desktop-open-full")
            } else {
                previewContent
            }
            Button(action: close) {
                Image(systemName: "xmark.circle.fill")
                    .font(.title3).foregroundStyle(Pc.ink3)
                    .frame(width: 44, height: 44).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭预览")
            .accessibilityIdentifier("desktop-close-preview")
        }
        .padding(.leading, 16).padding(.trailing, 6).padding(.vertical, 8)
        .background(Pc.well)
        .task(id: ctrl.state == .streaming && !ctrl.hasPicture) {
            waiting = false
            guard ctrl.state == .streaming, !ctrl.hasPicture else { return }
            do { try await Task.sleep(for: .seconds(3)) } catch { return }
            waiting = true
        }
    }

    @ViewBuilder private var previewContent: some View {
        ZStack {
            Color.black
            PreviewPicture(layer: ctrl.pipeline.displayLayer)
                .allowsHitTesting(false)
            if failed {
                Image(systemName: "exclamationmark.triangle").foregroundStyle(.orange)
            } else if !ready {
                ProgressView().tint(.white)
            }
        }
        .frame(maxWidth: height == .compact ? 120 : 180)
        .frame(height: height == .compact ? 68 : 94)
        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        .accessibilityElement()
        .accessibilityLabel("电脑画面")
        VStack(alignment: .leading, spacing: 2) {
            Text(name).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
            Text(status).font(.caption).foregroundStyle(Pc.ink2).lineLimit(1)
            Group {
                if waiting && !ready && !failed {
                    Button {
                        Task { if ctrl.previewing { await ctrl.resume(model: model) } }
                    } label: {
                        Label("重新连接", systemImage: "arrow.clockwise").frame(minHeight: 44)
                    }
                    .accessibilityIdentifier("desktop-retry-preview")
                } else {
                    Button(action: expand) {
                        Label(failed ? "查看原因" : ctrl.permissions.accessibility ? "接管" : "全屏查看",
                              systemImage: "arrow.up.left.and.arrow.down.right")
                            .frame(minHeight: 44)
                    }
                    .disabled(!ready && !failed)
                    .accessibilityIdentifier("desktop-takeover")
                }
            }
            .buttonStyle(.plain).foregroundStyle(Pc.accent)
            .font(.subheadline.weight(.semibold)).lineLimit(1).minimumScaleFactor(0.8)
        }
        .frame(minWidth: 86, maxWidth: .infinity, alignment: .leading)
    }
}

private struct PreviewPicture: UIViewRepresentable {
    let layer: AVSampleBufferDisplayLayer

    final class Picture: UIView {
        let video: AVSampleBufferDisplayLayer

        init(video: AVSampleBufferDisplayLayer) {
            self.video = video
            super.init(frame: .zero)
            layer.addSublayer(video)
        }

        required init?(coder: NSCoder) { fatalError() }

        override func layoutSubviews() {
            super.layoutSubviews()
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            if video.superlayer === layer { video.frame = bounds }
            CATransaction.commit()
        }
    }

    func makeUIView(context: Context) -> Picture {
        Picture(video: layer)
    }

    func updateUIView(_ view: Picture, context: Context) {}
}
