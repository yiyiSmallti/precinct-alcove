import AlcoveKit
import SwiftUI
import UIKit

/// The Mac's screen on a black stage, and the few controls around it.
struct RemoteDesktopView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @Environment(\.accessibilityReduceMotion) private var still
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver
    @Environment(\.accessibilitySwitchControlEnabled) private var switchControl
    @State private var ctrl = RemoteDesktopController()
    @State private var showInfo = false
    @State private var showGestures = false
    @State private var showWindows = false
    @State private var windows: [ScreenWindow]?
    @State private var controlsShown = true
    /// Counts touches of the controls; each starts their few seconds over.
    @State private var used = 0
    @State private var functionKeys = false
    @AppStorage("remoteDesktop.gesturesSeen") private var gesturesSeen = false

    #if DEBUG
    private let demo: RemoteDesktopDemo?
    init(demo: RemoteDesktopDemo) { self.demo = demo }
    init() { demo = nil }
    #endif

    private static let fadeAfter: TimeInterval = 4

    private var trackpad: Bool { ctrl.prefs.trackpad }
    private var live: Bool { ctrl.state == .streaming || ctrl.state == .reconnecting }
    private var mayFade: Bool {
        ctrl.state == .streaming && ctrl.hasPicture && !showInfo && !showGestures && !showWindows
            && !ctrl.keyboardUp && !voiceOver && !switchControl
    }

    var body: some View {
        GeometryReader { geo in
            // Bars go where the picture leaves room: above it on an upright
            // phone, beside it on one held sideways.
            let upright = geo.size.height + geo.safeAreaInsets.bottom > geo.size.width
            stage(upright: upright, room: geo.size)
                .onChange(of: picture(geo, upright: upright), initial: true) { _, size in ctrl.room(size, model: model) }
        }
        .background(Color.black.ignoresSafeArea())
        .statusBarHidden(live)
        .persistentSystemOverlays(live ? .hidden : .automatic)
        .defersSystemGestures(on: ctrl.state == .streaming ? .all : [])
        .task {
            #if DEBUG
            if let demo { return demo.run(ctrl, info: $showInfo, gesturesSeen: $gesturesSeen) }
            #endif
            await ctrl.start(model: model)
        }
        // Cancelled with the page, like every other wait here.
        .task(id: Fading(on: mayFade, used: used)) {
            guard mayFade else { return setControls(true) }
            do { try await Task.sleep(for: .seconds(Self.fadeAfter)) } catch { return }
            setControls(false)
        }
        .onChange(of: model.networkGeneration) { _, _ in
            Task { await ctrl.resume(model: model) }
        }
        .onChange(of: model.link) { _, link in
            if case .online(let transport) = link, !transport.isRelayed {
                Task { await ctrl.preferDirectSession(model: model) }
            }
        }
        .onChange(of: phase) { _, p in
            // Control Center and calls only make it inactive.
            guard p != .inactive else { return }
            Task { await ctrl.setForeground(p == .active, model: model) }
        }
        .onChange(of: ctrl.state) { _, state in
            // Watching takes no touches; the phone must not go to sleep over it.
            UIApplication.shared.isIdleTimerDisabled = live
            if state == .streaming, !ctrl.permissions.accessibility { ctrl.sayViewOnly() }
        }
        .onChange(of: ctrl.hasPicture) { _, there in
            if there, !gesturesSeen { showGestures = true }
        }
        .onDisappear {
            UIApplication.shared.isIdleTimerDisabled = false
            ctrl.stop()
        }
    }

    /// What the canvas leaves clear for the picture while nobody types.
    private func picture(_ geo: GeometryProxy, upright: Bool) -> CGSize {
        upright ? CGSize(width: geo.size.width, height: geo.size.height - RemoteDesktopCanvas.barSize)
            : CGSize(width: geo.size.width - RemoteDesktopCanvas.barSize, height: geo.size.height + geo.safeAreaInsets.top + geo.safeAreaInsets.bottom)
    }

    private struct Fading: Equatable {
        var on: Bool
        var used: Int
    }

    private func setControls(_ shown: Bool) {
        guard controlsShown != shown else { return }
        withAnimation(still ? nil : .easeInOut(duration: 0.25)) { controlsShown = shown }
    }

    // MARK: Stage

    private func stage(upright: Bool, room: CGSize) -> some View {
        ZStack {
            Color.black.ignoresSafeArea()

            if live {
                RemoteDesktopStage(ctrl: ctrl, trackpad: trackpad, upright: upright, content: ctrl.pictureSize)
                    .ignoresSafeArea()
                    .accessibilityElement()
                    .accessibilityLabel("电脑画面")
                    .accessibilityAddTraits(.isImage)
            }
            switch ctrl.state {
            case .streaming:
                if !ctrl.hasPicture { RemoteDesktopWait(kind: .firstFrame).allowsHitTesting(false) }
            case .reconnecting where ctrl.hasPicture:
                RemoteDesktopDim { Task { await ctrl.resume(model: model) } }
            case .connecting, .idle, .reconnecting:
                RemoteDesktopWait(kind: .connecting(model.active?.deviceName ?? ""))
            case .failed(let why):
                RemoteDesktopFailure(why: why) {
                    Task { await ctrl.start(model: model) }
                } close: { close() }
                .padding(.top, upright ? RemoteDesktopCanvas.barSize : 0)
            }

            if ctrl.reshaping, live {
                RemoteDesktopReshaping().allowsHitTesting(false)
            }
            bars(upright: upright, room: room)
            if showWindows, live {
                Color.black.opacity(0.5).ignoresSafeArea()
                    .onTapGesture { showWindows = false }
                    .accessibilityHidden(true)
                RemoteDesktopWindows(windows: windows, current: ctrl.windowID, maxHeight: room.height - 24) { id in
                    showWindows = false
                    Task { await ctrl.watch(window: id, model: model) }
                } close: { showWindows = false }
            }
            if showGestures, live {
                Color.black.opacity(0.5).ignoresSafeArea()
                    .onTapGesture(perform: closeGestures)
                    .accessibilityHidden(true)
                RemoteDesktopGestures(trackpad: trackpad, close: closeGestures)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        // White icons sit on whatever the computer shows.
        .environment(\.colorScheme, .dark)
    }

    private func close() {
        ctrl.stop()
        dismiss()
    }

    private func closeGestures() {
        gesturesSeen = true
        showGestures = false
    }

    // MARK: Bars

    @ViewBuilder
    private func bars(upright: Bool, room: CGSize) -> some View {
        if upright {
            VStack(spacing: 8) {
                ZStack(alignment: .trailing) {
                    ViewThatFits(in: .horizontal) {
                        topRow(words: true)
                        topRow(words: false)
                    }
                    .modifier(Fade(shown: controlsShown))
                    if !controlsShown { handle(upright: true) }
                }
                .frame(minHeight: 44)
                if showInfo, live { info(maxHeight: room.height * 0.62) }
                Spacer(minLength: 0)
                foot
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 4)
        } else {
            VStack(spacing: 0) {
                HStack(alignment: .top, spacing: 10) {
                    if showInfo, live { info(maxHeight: room.height - 12) }
                    Spacer(minLength: 0)
                    ZStack(alignment: .top) {
                        ScrollView(showsIndicators: false) {
                            VStack(spacing: 8) {
                                closeButton
                                if live, ctrl.hasPicture { statusButton(words: false) }
                                if ctrl.state == .streaming { tools }
                            }
                        }
                        .scrollBounceBehavior(.basedOnSize)
                        .modifier(Fade(shown: controlsShown))
                        if !controlsShown { handle(upright: false) }
                    }
                    .frame(width: 44)
                }
                .frame(maxHeight: .infinity, alignment: .top)
                foot
            }
            .padding(.horizontal, 4)
            .padding(.vertical, 6)
        }
    }

    /// Out of sight and out of reach, but still there: an open menu hangs
    /// on the button that opened it.
    private struct Fade: ViewModifier {
        var shown: Bool
        func body(content: Content) -> some View {
            content.opacity(shown ? 1 : 0).allowsHitTesting(shown).accessibilityHidden(!shown)
        }
    }

    private func topRow(words: Bool) -> some View {
        HStack(spacing: 8) {
            closeButton
            if live, ctrl.hasPicture { statusButton(words: words) }
            Spacer(minLength: 0)
            if ctrl.state == .streaming { tools }
        }
    }

    /// Brings the controls back. It keeps saying how the link does.
    private func handle(upright: Bool) -> some View {
        Button { setControls(true); used += 1 } label: {
            Group {
                if upright {
                    HStack(spacing: 7) {
                        Image(systemName: status.symbol).foregroundStyle(status.tint)
                        Image(systemName: "chevron.down").foregroundStyle(.white)
                    }
                    .padding(.horizontal, 12)
                    .frame(height: 32)
                } else {
                    VStack(spacing: 7) {
                        Image(systemName: status.symbol).foregroundStyle(status.tint)
                        Image(systemName: "chevron.left").foregroundStyle(.white)
                    }
                    .padding(.vertical, 12)
                    .frame(width: 32)
                }
            }
            .font(.system(size: 13, weight: .semibold))
            .background(RemoteDesktopLook.fill.opacity(0.7), in: Capsule())
            .overlay(Capsule().strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("显示工具")
        .accessibilityValue(status.word)
        .transition(.opacity)
    }

    private var closeButton: some View {
        Button(action: close) { RemoteDesktopIcon("xmark") }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭远程桌面")
            .largeSymbol("关闭远程桌面", "xmark")
    }

    private var status: RemoteDesktopStatus {
        guard ctrl.state == .streaming else { return .reconnecting }
        return ctrl.frozen ? .stuck : ctrl.link == .slow ? .slow : .good
    }

    private func statusButton(words: Bool) -> some View {
        Button(action: toggleInfo) {
            if words {
                HStack(spacing: 6) {
                    Image(systemName: status.symbol).foregroundStyle(status.tint)
                    Text(status.word).foregroundStyle(.white).lineLimit(1).fixedSize()
                }
                .font(.subheadline.weight(.semibold))
                .dynamicTypeSize(...DynamicTypeSize.accessibility1)
                .padding(.horizontal, 13)
                .frame(minHeight: 44)
                .background(RemoteDesktopLook.fill, in: Capsule())
                .overlay(Capsule().strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
            } else {
                RemoteDesktopIcon(status.symbol, ink: status.tint)
            }
        }
        .buttonStyle(.plain)
        .accessibilityLabel("连接状态")
        .accessibilityValue(status.word)
        .accessibilityHint("轻点查看连接信息")
        .largeSymbol(LocalizedStringKey(status.word), status.symbol)
    }

    private func chooseWindow() {
        used += 1
        windows = nil
        showInfo = false
        showWindows = true
        Task {
            let got = await ctrl.listWindows()
            if let got { windows = got } else { showWindows = false }
        }
    }

    private func toggleInfo() {
        used += 1
        withAnimation(still ? nil : .easeInOut(duration: 0.18)) { showInfo.toggle() }
    }

    @ViewBuilder
    private var tools: some View {
        let whole = ctrl.fit == .whole
        let fitWord: LocalizedStringKey = whole ? "放大铺满" : "显示整个屏幕"
        let fitSymbol = whole ? "arrow.up.left.and.arrow.down.right" : "arrow.down.right.and.arrow.up.left"
        Button { used += 1; ctrl.canvas?.toggleFit() } label: { RemoteDesktopIcon(fitSymbol) }
            .buttonStyle(.plain)
            .accessibilityLabel(fitWord)
            .largeSymbol(fitWord, fitSymbol)

        let modeWord: LocalizedStringKey = trackpad ? "触控板模式" : "直触模式"
        let modeSymbol = trackpad ? "cursorarrow.motionlines" : "hand.tap"
        Button {
            used += 1
            ctrl.prefs.trackpad.toggle()
            ctrl.say(trackpad ? String(localized: "触控板模式") : String(localized: "直触模式"), trackpad ? "cursorarrow.motionlines" : "hand.tap", for: 1.5)
        } label: { RemoteDesktopIcon(modeSymbol) }
            .buttonStyle(.plain)
            .accessibilityLabel(modeWord)
            .largeSymbol(modeWord, modeSymbol)

        Button { used += 1; ctrl.canvas?.toggleKeyboard() } label: { RemoteDesktopIcon("keyboard", on: ctrl.keyboardUp) }
            .buttonStyle(.plain)
            .accessibilityLabel("键盘")
            .accessibilityAddTraits(ctrl.keyboardUp ? .isSelected : [])
            .largeSymbol("键盘", "keyboard")

        more
    }

    private var more: some View {
        Menu {
            if ctrl.displays.count > 1 {
                Picker(selection: Binding { ctrl.activeDisplayID } set: { id in
                    Task { await ctrl.switchDisplay(id, model: model) }
                }) {
                    ForEach(ctrl.displays) { Text($0.name).tag($0.id) }
                } label: { Label("显示器", systemImage: "display.2") }
                .pickerStyle(.menu)
            }
            if ctrl.canWindow {
                Button(action: chooseWindow) {
                    Label(ctrl.windowID == nil ? "看单个窗口…" : "换个窗口或看整个屏幕…", systemImage: "macwindow")
                }
            }
            if ctrl.windowID == nil ? ctrl.canFit : ctrl.canWindow {
                Toggle(isOn: Binding { ctrl.prefs.fit } set: { on in
                    Task { await ctrl.setFit(on, model: model) }
                }) {
                    Label("适配手机屏幕", systemImage: "iphone")
                }
            }
            Toggle(isOn: Binding { !ctrl.prefs.muted } set: { ctrl.setMuted(!$0) }) {
                Label("声音", systemImage: ctrl.prefs.muted ? "speaker.slash" : "speaker.wave.2")
            }
            Picker(selection: Binding { ctrl.prefs.quality } set: { q in
                Task { await ctrl.setQuality(q, model: model) }
            }) {
                ForEach(ScreenQuality.allCases, id: \.self) { Text($0.title).tag($0) }
            } label: { Label("画质", systemImage: "sparkles.tv") }
            .pickerStyle(.menu)
            if ctrl.clipboard {
                Section {
                    Button { Task { await ctrl.copyFromComputer() } } label: {
                        Label("复制电脑剪贴板", systemImage: "doc.on.doc")
                    }
                    Button { Task { await ctrl.pasteToComputer() } } label: {
                        Label("粘贴到电脑", systemImage: "doc.on.clipboard")
                    }
                }
            }
            Section {
                Button(action: toggleInfo) { Label("连接信息", systemImage: "network") }
                Button { showGestures = true } label: { Label("手势说明", systemImage: "hand.draw") }
            }
        } label: { RemoteDesktopIcon("ellipsis") }
            .menuOrder(.fixed)
            .buttonStyle(.plain)
            .accessibilityLabel("更多")
            .largeSymbol("更多", "ellipsis")
    }

    private func info(maxHeight: CGFloat) -> some View {
        RemoteDesktopInfo(ctrl: ctrl, status: status, network: model.currentNetworkPath?.displayLabel,
                          maxHeight: maxHeight, close: toggleInfo) {
            Task { await ctrl.setQuality(.saver, model: model) }
        }
        .transition(.opacity)
    }

    // MARK: Foot

    /// Words and keys go at the bottom, where no control is.
    private var foot: some View {
        VStack(alignment: .leading, spacing: 6) {
            if let n = ctrl.notice, live {
                Label(n.text, systemImage: n.symbol)
                    .font(.subheadline.weight(.medium))
                    .foregroundStyle(.white)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 10)
                    .background(RemoteDesktopLook.fill, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 20, style: .continuous).strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
                    .frame(maxWidth: 420)
                    .frame(maxWidth: .infinity)
                    .onTapGesture { ctrl.notice = nil }
                    .transition(.opacity)
                    .id(n.id)
            }
            if ctrl.keyboardUp, live {
                RemoteDesktopKeys(ctrl: ctrl, functionKeys: $functionKeys)
            }
        }
        .animation(still ? nil : .easeInOut(duration: 0.2), value: ctrl.notice)
    }
}
