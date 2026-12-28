import AlcoveKit
import SwiftUI

/// One dark look for everything around the picture. Not the app's colors:
/// it has to read over whatever the computer shows, by day and by night.
enum RemoteDesktopLook {
    static let fill = Color(white: 0.13).opacity(0.88)
    static let panel = Color(white: 0.11)
    static let edge = Color.white.opacity(0.16)
    static let faint = Color.white.opacity(0.72)
}

/// Each has its own sign and word, so color is only a help.
enum RemoteDesktopStatus {
    case good, slow, stuck, reconnecting, inputStalled, viewOnly

    var word: String {
        switch self {
        case .inputStalled: String(localized: "输入待确认")
        case .viewOnly: String(localized: "只看画面")
        case .good: String(localized: "流畅")
        case .slow: String(localized: "较慢")
        case .stuck: String(localized: "画面卡住")
        case .reconnecting: String(localized: "重连中")
        }
    }

    var symbol: String {
        switch self {
        case .inputStalled: "hand.raised.fill"
        case .viewOnly: "eye.fill"
        case .good: "checkmark.circle.fill"
        case .slow: "tortoise.fill"
        case .stuck: "pause.circle.fill"
        case .reconnecting: "arrow.triangle.2.circlepath"
        }
    }

    var tint: Color {
        switch self {
        case .good: Color(red: 0.36, green: 0.84, blue: 0.5)
        case .slow, .viewOnly: Color(red: 1, green: 0.78, blue: 0.27)
        case .stuck, .reconnecting, .inputStalled: Color(red: 1, green: 0.62, blue: 0.35)
        }
    }
}

/// Keep the 30-point face separate from the finger target.
struct RemoteDesktopIcon: View {
    var name: String
    var on = false
    var ink = Color.white

    init(_ name: String, on: Bool = false, ink: Color = .white) {
        self.name = name
        self.on = on
        self.ink = ink
    }

    var body: some View {
        Image(systemName: name)
            .font(.system(size: 13, weight: .semibold))
            .foregroundStyle(on ? .black : ink)
            .frame(width: 30, height: 30)
            .background(on ? Color.white : RemoteDesktopLook.fill, in: Circle())
            .overlay(Circle().strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
            .frame(width: 40, height: 44)
            .contentShape(Rectangle())
    }
}

// MARK: - Waiting

struct RemoteDesktopWait: View {
    enum Kind: Equatable { case connecting(String), firstFrame }
    var kind: Kind
    var retry: (() -> Void)? = nil
    @State private var long = false

    var body: some View {
        VStack(spacing: 14) {
            ProgressView().tint(.white).controlSize(.large)
            Group {
                switch kind {
                case .connecting(let name) where !name.isEmpty: Text("正在连接「\(name)」…")
                case .connecting: Text("正在连接远程桌面…")
                case .firstFrame: Text(long ? "还没有画面，请确认电脑已唤醒" : "正在等待画面…")
                }
            }
            .font(.body)
            .foregroundStyle(.white)
            .multilineTextAlignment(.center)
            if long, let retry {
                Button("重新连接", action: retry)
                    .font(.body.weight(.semibold)).tint(.white).buttonStyle(.bordered)
                    .controlSize(.large).accessibilityIdentifier("desktop-retry-picture")
            }
        }
        .padding(32)
        .accessibilityElement(children: .contain)
        .task(id: kind) {
            long = false
            guard kind == .firstFrame else { return }
            do { try await Task.sleep(for: .seconds(3)) } catch { return }
            long = true
        }
    }
}

/// macOS takes a few seconds to bring up a display.
struct RemoteDesktopReshaping: View {
    @State private var shown = false

    var body: some View {
        HStack(spacing: 12) {
            ProgressView().tint(.white)
            Text("正在适配手机屏幕…").font(.subheadline.weight(.medium)).foregroundStyle(.white)
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 14)
        .background(RemoteDesktopLook.panel, in: Capsule())
        .opacity(shown ? 1 : 0)
        .accessibilityElement(children: .combine)
        .task {
            do { try await Task.sleep(for: .milliseconds(500)) } catch { return }
            shown = true
        }
    }
}

/// Over the last picture while the connection comes back.
struct RemoteDesktopDim: View {
    var retry: () -> Void
    @Environment(\.accessibilityReduceMotion) private var still
    @State private var shown = false

    var body: some View {
        ZStack {
            Color.black.opacity(0.5).ignoresSafeArea()
            VStack(spacing: 12) {
                ProgressView().tint(.white).controlSize(.large)
                Text("正在重新连接").font(.headline).foregroundStyle(.white)
                Text("画面停在断开前").font(.subheadline).foregroundStyle(RemoteDesktopLook.faint)
                Button(action: retry) {
                    Text("现在就试").font(.subheadline.weight(.semibold)).frame(minHeight: 44).padding(.horizontal, 18)
                }
                .buttonStyle(.plain)
                .foregroundStyle(.white)
                .background(.white.opacity(0.16), in: Capsule())
                .padding(.top, 4)
            }
            .padding(.horizontal, 28)
            .padding(.vertical, 22)
            .background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 22, style: .continuous))
        }
        .opacity(shown ? 1 : 0)
        .task {
            // A quick switch of paths is over before this needs to show.
            do { try await Task.sleep(for: .milliseconds(400)) } catch { return }
            withAnimation(still ? nil : .easeOut(duration: 0.25)) { shown = true }
            AccessibilityNotification.Announcement(String(localized: "正在重新连接")).post()
        }
    }
}

// MARK: - Failure

struct RemoteDesktopFailure: View {
    var why: ScreenFailure
    var retry: () -> Void
    var close: () -> Void

    private struct Words {
        var symbol: String
        var title: LocalizedStringKey
        var text: LocalizedStringKey
        var steps: [LocalizedStringKey]
    }

    private var words: Words {
        switch why.kind {
        case .screenRecording:
            Words(symbol: "rectangle.dashed.badge.record", title: "电脑没有允许录屏",
                  text: "macOS 需要你允许 Alcove 录制屏幕，手机才看得到画面。",
                  steps: ["在电脑上打开 Alcove 的「设置 › 设备」", "在「远程桌面权限」里给「屏幕录制」添加权限", "回到手机，点重试"])
        case .offline:
            Words(symbol: "desktopcomputer.trianglebadge.exclamationmark", title: "连不上电脑",
                  text: "电脑可能在睡眠、关机，或者没有联网。",
                  steps: ["唤醒电脑，确认它能上网", "确认电脑上的 Alcove 开着", "回到手机，点重试"])
        case .outdated:
            Words(symbol: "arrow.down.circle", title: "电脑上的 Alcove 需要更新",
                  text: "这个版本还没有远程桌面要用的功能。",
                  steps: ["在电脑上把 Alcove 更新到最新版", "回到手机，点重试"])
        case .noPath:
            Words(symbol: "point.3.connected.trianglepath.dotted", title: "暂时无法显示桌面",
                  text: "聊天和桌面使用的线路不同。当前直连失败，也没有可用的高速中继。",
                  steps: ["让手机和电脑连同一个 Wi-Fi", "切换网络后重试", "在电脑「设置 › 设备」检查高速中继"])
        case .noNetwork:
            Words(symbol: "wifi.slash", title: "手机没有网络", text: "网络恢复后会自动重新连接。",
                  steps: ["检查 Wi-Fi 或蜂窝数据"])
        case .unsupported:
            Words(symbol: "display", title: "这台电脑不支持远程桌面", text: "远程桌面需要 macOS 13 或更新版本的 Mac。", steps: [])
        case .refused:
            Words(symbol: "lock.laptopcomputer", title: "电脑不允许这部手机操作",
                  text: "可以在电脑上 Alcove 的「设置 › 设备」里修改。", steps: [])
        case .replaced:
            Words(symbol: "rectangle.on.rectangle", title: "另一台设备正在观看", text: "同一时间只能有一台设备观看这台电脑。",
                  steps: ["要在这部手机上看，点重试"])
        case .other:
            Words(symbol: "exclamationmark.triangle", title: "无法建立远程桌面连接", text: "电脑上的屏幕共享没有启动起来。",
                  steps: ["点重试", "还是不行，就在电脑上重新打开 Alcove"])
        }
    }

    /// The other causes say it all; these leave something to add.
    private var detail: String? {
        guard !why.detail.isEmpty else { return nil }
        switch why.kind {
        case .noPath, .refused, .other, .unsupported: return why.detail
        default: return nil
        }
    }

    var body: some View {
        ViewThatFits(in: .vertical) {
            content
            ScrollView { content }
        }
    }

    private var content: some View {
        let w = words
        return VStack(spacing: 14) {
            Image(systemName: w.symbol)
                .scaledFont(40, weight: .light, relativeTo: .largeTitle)
                .foregroundStyle(.white.opacity(0.9))
                .accessibilityHidden(true)
            VStack(spacing: 8) {
                Text(w.title).font(.title3.weight(.semibold)).foregroundStyle(.white)
                    .accessibilityAddTraits(.isHeader)
                Text(w.text).font(.subheadline).foregroundStyle(RemoteDesktopLook.faint)
                if let detail { Text(detail).font(.footnote).foregroundStyle(RemoteDesktopLook.faint) }
            }
            .multilineTextAlignment(.center)
            if !w.steps.isEmpty {
                VStack(alignment: .leading, spacing: 10) {
                    ForEach(Array(w.steps.enumerated()), id: \.offset) { i, step in
                        HStack(alignment: .firstTextBaseline, spacing: 10) {
                            Text("\(i + 1)").monospacedDigit().foregroundStyle(RemoteDesktopLook.faint)
                            Text(step).foregroundStyle(.white).fixedSize(horizontal: false, vertical: true)
                        }
                        .accessibilityElement(children: .combine)
                    }
                }
                .font(.subheadline)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(16)
                .background(Color(white: 0.12), in: RoundedRectangle(cornerRadius: 16, style: .continuous))
            }
            HStack(spacing: 12) {
                button("关闭", .white, .white.opacity(0.16), close)
                button("重试", .black, .white, retry)
            }
            .padding(.top, 4)
        }
        .frame(maxWidth: 380)
        .padding(.horizontal, 24)
        .padding(.vertical, 12)
        .frame(maxWidth: .infinity)
    }

    private func button(_ title: LocalizedStringKey, _ ink: Color, _ fill: Color, _ act: @escaping () -> Void) -> some View {
        Button(action: act) {
            Text(title).font(.body.weight(.semibold)).foregroundStyle(ink)
                .frame(maxWidth: .infinity, minHeight: 48)
                .background(fill, in: Capsule())
        }
        .buttonStyle(.plain)
    }
}

// MARK: - Info

struct RemoteDesktopInfo: View {
    var ctrl: RemoteDesktopController
    var status: RemoteDesktopStatus
    var network: String?
    var maxHeight: CGFloat
    var close: () -> Void
    var save: () -> Void
    @State private var details = false
    @State private var height: CGFloat = 0

    var body: some View {
        ScrollView {
            content
                .background(GeometryReader { g in
                    Color.clear.onAppear { height = g.size.height }.onChange(of: g.size.height) { _, h in height = h }
                })
        }
        .scrollBounceBehavior(.basedOnSize)
        .frame(maxWidth: 380)
        .frame(height: min(max(height, 1), maxHeight))
        .background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 18, style: .continuous).strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
    }

    private var content: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .center, spacing: 10) {
                Image(systemName: status.symbol).foregroundStyle(status.tint).font(.title3).accessibilityHidden(true)
                Text(status.word).font(.headline).foregroundStyle(.white).accessibilityAddTraits(.isHeader)
                Spacer(minLength: 0)
                Button(action: close) {
                    Image(systemName: "xmark").font(.system(size: 14, weight: .semibold)).foregroundStyle(RemoteDesktopLook.faint)
                        .frame(width: 44, height: 44).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("关闭连接信息")
            }
            .padding(.trailing, -12)
            if status == .inputStalled {
                Text("输入尚未确认，请先检查画面。重连不会重发点击或文字。")
                    .font(.subheadline).foregroundStyle(RemoteDesktopLook.faint)
            }
            if status == .stuck {
                Text("电脑还在发画面，手机没有显示出来，正在恢复。").font(.subheadline).foregroundStyle(RemoteDesktopLook.faint)
            }
            if status == .slow {
                Text("网络跟不上画面，操作会有延迟。").font(.subheadline).foregroundStyle(RemoteDesktopLook.faint)
                if ctrl.effectiveQuality != .saver {
                    Button(action: save) {
                        Text("换成省流量画质").font(.subheadline.weight(.semibold)).foregroundStyle(.black)
                            .frame(maxWidth: .infinity, minHeight: 44).background(.white, in: Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }
            if !ctrl.permissions.accessibility {
                Label("只能看，不能操作。在电脑上 Alcove 的「设置 › 设备」里给「辅助功能」添加权限。", systemImage: "hand.raised.slash")
                    .font(.subheadline).foregroundStyle(RemoteDesktopStatus.slow.tint)
            }
            VStack(spacing: 10) {
                row("会话连接", ctrl.chatPath)
                row("画面连接", ctrl.transportLabel.isEmpty ? "—" : ctrl.transportLabel)
                row("输入确认", ctrl.inputStatus)
                row("画面传输往返", ctrl.roundTripMs.map { String(localized: "\($0) 毫秒") } ?? "—")
                row("流畅度", ctrl.fps == 0 ? String(localized: "画面静止") : String(localized: "每秒 \(ctrl.fps) 帧"))
                let quality = ctrl.saving ? String(localized: "自动 · 暂时省流量") : ctrl.prefs.quality.title
                row("画质", "\(quality) · \(ctrl.videoWidth)×\(ctrl.videoHeight)")
                row("已用流量", ByteCountFormatter.string(fromByteCount: Int64(ctrl.receivedBytes), countStyle: .file))
                if ctrl.usingFastRelay { row("含传输开销", String(localized: "高画质约 2.5 GB/小时")) }
            }
            Divider().overlay(RemoteDesktopLook.edge)
            Button { details.toggle() } label: {
                HStack {
                    Text("排查用的细节").font(.subheadline)
                    Spacer(minLength: 0)
                    Image(systemName: details ? "chevron.up" : "chevron.down").font(.footnote.weight(.semibold))
                }
                .foregroundStyle(RemoteDesktopLook.faint)
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityValue(details ? "已展开" : "已收起")
            .padding(.vertical, -8)
            if details {
                VStack(spacing: 10) {
                    row("首帧就绪", ctrl.firstPictureMs.map { String(localized: "\($0) 毫秒") } ?? "—")
                    row("本机网络", network ?? String(localized: "检测中…"))
                    row("实时码率", ctrl.bitrateKbps >= 1000 ? String(format: "%.1f Mbps", Double(ctrl.bitrateKbps) / 1000) : "\(ctrl.bitrateKbps) kbps")
                    row("已收帧数", String(localized: "视频 \(ctrl.videoFramesReceived) · 音频 \(ctrl.audioFramesReceived)"))
                    row("解码状态", ctrl.decoderStatus)
                    row("屏幕录制", granted(ctrl.permissions.screenRecording))
                    row("辅助功能", granted(ctrl.permissions.accessibility))
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 6)
        .padding(.bottom, 14)
    }

    private func granted(_ yes: Bool) -> String { yes ? String(localized: "已授权") : String(localized: "未授权") }

    private func row(_ title: LocalizedStringKey, _ value: String) -> some View {
        ViewThatFits(in: .horizontal) {
            HStack(alignment: .firstTextBaseline, spacing: 16) {
                Text(title).foregroundStyle(RemoteDesktopLook.faint).lineLimit(1)
                Spacer(minLength: 0)
                Text(value).monospacedDigit().foregroundStyle(.white).lineLimit(1)
            }
            VStack(alignment: .leading, spacing: 2) {
                Text(title).foregroundStyle(RemoteDesktopLook.faint)
                Text(value).monospacedDigit().foregroundStyle(.white)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .font(.subheadline)
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Windows

/// The computer's windows, to see one alone. Drawn in the page: a sheet of
/// the system's own can close itself when a folding phone changes shape.
struct RemoteDesktopWindows: View {
    @Environment(AppModel.self) private var model
    let ctrl: RemoteDesktopController
    var windows: [ScreenWindow]?
    var listFailed: Bool
    var maxHeight: CGFloat
    var close: () -> Void

    private var current: UInt32? { ctrl.windowID }
    private var fitting: Bool { ctrl.fitting }

    private func pick(_ id: UInt32?) {
        close()
        Task { await ctrl.watch(window: id, model: model) }
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text("显示与窗口").font(.headline).accessibilityAddTraits(.isHeader)
                Spacer(minLength: 0)
                Button(action: close) {
                    Image(systemName: "xmark").font(.system(size: 14, weight: .semibold)).foregroundStyle(RemoteDesktopLook.faint)
                        .frame(width: 44, height: 44).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("关闭")
            }
            .padding(.leading, 18)
            .padding(.trailing, 6)
            .padding(.top, 4)
            ScrollView {
                VStack(spacing: 0) {
                    if ctrl.offersFit {
                        Button {
                            let on = !fitting
                            close()
                            Task { await ctrl.setFit(on, model: model) }
                        } label: {
                            VStack(alignment: .leading, spacing: 6) {
                                HStack {
                                    Label("适配手机屏幕", systemImage: "iphone").font(.body.weight(.medium))
                                    Spacer()
                                    Text(fitting ? "已打开" : "已关闭")
                                        .font(.subheadline).foregroundStyle(fitting ? .green : RemoteDesktopLook.faint)
                                }
                                Text(current == nil
                                     ? "在 Mac 上创建临时显示器，移动可调整的窗口。记住这台电脑的选择，断开后尝试还原。"
                                     : "在 Mac 上调整所选窗口的大小。记住这台电脑的选择，断开后尝试还原。")
                                    .font(.footnote).foregroundStyle(RemoteDesktopLook.faint)
                                    .multilineTextAlignment(.leading).fixedSize(horizontal: false, vertical: true)
                            }
                            .padding(14).background(RemoteDesktopLook.fill, in: RoundedRectangle(cornerRadius: 12))
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("desktop-phone-fit")
                        .padding(.horizontal, 12).padding(.bottom, 6)
                    }
                    if ctrl.displays.count > 1 {
                        ForEach(ctrl.displays) { display in
                            row("display", display.name, "\(display.width) × \(display.height)",
                                chosen: current == nil && ctrl.source?.phoneDisplay != true && ctrl.activeDisplayID == display.id) {
                                close()
                                Task { await ctrl.switchDisplay(display.id, model: model) }
                            }
                        }
                        Divider().overlay(RemoteDesktopLook.edge)
                    } else if ctrl.canWindow {
                        row("display", String(localized: "整个屏幕"), nil, chosen: current == nil && ctrl.source?.phoneDisplay != true) {
                            if let display = ctrl.displays.first {
                                close()
                                Task { await ctrl.switchDisplay(display.id, model: model) }
                            } else { pick(nil) }
                        }
                    }
                    if let windows {
                        ForEach(windows) { w in
                            row("macwindow", w.title.flatMap { $0.isEmpty ? nil : $0 } ?? w.app, w.app, chosen: current == w.id, thumbnail: w.thumbnail) { pick(w.id) }
                        }
                        if windows.isEmpty {
                            Text("电脑上现在没有打开的窗口").font(.subheadline).foregroundStyle(RemoteDesktopLook.faint).padding(18)
                        }
                    } else if listFailed {
                        Text("窗口列表暂不可用，重新打开「显示与窗口」再试")
                            .font(.subheadline).foregroundStyle(RemoteDesktopLook.faint).padding(18)
                    } else if ctrl.canWindow {
                        ProgressView().tint(.white).padding(18)
                    }
                }
                .padding(.bottom, 8)
            }
            .scrollBounceBehavior(.basedOnSize)
        }
        .foregroundStyle(.white)
        .frame(maxWidth: 420, maxHeight: maxHeight)
        .fixedSize(horizontal: false, vertical: (windows?.count ?? 0) + ctrl.displays.count < 6 && maxHeight > 540)
        .background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 18, style: .continuous).strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
        .padding(12)
        .accessibilityAddTraits(.isModal)
    }

    private func row(_ symbol: String, _ title: String, _ about: String?, chosen: Bool, thumbnail: Data? = nil, _ act: @escaping () -> Void) -> some View {
        Button(action: act) {
            HStack(spacing: 14) {
                Group {
                    if let thumbnail, thumbnail.count <= 16 * 1024, let image = UIImage(data: thumbnail),
                       image.size.width <= 192, image.size.height <= 120 {
                        Image(uiImage: image).resizable().scaledToFit().clipShape(RoundedRectangle(cornerRadius: 4))
                    } else {
                        Image(systemName: symbol).font(.title3).foregroundStyle(RemoteDesktopLook.faint)
                    }
                }
                .frame(width: 72, height: 46)
                .background(Color.white.opacity(0.06), in: RoundedRectangle(cornerRadius: 6))
                .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(title).font(.body).lineLimit(1)
                    if let about, about != title { Text(about).font(.footnote).foregroundStyle(RemoteDesktopLook.faint).lineLimit(1) }
                }
                Spacer(minLength: 0)
                if chosen { Image(systemName: "checkmark").font(.body.weight(.semibold)).accessibilityHidden(true) }
            }
            .padding(.horizontal, 18)
            .frame(minHeight: 64)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(chosen ? .isSelected : [])
    }
}

// MARK: - Gestures

struct RemoteDesktopGestures: View {
    var trackpad: Bool
    var close: () -> Void

    var body: some View {
        ViewThatFits(in: .vertical) {
            card
            ScrollView { card }
        }
        .padding(12)
    }

    private var card: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(trackpad ? "触控板模式" : "直触模式").font(.headline).accessibilityAddTraits(.isHeader)
            row("轻点", trackpad ? "在指针处单击，连点两下是双击" : "单击，连点两下是双击")
            row("单指滑动", trackpad ? "移动指针" : "滚动页面；画面放大后左右移动画面")
            row("双指滑动", "滚动页面")
            row("双指捏合", "放大、缩小画面")
            row("长按", "右键，按住再移动是拖拽")
            row("双指轻点", "右键")
            Button(action: close) {
                Text("知道了").font(.body.weight(.semibold)).foregroundStyle(.black)
                    .frame(maxWidth: .infinity, minHeight: 48).background(.white, in: Capsule())
            }
            .buttonStyle(.plain)
            .padding(.top, 2)
        }
        .foregroundStyle(.white)
        .padding(18)
        .frame(maxWidth: 360)
        .background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        .accessibilityAddTraits(.isModal)
    }

    private func row(_ name: LocalizedStringKey, _ does: LocalizedStringKey) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Text(name).font(.subheadline.weight(.semibold)).frame(width: 72, alignment: .leading)
            Text(does).font(.subheadline).foregroundStyle(RemoteDesktopLook.faint).fixedSize(horizontal: false, vertical: true)
        }
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Keys

struct RemoteDesktopMouseButtons: View {
    let ctrl: RemoteDesktopController
    let collapse: () -> Void

    var body: some View {
        HStack(spacing: 0) {
            Button(action: collapse) {
                Image(systemName: "chevron.down")
                    .font(.system(size: 12, weight: .semibold))
                    .frame(width: 40, height: 40).contentShape(Rectangle())
            }
            .accessibilityLabel("收起触控板")
            .accessibilityIdentifier("desktop-collapse-pad")
            HStack(spacing: 0) {
                button("左键", .left)
                Divider().frame(height: 14)
                button("双击", .double)
                Divider().frame(height: 14)
                button("右键", .right)
            }
            .disabled(!ctrl.canInput)
            .frame(maxWidth: 296)
            .background { Capsule().fill(.white.opacity(0.07)).frame(height: 30) }
            Color.clear.frame(width: 40, height: 1)
        }
        .frame(maxWidth: .infinity)
        .frame(height: RemoteDesktopLayout.mouseRow)
        .foregroundStyle(RemoteDesktopLook.faint)
        .buttonStyle(.plain)
    }

    private func button(_ title: LocalizedStringKey, _ action: ScreenTouch.PointerButton) -> some View {
        Button { ctrl.canvas?.press(action) } label: {
            Text(title)
                .font(.caption.weight(.medium))
                .dynamicTypeSize(...DynamicTypeSize.xLarge)
                .lineLimit(1).minimumScaleFactor(0.72)
                .frame(maxWidth: .infinity, minHeight: 40)
                .contentShape(Rectangle())
        }
    }
}

/// The same commands are available with or without the software keyboard.
struct RemoteDesktopShortcuts: View {
    let ctrl: RemoteDesktopController
    var side = false

    var body: some View {
        Menu {
            if side, ctrl.prefs.trackpad {
                Section {
                    Button("左键") { ctrl.canvas?.press(.left) }
                    Button("双击") { ctrl.canvas?.press(.double) }
                    Button("右键") { ctrl.canvas?.press(.right) }
                }
            }
            if side {
                Section {
                    Button("Esc") { ctrl.sendKey(MacKey.escape) }
                    Button("Tab") { ctrl.sendKey(MacKey.tab) }
                    Button("回车") { ctrl.sendKey(MacKey.returnKey) }
                    ForEach(ctrl.keyLayout.actions, id: \.code) { action in
                        Button(action.title) { ctrl.send(action) }
                    }
                }
            }
            Section {
                ForEach(MacShortcut.allCases, id: \.self) { s in
                    Button { ctrl.send(s) } label: { Text(verbatim: "\(s.title)  \(s.keys)") }
                }
            }
        } label: {
            if side {
                RemoteDesktopIcon("command")
            } else {
                HStack(spacing: 4) {
                    Text("快捷键")
                    Image(systemName: "chevron.up").font(.caption2.weight(.bold))
                }
                .font(.footnote.weight(.medium)).foregroundStyle(.white)
                .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                .fixedSize().padding(.horizontal, 10).frame(height: 44).contentShape(Rectangle())
            }
        }
        .menuOrder(.fixed)
        .buttonStyle(.plain)
        .disabled(!ctrl.canInput)
        .accessibilityLabel("快捷键")
        .accessibilityIdentifier("desktop-shortcuts")
    }
}

/// Common actions stay in reach when the keyboard is closed. While typing,
/// keep the modifier row and leave the hide button usable during a stall.
struct RemoteDesktopKeys: View {
    var ctrl: RemoteDesktopController
    @Binding var functionKeys: Bool
    var showsAppStrip = false
    var switchApps: (() -> Void)?
    var restorePad: (() -> Void)?

    private static let fade: CGFloat = 20

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if ctrl.keyboardUp, !ctrl.composing.isEmpty {
                Text(ctrl.composing)
                    .font(.subheadline)
                    .foregroundStyle(.white)
                    .lineLimit(1)
                    .padding(.horizontal, 12)
                    .frame(minHeight: 32)
                    .background(RemoteDesktopLook.fill, in: Capsule())
            }
            HStack(spacing: 0) {
                if let restorePad {
                    Button(action: restorePad) {
                        chip(Label("触控板", systemImage: "chevron.up"), on: false)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("展开触控板")
                    .accessibilityIdentifier("desktop-expand-pad")
                }
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 0) {
                        if !ctrl.keyboardUp {
                            key("Esc", MacKey.escape)
                        }
                        ForEach(ctrl.keyLayout.actions, id: \.code) { action in
                            Button { ctrl.send(action) } label: { chip(Text(verbatim: action.title), on: false) }
                                .buttonStyle(.plain)
                        }
                        if !ctrl.keyboardUp {
                            key("Tab", MacKey.tab)
                            ForEach(MacShortcut.favorites.filter { !showsAppStrip || $0 != .switchApp }, id: \.self) { s in
                                Button {
                                    if s == .switchApp, let switchApps { switchApps() } else { ctrl.send(s) }
                                } label: { chip(Text(verbatim: s.title), on: false) }
                                    .buttonStyle(.plain)
                            }
                            key("↵", MacKey.returnKey, "回车")
                        }
                        if ctrl.keyboardUp {
                            modifier("command", "Command", MacKey.command)
                            modifier("control", "Control", MacKey.control)
                            modifier("option", "Option", MacKey.option)
                            modifier("shift", "Shift", MacKey.shift)
                            key("Esc", MacKey.escape)
                            key("Tab", MacKey.tab)
                        }
                        key("←", MacKey.left, "左")
                        key("↑", MacKey.up, "上")
                        key("↓", MacKey.down, "下")
                        key("→", MacKey.right, "右")
                        key("⌦", MacKey.forwardDelete, "向前删除")
                        key("Home", MacKey.home)
                        key("End", MacKey.end)
                        key("PgUp", MacKey.pageUp)
                        key("PgDn", MacKey.pageDown)
                        toggle("F1 到 F12", on: functionKeys) { functionKeys.toggle() } face: {
                            Text(verbatim: functionKeys ? "F1–12 ‹" : "F1–12 ›")
                        }
                        if functionKeys {
                            ForEach(Array(MacKey.function.enumerated()), id: \.offset) { i, code in key("F\(i + 1)", code) }
                        }
                    }
                    .padding(.leading, 1)
                    // Past the fade, so the last key can be scrolled clear of it.
                    .padding(.trailing, Self.fade)
                    .disabled(!ctrl.canInput)
                }
                .id("\(ctrl.keyboardUp)-\(ctrl.keyLayout.rawValue)")
                // Keys go on past the edge.
                .mask {
                    HStack(spacing: 0) {
                        Color.black
                        LinearGradient(colors: [.black, .clear], startPoint: .leading, endPoint: .trailing).frame(width: Self.fade)
                    }
                }
                Divider().frame(height: 20).overlay(RemoteDesktopLook.edge)
                RemoteDesktopShortcuts(ctrl: ctrl)
                if ctrl.keyboardUp {
                    Button { ctrl.canvas?.toggleKeyboard() } label: {
                        Image(systemName: "keyboard.chevron.compact.down")
                            .foregroundStyle(.white).frame(width: 44, height: 44).contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("收起键盘")
                    .accessibilityIdentifier("desktop-hide-keys")
                }
            }
            // The canvas counts on the row's height.
            .frame(height: RemoteDesktopLayout.row)
            .background(Color.black)
        }
    }

    private func modifier(_ symbol: String, _ name: LocalizedStringKey, _ mask: UInt32) -> some View {
        toggle(name, on: ctrl.modifiers & mask != 0) { ctrl.modifiers ^= mask } face: { Image(systemName: symbol) }
    }

    private func toggle(_ name: LocalizedStringKey, on: Bool, _ act: @escaping () -> Void, @ViewBuilder face: @escaping () -> some View) -> some View {
        Button(action: act) { chip(face(), on: on) }
            .buttonStyle(.plain)
            .accessibilityLabel(name)
            .accessibilityAddTraits(on ? .isSelected : [])
    }

    private func key(_ title: String, _ code: UInt16, _ name: LocalizedStringKey? = nil) -> some View {
        Button { ctrl.sendKey(code) } label: { chip(Text(verbatim: title), on: false) }
            .buttonStyle(.plain)
            .buttonRepeatBehavior(.enabled)
            .accessibilityLabel(name ?? LocalizedStringKey(title))
    }

    private func chip(_ face: some View, on: Bool) -> some View {
        face
            .font(.footnote.weight(.medium))
            .dynamicTypeSize(...DynamicTypeSize.xxLarge)
            .foregroundStyle(on ? .black : .white)
            .lineLimit(1)
            .padding(.horizontal, 8)
            .frame(minWidth: 34, minHeight: 32)
            .background(on ? Color.white : RemoteDesktopLook.fill, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            .padding(.horizontal, 3)
            .frame(height: RemoteDesktopLayout.row)
            .contentShape(Rectangle())
    }
}
