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
    case good, slow, stuck, reconnecting

    var word: String {
        switch self {
        case .good: String(localized: "流畅")
        case .slow: String(localized: "较慢")
        case .stuck: String(localized: "画面卡住")
        case .reconnecting: String(localized: "重连中")
        }
    }

    var symbol: String {
        switch self {
        case .good: "checkmark.circle.fill"
        case .slow: "tortoise.fill"
        case .stuck: "pause.circle.fill"
        case .reconnecting: "arrow.triangle.2.circlepath"
        }
    }

    var tint: Color {
        switch self {
        case .good: Color(red: 0.36, green: 0.84, blue: 0.5)
        case .slow: Color(red: 1, green: 0.78, blue: 0.27)
        case .stuck, .reconnecting: Color(red: 1, green: 0.62, blue: 0.35)
        }
    }
}

/// A round button's face, as large as a finger needs.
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
            .font(.system(size: 17, weight: .semibold))
            .foregroundStyle(on ? .black : ink)
            .frame(width: 44, height: 44)
            .background(on ? Color.white : RemoteDesktopLook.fill, in: Circle())
            .overlay(Circle().strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
            .contentShape(Circle())
    }
}

// MARK: - Waiting

struct RemoteDesktopWait: View {
    enum Kind: Equatable { case connecting(String), firstFrame }
    var kind: Kind
    @State private var long = false

    var body: some View {
        VStack(spacing: 14) {
            ProgressView().tint(.white).controlSize(.large)
            Group {
                switch kind {
                case .connecting(let name) where !name.isEmpty: Text("正在连接「\(name)」…")
                case .connecting: Text("正在连接远程桌面…")
                case .firstFrame: Text(long ? "还没有画面。电脑可能在休眠，轻点屏幕唤醒它" : "正在等待画面…")
                }
            }
            .font(.body)
            .foregroundStyle(.white)
            .multilineTextAlignment(.center)
        }
        .padding(32)
        .accessibilityElement(children: .combine)
        .task {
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
            Words(symbol: "point.3.connected.trianglepath.dotted", title: "手机和电脑连不成直连",
                  text: "聊天可以走中继，远程桌面的画面需要两边直接互连。",
                  steps: ["让手机和电脑连同一个 Wi-Fi", "手机开着 VPN 的话，先关掉", "常在外面用，可以在电脑上配置高速中继"])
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
            if status == .stuck {
                Text("电脑还在发画面，手机没有显示出来，正在恢复。").font(.subheadline).foregroundStyle(RemoteDesktopLook.faint)
            }
            if status == .slow {
                Text("网络跟不上画面，操作会有延迟。").font(.subheadline).foregroundStyle(RemoteDesktopLook.faint)
                if ctrl.prefs.quality != .saver {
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
                row("连接方式", ctrl.transportLabel.isEmpty ? "—" : ctrl.transportLabel)
                row("往返延迟", ctrl.roundTripMs.map { String(localized: "\($0) 毫秒") } ?? "—")
                row("流畅度", ctrl.fps == 0 ? String(localized: "画面静止") : String(localized: "每秒 \(ctrl.fps) 帧"))
                row("画质", "\(ctrl.prefs.quality.title) · \(ctrl.videoWidth)×\(ctrl.videoHeight)")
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
    var windows: [ScreenWindow]?
    var current: UInt32?
    var maxHeight: CGFloat
    var pick: (UInt32?) -> Void
    var close: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text("看哪个窗口").font(.headline).accessibilityAddTraits(.isHeader)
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
                    row("display", String(localized: "整个屏幕"), nil, chosen: current == nil) { pick(nil) }
                    if let windows {
                        ForEach(windows) { w in
                            row("macwindow", w.title.flatMap { $0.isEmpty ? nil : $0 } ?? w.app, w.app, chosen: current == w.id) { pick(w.id) }
                        }
                        if windows.isEmpty {
                            Text("电脑上现在没有打开的窗口").font(.subheadline).foregroundStyle(RemoteDesktopLook.faint).padding(18)
                        }
                    } else {
                        ProgressView().tint(.white).padding(18)
                    }
                }
                .padding(.bottom, 8)
            }
            .scrollBounceBehavior(.basedOnSize)
        }
        .foregroundStyle(.white)
        .frame(maxWidth: 420, maxHeight: maxHeight)
        .fixedSize(horizontal: false, vertical: (windows?.count ?? 0) < 5)
        .background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 18, style: .continuous).strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
        .padding(12)
        .accessibilityAddTraits(.isModal)
    }

    private func row(_ symbol: String, _ title: String, _ about: String?, chosen: Bool, _ act: @escaping () -> Void) -> some View {
        Button(action: act) {
            HStack(spacing: 14) {
                Image(systemName: symbol).font(.body).foregroundStyle(RemoteDesktopLook.faint).frame(width: 24).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(title).font(.body).lineLimit(1)
                    if let about, about != title { Text(about).font(.footnote).foregroundStyle(RemoteDesktopLook.faint).lineLimit(1) }
                }
                Spacer(minLength: 0)
                if chosen { Image(systemName: "checkmark").font(.body.weight(.semibold)).accessibilityHidden(true) }
            }
            .padding(.horizontal, 18)
            .frame(minHeight: 52)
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

/// The keys a phone's keyboard lacks, right above it.
struct RemoteDesktopKeys: View {
    var ctrl: RemoteDesktopController
    @Binding var functionKeys: Bool

    private static let fade: CGFloat = 32

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if !ctrl.composing.isEmpty {
                Text(ctrl.composing)
                    .font(.subheadline)
                    .foregroundStyle(.white)
                    .lineLimit(1)
                    .padding(.horizontal, 12)
                    .frame(minHeight: 32)
                    .background(RemoteDesktopLook.fill, in: Capsule())
            }
            HStack(spacing: 0) {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        modifier("command", "Command", MacKey.command)
                        modifier("control", "Control", MacKey.control)
                        modifier("option", "Option", MacKey.option)
                        modifier("shift", "Shift", MacKey.shift)
                        key("Esc", MacKey.escape)
                        key("Tab", MacKey.tab)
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
                    .padding(.leading, 6)
                    // Past the fade, so the last key can be scrolled clear of it.
                    .padding(.trailing, Self.fade)
                }
                // Keys go on past the edge.
                .mask {
                    HStack(spacing: 0) {
                        Color.black
                        LinearGradient(colors: [.black, .clear], startPoint: .leading, endPoint: .trailing).frame(width: Self.fade)
                    }
                }
                Divider().frame(height: 26).overlay(RemoteDesktopLook.edge)
                Menu {
                    ForEach(MacShortcut.allCases, id: \.self) { s in
                        Button { ctrl.send(s) } label: { Text(verbatim: "\(s.title)  \(s.keys)") }
                    }
                } label: {
                    Text("快捷键").font(.subheadline.weight(.semibold)).foregroundStyle(.white)
                        .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                        .padding(.horizontal, 12).frame(height: 44).contentShape(Rectangle())
                }
                .menuOrder(.fixed)
                .buttonStyle(.plain)
            }
            // The canvas counts on the row's height.
            .frame(height: RemoteDesktopCanvas.keyBarHeight - 8)
            .background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
            .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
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
            .font(.subheadline.weight(.semibold))
            .dynamicTypeSize(...DynamicTypeSize.xxLarge)
            .foregroundStyle(on ? .black : .white)
            .frame(minWidth: 24)
            .padding(.horizontal, 9)
            .frame(height: 34)
            .background(on ? Color.white : .white.opacity(0.16), in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
    }
}
