import AlcoveKit
import SwiftUI
import UIKit

/// The Mac's screen on a black stage, and the few controls around it.
struct RemoteDesktopView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @Environment(\.accessibilityReduceMotion) private var still
    @State private var ctrl: RemoteDesktopController
    @State private var showInfo = false
    @State private var showGestures = false
    @State private var picker: RemoteSession.WindowScope?
    private var showWindows: Bool { picker != nil }
    @State private var windows: [ScreenWindow]?
    @State private var windowListFailed = false
    @State private var functionKeys = false
    @State private var padHidden = false
    @AppStorage("remoteDesktop.gesturesSeen") private var gesturesSeen = false

    #if DEBUG
    private let demo: RemoteDesktopDemo?
    init(demo: RemoteDesktopDemo) {
        self.demo = demo
        _ctrl = State(initialValue: RemoteDesktopController())
    }
    #endif

    init(controller: RemoteDesktopController) {
        #if DEBUG
        demo = nil
        #endif
        _ctrl = State(initialValue: controller)
    }

    private var trackpad: Bool { ctrl.prefs.trackpad && ctrl.permissions.accessibility }
    private var live: Bool { ctrl.state == .streaming || ctrl.state == .reconnecting }
    var body: some View {
        GeometryReader { geo in
            // Bars go where the picture leaves room: above it on an upright
            // phone, beside it on one held sideways.
            let upright = geo.size.height + geo.safeAreaInsets.bottom > geo.size.width
            let size = upright ? geo.size : CGSize(width: geo.size.width,
                height: geo.size.height + geo.safeAreaInsets.top + geo.safeAreaInsets.bottom)
            let layout = RemoteDesktopLayout(upright: upright, size: size,
                                             input: ctrl.permissions.accessibility, trackpad: trackpad, padHidden: padHidden)
                .withApps(ctrl.offersSwitcher && !ctrl.keyboardUp && !ctrl.fitting, content: ctrl.pictureSize)
            stage(layout: layout, room: geo.size)
                .onChange(of: layout, initial: true) { _, layout in ctrl.room(layout, model: model) }
        }
        .background(Color.black.ignoresSafeArea())
        .statusBarHidden(live)
        .persistentSystemOverlays(live ? .hidden : .automatic)
        .defersSystemGestures(on: ctrl.state == .streaming ? .all : [])
        .task {
            #if DEBUG
            if let demo { return demo.run(ctrl, info: $showInfo, gesturesSeen: $gesturesSeen) }
            #endif
            await ctrl.openFullScreen(model: model)
        }
        .task(id: picker) {
            guard let picker, ctrl.canWindow else { return }
            guard let list = await ctrl.listWindows(scope: picker), !Task.isCancelled else {
                if !Task.isCancelled { windowListFailed = true }
                return
            }
            windows = list
            if !list.isEmpty, ctrl.link == .good, ctrl.effectiveQuality != .saver,
               let enriched = await ctrl.listWindows(thumbnails: true, scope: picker), !Task.isCancelled {
                // The order can change as the user browses. Keep every row under the same finger.
                windows = list.map { item in
                    var row = item
                    row.thumbnail = enriched.first { $0.id == item.id && $0.app == item.app && $0.title == item.title }?.thumbnail
                    return row
                }
            }
        }
        .onChange(of: model.desktopTarget?.publicKey) { close() }
        .onChange(of: model.desktopTarget?.deviceID) { close() }
        .onChange(of: showWindows || showInfo || showGestures, initial: true) { _, visible in
            ctrl.showingTools = visible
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
        .onChange(of: ctrl.state, initial: true) { _, state in
            // Watching takes no touches; the phone must not go to sleep over it.
            UIApplication.shared.isIdleTimerDisabled = live
            if state != .streaming { picker = nil; showInfo = false }
            if state == .streaming, !ctrl.permissions.accessibility { ctrl.sayViewOnly() }
        }
        .onChange(of: showWindows) { _, visible in
            if !visible { windows = nil }
        }
        .onChange(of: ctrl.hasPicture) { _, there in
            if there, !gesturesSeen, !ctrl.previewing { showGestures = true }
        }
        .onDisappear {
            UIApplication.shared.isIdleTimerDisabled = false
            ctrl.stop()
        }
    }

    // MARK: Stage

    private func stage(layout: RemoteDesktopLayout, room: CGSize) -> some View {
        ZStack {
            Color.black.ignoresSafeArea()

            if live {
                RemoteDesktopStage(ctrl: ctrl, layout: layout,
                                   content: ctrl.pictureSize, localCursor: ctrl.localCursor && ctrl.hasPicture)
                    .ignoresSafeArea()
                    .allowsHitTesting(ctrl.state == .streaming && ctrl.hasPicture && !ctrl.inputStalled && !ctrl.reshaping && !ctrl.focusing && !showWindows && !showGestures && !showInfo)
                    .accessibilityElement()
                    .accessibilityLabel("电脑画面")
                    .accessibilityAddTraits(.isImage)
            }
            switch ctrl.state {
            case .streaming:
                if !ctrl.hasPicture {
                    RemoteDesktopWait(kind: .firstFrame) {
                        Task { await ctrl.resume(model: model) }
                    }
                }
            case .reconnecting where ctrl.hasPicture:
                RemoteDesktopDim { Task { await ctrl.resume(model: model) } }
            case .connecting, .idle, .reconnecting:
                RemoteDesktopWait(kind: .connecting(model.active?.deviceName ?? ""))
            case .failed(let why):
                RemoteDesktopFailure(why: why) {
                    Task { await ctrl.start(model: model) }
                } close: { close() }
                .padding(.top, layout.upright ? RemoteDesktopCanvas.barSize : 0)
            }

            if ctrl.reshaping, live {
                RemoteDesktopReshaping().allowsHitTesting(false)
            }
            bars(layout: layout, room: room)
            if showWindows, live {
                Color.black.opacity(0.5).ignoresSafeArea()
                    .onTapGesture { picker = nil }
                    .accessibilityHidden(true)
                if picker == .switcher {
                    RemoteDesktopSwitcher(ctrl: ctrl, windows: windows, failed: windowListFailed,
                                          height: min(room.height - 16, max(330, room.height * 0.68))) {
                        picker = nil
                    }
                    .frame(maxHeight: .infinity, alignment: .bottom)
                } else {
                    RemoteDesktopWindows(ctrl: ctrl, windows: windows, listFailed: windowListFailed, maxHeight: room.height - 24) {
                        picker = nil
                    }
                }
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
    private func bars(layout: RemoteDesktopLayout, room: CGSize) -> some View {
        if layout.upright {
            VStack(spacing: 0) {
                ViewThatFits(in: .horizontal) {
                    topRow(words: true, compact: false, apps: layout.appsHeight == 0)
                    topRow(words: false, compact: false, apps: layout.appsHeight == 0)
                    topRow(words: false, compact: true, apps: layout.appsHeight == 0)
                }
                .frame(height: RemoteDesktopCanvas.barSize)
                if showInfo, live { info(maxHeight: room.height * 0.62) }
                Spacer(minLength: 0)
                foot(layout)
            }
            .padding(.horizontal, 10)
        } else {
            VStack(spacing: 0) {
                HStack(alignment: .top, spacing: 10) {
                    if showInfo, live { info(maxHeight: room.height - 12) }
                    Spacer(minLength: 0)
                    // Scrolling through tools must never scroll the exit offscreen.
                    VStack(spacing: 0) {
                        closeButton
                        if ctrl.keyboardUp && room.height < 218 {
                            statusButton(words: false)
                        } else {
                            sideTools
                        }
                    }
                    .frame(width: RemoteDesktopCanvas.barSize)
                }
                .frame(maxHeight: .infinity, alignment: .top)
                foot(layout)
            }
        }
    }

    private var sideTools: some View {
        ScrollView(showsIndicators: false) {
            VStack(spacing: 0) {
                if live, ctrl.hasPicture { statusButton(words: false) }
                if ctrl.state == .streaming, ctrl.hasPicture { tools(side: true) }
            }
        }
        .scrollBounceBehavior(.basedOnSize)
    }

    private func topRow(words: Bool, compact: Bool, apps: Bool) -> some View {
        HStack(spacing: 0) {
            closeButton
            Spacer(minLength: 0)
            if live, ctrl.hasPicture { statusButton(words: words) }
            Spacer(minLength: 0)
            if ctrl.state == .streaming, ctrl.hasPicture { tools(compact: compact && ctrl.offersDisplay, apps: apps) }
        }
    }

    private var closeButton: some View {
        Button(action: close) { RemoteDesktopIcon("xmark") }
            .buttonStyle(.plain)
            .accessibilityIdentifier("desktop-close")
            .accessibilityLabel("关闭远程桌面")
            .largeSymbol("关闭远程桌面", "xmark")
    }

    private var status: RemoteDesktopStatus {
        guard ctrl.state == .streaming else { return .reconnecting }
        if ctrl.inputStalled { return .inputStalled }
        if !ctrl.permissions.accessibility { return .viewOnly }
        return ctrl.frozen ? .stuck : ctrl.link == .slow ? .slow : .good
    }

    private func statusButton(words: Bool) -> some View {
        Button(action: toggleInfo) {
            if words {
                HStack(spacing: 6) {
                    Circle().fill(status.tint).frame(width: 6, height: 6)
                    if status == .good {
                        Text(verbatim: "\(Int(ctrl.pictureSize.width)) × \(Int(ctrl.pictureSize.height))")
                            .monospacedDigit().foregroundStyle(RemoteDesktopLook.faint)
                    } else {
                        Text(status.word).foregroundStyle(.white)
                    }
                }
                .font(.footnote)
                .dynamicTypeSize(...DynamicTypeSize.xxLarge)
                .lineLimit(1).fixedSize()
                .padding(.horizontal, 11)
                .frame(height: 30)
                .background(RemoteDesktopLook.fill, in: Capsule())
                .overlay(Capsule().strokeBorder(RemoteDesktopLook.edge, lineWidth: 0.5))
                .frame(height: RemoteDesktopCanvas.barSize).contentShape(Rectangle())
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

    private func chooseWindow(_ scope: RemoteSession.WindowScope = .capture) {
        ctrl.canvas?.letGo()
        if ctrl.keyboardUp { ctrl.canvas?.toggleKeyboard() }
        windows = nil
        windowListFailed = false
        showInfo = false
        picker = scope
    }

    private func toggleInfo() {
        ctrl.canvas?.letGo()
        withAnimation(still ? nil : .easeInOut(duration: 0.18)) { showInfo.toggle() }
    }

    @ViewBuilder
    private func tools(compact: Bool = false, side: Bool = false, apps: Bool = true) -> some View {
        if apps && ctrl.offersSwitcher && !compact {
            Button { chooseWindow(.switcher) } label: { RemoteDesktopIcon("square.grid.2x2") }
                .buttonStyle(.plain).disabled(!ctrl.canInput)
                .accessibilityLabel("切换应用").accessibilityIdentifier("desktop-switcher")
                .largeSymbol("切换应用", "square.grid.2x2")
        }
        if ctrl.offersDisplay {
            Button { chooseWindow() } label: { RemoteDesktopIcon("macwindow") }
            .buttonStyle(.plain)
            .accessibilityIdentifier("desktop-display")
            .accessibilityLabel("显示与窗口")
            .largeSymbol("显示与窗口", "macwindow")
        }
        let whole = ctrl.fit == .whole
        let fitWord: LocalizedStringKey = whole ? "放大铺满" : "显示整个屏幕"
        let fitSymbol = whole ? "arrow.up.left.and.arrow.down.right" : "arrow.down.right.and.arrow.up.left"
        if !compact {
            Button { ctrl.canvas?.toggleFit() } label: { RemoteDesktopIcon(fitSymbol) }
                .buttonStyle(.plain)
                .accessibilityLabel(fitWord)
                .accessibilityIdentifier("desktop-zoom")
                .largeSymbol(fitWord, fitSymbol)
        }

        if ctrl.permissions.accessibility {
            let modeWord: LocalizedStringKey = trackpad ? "触控板模式" : "直触模式"
            let modeSymbol = trackpad ? "cursorarrow.motionlines" : "hand.tap"
            Button {
                let next = !trackpad
                padHidden = false
                Task { await ctrl.setTrackpad(next, model: model) }
            } label: { RemoteDesktopIcon(modeSymbol) }
                .buttonStyle(.plain)
                .accessibilityLabel(modeWord)
                .accessibilityIdentifier("desktop-mode")
                .largeSymbol(modeWord, modeSymbol)

            Button { ctrl.canvas?.toggleKeyboard() } label: { RemoteDesktopIcon("keyboard", on: ctrl.keyboardUp) }
                .buttonStyle(.plain)
                .accessibilityLabel("键盘")
                .disabled(ctrl.inputStalled && !ctrl.keyboardUp)
                .accessibilityAddTraits(ctrl.keyboardUp ? .isSelected : [])
                .largeSymbol("键盘", "keyboard")

            if side, !ctrl.keyboardUp { RemoteDesktopShortcuts(ctrl: ctrl, side: true) }
        }

        more(compact: compact, fitWord: fitWord, fitSymbol: fitSymbol)
    }

    private func more(compact: Bool, fitWord: LocalizedStringKey, fitSymbol: String) -> some View {
        Menu {
            if ctrl.offersSwitcher {
                Button { chooseWindow(.switcher) } label: { Label("切换应用", systemImage: "square.grid.2x2") }
                    .disabled(!ctrl.canInput)
                Button { Task { await ctrl.focusWindow(nil) } } label: { Label("上个应用", systemImage: "arrow.uturn.backward") }
                    .disabled(!ctrl.canInput)
            }
            if compact {
                Button { ctrl.canvas?.toggleFit() } label: {
                    Label(fitWord, systemImage: fitSymbol)
                }
            }
            Toggle(isOn: Binding { !ctrl.prefs.muted } set: { ctrl.setMuted(!$0) }) {
                Label("声音", systemImage: ctrl.prefs.muted ? "speaker.slash" : "speaker.wave.2")
            }
            if ctrl.saving {
                Button { Task { await ctrl.setQuality(.auto, model: model) } } label: {
                    Label("恢复自动画质", systemImage: "arrow.up.circle")
                }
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
    private func foot(_ layout: RemoteDesktopLayout) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            if ctrl.inputStalled, ctrl.state == .streaming {
                HStack(spacing: 10) {
                    Text("电脑还没确认操作，已暂停输入").font(.footnote.weight(.medium)).foregroundStyle(.white)
                    Button("重新连接") { Task { await ctrl.resume(model: model) } }
                        .font(.subheadline.bold()).tint(.white).buttonStyle(.bordered)
                }
                .padding(10).background(RemoteDesktopLook.panel, in: RoundedRectangle(cornerRadius: 16))
                .frame(maxWidth: .infinity)
            } else if let n = ctrl.notice, live {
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
            } else if layout.shortcuts, ctrl.state == .streaming, ctrl.hasPicture {
                VStack(spacing: 0) {
                    if layout.appsHeight > 0 {
                        RemoteDesktopApps(ctrl: ctrl) { chooseWindow(.switcher) }
                            .frame(height: layout.appsHeight)
                        Color.clear.frame(height: layout.padHeight).allowsHitTesting(false)
                    }
                    if layout.padHeight > 0 {
                        RemoteDesktopMouseButtons(ctrl: ctrl) { padHidden = true }
                    }
                    RemoteDesktopKeys(ctrl: ctrl, functionKeys: $functionKeys,
                                      showsAppStrip: layout.appsHeight > 0,
                                      switchApps: ctrl.offersSwitcher ? { chooseWindow(.switcher) } : nil,
                                      restorePad: layout.canShowPad && padHidden ? { padHidden = false } : nil)
                }
                .opacity(ctrl.inputStalled ? 0.5 : 1)
            }
        }
        .animation(still ? nil : .easeInOut(duration: 0.2), value: ctrl.notice)
    }
}
