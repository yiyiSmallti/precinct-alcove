import AlcoveKit
import SwiftUI
import UIKit

/// Live read-only state of one watched terminal screen (Mirror VT stream).
@MainActor @Observable
final class TerminalMirrorState {
    let workspaceID: String
    let sessionID: String
    private(set) var screen: TerminalScreen
    private(set) var lines: [TerminalLine] = []
    private(set) var cols = 80
    private(set) var rows = 24
    private(set) var alive = true
    private(set) var loading = true
    private(set) var error: String?
    /// Lets through only the current watch's frames, in order.
    private var gate = TerminalFrameGate()
    private var watchGen = 0

    init(workspaceID: String, sessionID: String) {
        self.workspaceID = workspaceID
        self.sessionID = sessionID
        self.screen = TerminalScreen(cols: 80, rows: 24)
    }

    /// Marks the start of a new watch request (initial open or reconnect) so
    /// frames arriving before the initial screen response are queued in order
    /// and frames of the watch before are dropped.
    @discardableResult
    func beginWatch() -> Int {
        watchGen += 1
        loading = true
        error = nil
        gate.begin()
        return watchGen
    }

    func applyInitial(_ r: TerminalWatchResponse, gen: Int) {
        guard gen == watchGen else { return }
        loading = false
        error = nil
        alive = r.alive
        cols = max(r.cols, 1)
        rows = max(r.rows, 1)
        screen = TerminalScreen(cols: cols, rows: rows)
        if let data = r.data, !data.isEmpty {
            screen.feed(data)
        }
        for f in gate.answer(r) {
            feedFrame(f)
        }
        redraw()
    }

    func applyFrame(_ f: TerminalFramePush) {
        guard let f = gate.frame(f) else { return }
        feedFrame(f)
        redraw()
    }

    /// The screen as it is, with the cursor 设置 › 终端 asks for.
    func redraw() {
        let cursor = UserDefaults.standard.string(forKey: PhoneSetting.terminalCursor).flatMap(TerminalCursor.init) ?? .hidden
        lines = screen.lines(cursor: alive ? cursor : .hidden)
    }

    private func feedFrame(_ f: TerminalFramePush) {
        if f.cols > 0, f.rows > 0 {
            cols = f.cols
            rows = f.rows
            screen.resize(cols: cols, rows: rows)
        }
        if let data = f.data, !data.isEmpty {
            screen.feed(data)
        }
        if f.exited == true {
            alive = false
        }
    }

    func fail(_ message: String, gen: Int? = nil) {
        if let gen, gen != watchGen { return }
        loading = false
        error = message
    }
}

/// Read-only raw terminal view showing MyGo's terminal.Mirror VT frames over
/// the encrypted mesh channel (ADR 0014 phase 3).
struct TerminalMirrorView: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var session: String
    var program: String
    var unreadable: String?
    @State private var mirror: TerminalMirrorState?
    @State private var copied = false
    @State private var resuming = false
    @State private var settings = false
    @AppStorage(PhoneSetting.terminalSize) private var points = 13.0
    @AppStorage(PhoneSetting.terminalFont) private var font = TerminalFont.system
    @AppStorage(PhoneSetting.terminalCursor) private var cursor = TerminalCursor.hidden

    private static let surfaceBg = Color(red: 0.086, green: 0.094, blue: 0.114)
    private static let surfaceFg = Color(red: 0.90, green: 0.91, blue: 0.93)
    private static let barBg = Color(red: 0.12, green: 0.13, blue: 0.16)

    var body: some View {
        VStack(spacing: 0) {
            if let unreadable, !unreadable.isEmpty {
                Banner(tone: .waiting, text: unreadable) {}
                    .padding(.horizontal, 14)
                    .padding(.vertical, 10)
            }
            ZStack {
                Self.surfaceBg.ignoresSafeArea(edges: .bottom)
                if let mirror {
                    if mirror.loading, mirror.lines.isEmpty {
                        Spinner(size: 22, color: Self.surfaceFg)
                    } else if let err = mirror.error, mirror.lines.isEmpty {
                        VStack(spacing: 12) {
                            Text("读取终端画面失败：\(err)")
                                .font(.footnote)
                                .foregroundStyle(Self.surfaceFg.opacity(0.8))
                                .multilineTextAlignment(.center)
                            Button("重试") {
                                self.mirror = model.startWatchingTerminal(workspace: workspace, session: session)
                            }
                            .buttonStyle(.pc(.secondary))
                        }
                        .padding(24)
                    } else {
                        ScrollViewReader { proxy in
                            ScrollView([.vertical, .horizontal]) {
                                LazyVStack(alignment: .leading, spacing: 1) {
                                    ForEach(Array(mirror.lines.enumerated()), id: \.offset) { idx, line in
                                        Text(Self.attributed(line, points: points, face: font))
                                            .font(font.of(points))
                                            .fixedSize(horizontal: true, vertical: false)
                                            .frame(minHeight: points * 1.25, alignment: .leading)
                                            .id(idx)
                                    }
                                    Color.clear.frame(height: 1).id("term-bottom")
                                }
                                .padding(.horizontal, 12)
                                .padding(.vertical, 10)
                                .textSelection(.enabled)
                            }
                            .simultaneousGesture(MagnifyGesture().onEnded { value in
                                points = min(26, max(8, (points * value.magnification).rounded()))
                            })
                            .onChange(of: mirror.lines.count) {
                                DispatchQueue.main.async { proxy.scrollTo("term-bottom", anchor: .bottom) }
                            }
                            .onAppear {
                                DispatchQueue.main.async { proxy.scrollTo("term-bottom", anchor: .bottom) }
                            }
                        }
                    }
                } else {
                    Spinner(size: 22, color: Self.surfaceFg)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)

            if canType, let mirror {
                ShellKeyboard(modes: { mirror.screen.keyModes }) { data in
                    model.typeIntoTerminal(workspace: workspace, session: session, data)
                }
            }
            footer
        }
        .sheet(isPresented: $settings) { TerminalSettings() }
        .onChange(of: cursor) { mirror?.redraw() }
        .accessibilityIdentifier("terminal-mirror-view")
        .task(id: session) {
            mirror = model.startWatchingTerminal(workspace: workspace, session: session)
        }
        .onDisappear {
            model.stopWatchingTerminal(workspace: workspace, session: session)
        }
    }

    /// A shell is typed into here, while it runs and this phone may act;
    /// Claude and Codex are driven from the conversation view.
    private var canType: Bool { program == "shell" && model.online && !model.readOnly && mirror?.alive == true }

    @ViewBuilder
    private var footer: some View {
        let liveOnline = model.online && mirror?.alive == true
        HStack(spacing: 10) {
            Circle()
                .fill(liveOnline ? Pc.done : Pc.ink3)
                .frame(width: 7, height: 7)
                .accessibilityHidden(true)
            Text(LocalizedStringKey(!model.online ? "连接已断开，重连后将自动刷新画面" : mirror?.alive == true ? (model.readOnly ? "终端原样画面（只读）" : program == "shell" ? "终端" : "终端原样画面（只看）") : "程序已退出，显示最后的终端内容"))
                .font(.caption)
                .foregroundStyle(Self.surfaceFg.opacity(0.75))
                .lineLimit(1)
            if let mirror, mirror.cols > 0, mirror.rows > 0 {
                Text("\(mirror.cols)×\(mirror.rows)")
                    .font(.caption2.monospacedDigit())
                    .foregroundStyle(Self.surfaceFg.opacity(0.45))
            }
            Spacer(minLength: 4)
            Button { settings = true } label: {
                Image(systemName: "textformat.size").foregroundStyle(Self.surfaceFg)
            }.accessibilityLabel("终端设置")
            if let mirror, !mirror.alive, !mirror.loading, model.online, !model.readOnly {
                Button {
                    resuming = true
                    Task {
                        await model.resumeTerminal(workspace: workspace, session: session)
                        resuming = false
                    }
                } label: {
                    Label("继续", systemImage: "play.fill")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(Self.surfaceFg)
                }
                .buttonStyle(.plain)
                .disabled(resuming)
                .accessibilityIdentifier("terminal-resume")
            }
            if let mirror, !mirror.screen.plainText.isEmpty {
                Button {
                    UIPasteboard.general.string = mirror.screen.plainText
                    copied = true
                    Task { try? await Task.sleep(for: .seconds(1.5)); copied = false }
                } label: {
                    Label(copied ? "已复制" : "复制", systemImage: copied ? "checkmark" : "doc.on.doc")
                        .font(.caption.weight(.medium))
                        .foregroundStyle(Self.surfaceFg.opacity(0.85))
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(Self.barBg)
    }

    // MARK: - ANSI Color & AttributedString

    private static func attributed(_ line: TerminalLine, points: CGFloat, face: TerminalFont) -> AttributedString {
        if line.spans.isEmpty {
            return AttributedString(" ")
        }
        var out = AttributedString()
        for span in line.spans {
            var seg = AttributedString(span.text)
            let st = span.style
            let rawFg = resolve(st.fg, fallback: surfaceFg)
            let rawBg = st.bg == .default ? nil : resolve(st.bg, fallback: surfaceBg)
            let fg = st.inverse ? (rawBg ?? surfaceBg) : rawFg
            let bg = st.inverse ? rawFg : rawBg
            seg.foregroundColor = st.faint ? fg.opacity(0.55) : fg
            if let bg { seg.backgroundColor = bg }
            var font = face.of(points, bold: st.bold)
            if st.italic { font = font.italic() }
            seg.font = font
            if st.underline { seg.underlineStyle = .single }
            if st.strikethrough { seg.strikethroughStyle = .single }
            out.append(seg)
        }
        return out
    }

    private static let ansi16: [(Double, Double, Double)] = [
        (0.11, 0.12, 0.15), (0.88, 0.36, 0.36), (0.37, 0.78, 0.49), (0.90, 0.74, 0.35),
        (0.39, 0.64, 0.95), (0.76, 0.50, 0.90), (0.35, 0.80, 0.85), (0.85, 0.87, 0.90),
        (0.45, 0.48, 0.54), (0.96, 0.48, 0.48), (0.50, 0.88, 0.61), (0.98, 0.84, 0.48),
        (0.54, 0.76, 0.99), (0.86, 0.64, 0.97), (0.48, 0.89, 0.93), (0.97, 0.98, 0.99),
    ]

    private static func resolve(_ c: TerminalColor, fallback: Color) -> Color {
        switch c {
        case .default:
            return fallback
        case .rgb(let r, let g, let b):
            return Color(red: Double(r) / 255, green: Double(g) / 255, blue: Double(b) / 255)
        case .indexed(let idx):
            let i = Int(idx)
            if i < 16 {
                let rgb = ansi16[i]
                return Color(red: rgb.0, green: rgb.1, blue: rgb.2)
            }
            if i < 232 {
                let n = i - 16
                let r = n / 36, g = (n / 6) % 6, b = n % 6
                let lut: [Double] = [0, 95, 135, 175, 215, 255].map { $0 / 255 }
                return Color(red: lut[r], green: lut[g], blue: lut[b])
            }
            let gray = Double(8 + (i - 232) * 10) / 255
            return Color(red: gray, green: gray, blue: gray)
        }
    }
}

/// A modifier on the key bar: one tap holds it for the next key, a second
/// locks it, a third lets go.
enum StickyModifier {
    case off, once, locked

    mutating func tap() {
        switch self {
        case .off: self = .once
        case .once: self = .locked
        case .locked: self = .off
        }
    }

    mutating func used() { if self == .once { self = .off } }
    var held: Bool { self != .off }
}

/// Typing into a shell from the phone. Each key goes as it is pressed
/// (text the input method is still composing waits until it is chosen),
/// with the keys a phone keyboard lacks, sticky Ctrl and Alt, and the
/// shell's everyday Ctrl keys. Keys are encoded the way the program asked
/// (cursor key mode, bracketed paste, the Kitty keyboard protocol), as the
/// desktop's terminal would.
struct ShellKeyboard: View {
    /// The modes the program set, read when a key is sent.
    var modes: () -> TerminalKeyModes
    var send: (Data) -> Void
    @State private var ctrl = StickyModifier.off
    @State private var alt = StickyModifier.off
    @State private var focused = false

    private static let bg = Color(red: 0.12, green: 0.13, blue: 0.16)
    static let keyBg = Color(red: 0.20, green: 0.21, blue: 0.25)
    static let fg = Color(red: 0.90, green: 0.91, blue: 0.93)

    private static let shortcuts: [(Character, String)] = [
        ("c", "中断"), ("r", "搜历史"), ("l", "清屏"), ("u", "删整行"), ("w", "删词"), ("d", "退出"), ("z", "挂起"),
    ]
    private static let symbols: [String] = ["|", "~", "/", "-", "`", "\\", "$", "*"]

    private var mods: TerminalModifiers {
        var m: TerminalModifiers = []
        if ctrl.held { m.insert(.ctrl) }
        if alt.held { m.insert(.alt) }
        return m
    }

    var body: some View {
        VStack(spacing: 6) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    CustomTerminalKeys(modes: modes, send: send)
                    ForEach(Self.shortcuts, id: \.0) { c, name in
                        Button {
                            tapped()
                            send(TerminalKey.character(c, .ctrl, modes()))
                        } label: {
                            Text("^\(String(c).uppercased()) \(NSLocalizedString(name, comment: ""))")
                                .font(.caption.weight(.medium))
                                .foregroundStyle(Self.fg)
                                .padding(.horizontal, 10)
                                .frame(minHeight: 28)
                                .background(Self.keyBg.opacity(0.6), in: Capsule())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Ctrl-\(String(c).uppercased())，\(NSLocalizedString(name, comment: ""))")
                    }
                }
                .padding(.horizontal, 14)
            }
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    keyButton("Esc", "Esc") { key(.escape) }
                    keyButton("Tab", "Tab") { key(.tab) }
                    stickyButton("Ctrl", ctrl) { ctrl.tap() }
                    stickyButton("Alt", alt) { alt.tap() }
                    RepeatKey(title: "↑", label: String(localized: "上")) { key(.up) }
                    RepeatKey(title: "↓", label: String(localized: "下")) { key(.down) }
                    RepeatKey(title: "←", label: String(localized: "左")) { key(.left) }
                    RepeatKey(title: "→", label: String(localized: "右")) { key(.right) }
                    ForEach(Self.symbols, id: \.self) { sym in
                        keyButton(sym, sym) { typed(sym) }
                    }
                    keyButton("Home", "Home") { key(.home) }
                    keyButton("End", "End") { key(.end) }
                    keyButton("PgUp", String(localized: "上一页")) { key(.pageUp) }
                    keyButton("PgDn", String(localized: "下一页")) { key(.pageDown) }
                }
                .padding(.horizontal, 14)
            }
            HStack(spacing: 8) {
                KeystrokeField(focused: $focused, onText: typed, onKey: { k, m in
                    key(k, extra: m)
                }, onPaste: { text in
                    send(TerminalKey.paste(text, modes()))
                }, onChar: { c, m in
                    send(TerminalKey.character(c, m, modes()))
                }, modifierHeld: { ctrl.held || alt.held })
                .frame(height: 36)
                .padding(.horizontal, 10)
                .background(Self.keyBg, in: RoundedRectangle(cornerRadius: 8))
                .accessibilityIdentifier("terminal-input")
                Button { focused.toggle() } label: {
                    Image(systemName: focused ? "keyboard.chevron.compact.down" : "keyboard")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(Self.fg)
                        .frame(width: 40, height: 36)
                        .background(Self.keyBg, in: RoundedRectangle(cornerRadius: 8))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(focused ? "收起键盘" : "打开键盘")
            }
            .padding(.horizontal, 14)
        }
        .padding(.vertical, 8)
        .background(Self.bg)
    }

    private func key(_ k: TerminalKey, extra: TerminalModifiers = []) {
        tapped()
        send(k.encode(mods.union(extra), modes()))
        ctrl.used()
        alt.used()
    }

    private func typed(_ text: String) {
        send(TerminalKey.typed(text, mods, modes()))
        if !mods.isEmpty {
            ctrl.used()
            alt.used()
        }
    }

    private func tapped() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
    }

    private func keyButton(_ title: String, _ label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) { KeyCap(title: title) }
            .buttonStyle(.plain)
            .accessibilityLabel(label)
    }

    private func stickyButton(_ title: String, _ state: StickyModifier, action: @escaping () -> Void) -> some View {
        Button {
            tapped()
            action()
        } label: {
            KeyCap(title: state == .locked ? "\(title)🔒" : title, on: state.held)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(title)
        .accessibilityValue(state == .off ? "未按下" : state == .once ? "按下一次" : "锁定")
    }
}

struct KeyCap: View {
    var title: String
    var on = false

    var body: some View {
        Text(title)
            .scaledFont(13, weight: .medium, design: .monospaced, relativeTo: .footnote)
            // Rows of keys over the keyboard: past this they hide the screen.
            .dynamicTypeSize(...DynamicTypeSize.accessibility1)
            .foregroundStyle(on ? Color.black : ShellKeyboard.fg)
            .padding(.horizontal, 10)
            .frame(minWidth: 36, minHeight: 32)
            .background(on ? ShellKeyboard.fg : ShellKeyboard.keyBg, in: RoundedRectangle(cornerRadius: 6))
    }
}

/// A key that repeats while held, as a keyboard's arrow keys do.
struct RepeatKey: View {
    var title: String
    var label: String
    var action: () -> Void
    @State private var repeating: Task<Void, Never>?

    var body: some View {
        KeyCap(title: title, on: repeating != nil)
            .contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance: 0)
                .onChanged { _ in
                    guard repeating == nil else { return }
                    action()
                    repeating = Task { @MainActor in
                        try? await Task.sleep(for: .milliseconds(400))
                        while !Task.isCancelled {
                            action()
                            try? await Task.sleep(for: .milliseconds(70))
                        }
                    }
                }
                .onEnded { _ in
                    repeating?.cancel()
                    repeating = nil
                })
            .accessibilityElement()
            .accessibilityLabel(label)
            .accessibilityAddTraits(.isButton)
            .accessibilityAction { action() }
    }
}

/// The field keys are typed into. What the keyboard commits goes out at
/// once and the field empties; text the input method is composing (pinyin)
/// stays until it is chosen. Delete on an empty field is Backspace, Return
/// is Enter, a paste is a paste, and a hardware keyboard's arrows, Esc,
/// Tab and Ctrl-letters work.
struct KeystrokeField: UIViewRepresentable {
    @Binding var focused: Bool
    var onText: (String) -> Void
    var onKey: (TerminalKey, TerminalModifiers) -> Void
    var onPaste: (String) -> Void
    var onChar: (Character, TerminalModifiers) -> Void
    /// Whether Ctrl or Alt is held on the bar: the next key then goes at
    /// once, not into the input method's composition (pinyin would hold
    /// the c of Ctrl-C).
    var modifierHeld: () -> Bool = { false }

    func makeUIView(context: Context) -> KeystrokeTextField {
        let f = KeystrokeTextField()
        f.autocorrectionType = .no
        f.autocapitalizationType = .none
        f.spellCheckingType = .no
        f.smartQuotesType = .no
        f.smartDashesType = .no
        f.smartInsertDeleteType = .no
        f.returnKeyType = .default
        f.font = .monospacedSystemFont(ofSize: 15, weight: .regular)
        f.textColor = UIColor(ShellKeyboard.fg)
        f.tintColor = UIColor(ShellKeyboard.fg)
        f.attributedPlaceholder = NSAttributedString(string: String(localized: "直接输入，按一个键发一个键"),
                                                     attributes: [.foregroundColor: UIColor(ShellKeyboard.fg.opacity(0.4))])
        f.delegate = context.coordinator
        f.addTarget(context.coordinator, action: #selector(Coordinator.changed(_:)), for: .editingChanged)
        f.setContentHuggingPriority(.defaultLow, for: .horizontal)
        f.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        return f
    }

    func updateUIView(_ f: KeystrokeTextField, context: Context) {
        context.coordinator.parent = self
        f.onKey = { onKey($0, $1) }
        f.onPaste = { onPaste($0) }
        f.onChar = { onChar($0, $1) }
        f.modifierHeld = modifierHeld
        f.onTyped = { onText($0) }
        // Only a change of focused (the keyboard button) moves the focus: a
        // tap on the field focuses it before the binding has caught up.
        guard focused != context.coordinator.focused else { return }
        context.coordinator.focused = focused
        DispatchQueue.main.async {
            if focused, !f.isFirstResponder {
                f.becomeFirstResponder()
            } else if !focused, f.isFirstResponder {
                f.resignFirstResponder()
            }
        }
    }

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    final class Coordinator: NSObject, UITextFieldDelegate {
        var parent: KeystrokeField
        /// The focus last asked for or taken, so updateUIView acts on changes only.
        var focused = false
        init(_ parent: KeystrokeField) { self.parent = parent }

        @objc func changed(_ f: UITextField) {
            guard f.markedTextRange == nil, let t = f.text, !t.isEmpty else { return }
            f.text = ""
            parent.onText(t)
        }

        func textFieldShouldReturn(_ f: UITextField) -> Bool {
            parent.onKey(.enter, [])
            return false
        }

        func textFieldDidBeginEditing(_ f: UITextField) {
            focused = true
            if !parent.focused { parent.focused = true }
        }

        func textFieldDidEndEditing(_ f: UITextField) {
            focused = false
            if parent.focused { parent.focused = false }
        }
    }
}

final class KeystrokeTextField: UITextField {
    var onKey: ((TerminalKey, TerminalModifiers) -> Void)?
    var onPaste: ((String) -> Void)?

    var modifierHeld: (() -> Bool)?
    var onTyped: ((String) -> Void)?

    /// With Ctrl or Alt held on the bar, what the input method starts to
    /// compose goes at once as typed: the c of Ctrl-C is a key, not pinyin.
    override func setMarkedText(_ markedText: String?, selectedRange: NSRange) {
        super.setMarkedText(markedText, selectedRange: selectedRange)
        takeComposition()
    }

    override func setAttributedMarkedText(_ markedText: NSAttributedString?, selectedRange: NSRange) {
        super.setAttributedMarkedText(markedText, selectedRange: selectedRange)
        takeComposition()
    }

    private func takeComposition() {
        guard modifierHeld?() == true, let r = markedTextRange,
              let t = text(in: r)?.replacingOccurrences(of: " ", with: ""), !t.isEmpty else { return }
        // Committing it is a change of the field, which usually sends it
        // (KeystrokeField.Coordinator.changed); send it here only if not.
        unmarkText()
        if let left = text, !left.isEmpty {
            text = ""
            onTyped?(left)
        }
    }

    override func deleteBackward() {
        if (text ?? "").isEmpty {
            onKey?(.backspace, [])
        } else {
            super.deleteBackward()
        }
    }

    override func paste(_ sender: Any?) {
        if let s = UIPasteboard.general.string, !s.isEmpty { onPaste?(s) }
    }

    private static let named: [(String, TerminalKey)] = [
        (UIKeyCommand.inputUpArrow, .up), (UIKeyCommand.inputDownArrow, .down),
        (UIKeyCommand.inputLeftArrow, .left), (UIKeyCommand.inputRightArrow, .right),
        (UIKeyCommand.inputEscape, .escape), (UIKeyCommand.inputHome, .home), (UIKeyCommand.inputEnd, .end),
        (UIKeyCommand.inputPageUp, .pageUp), (UIKeyCommand.inputPageDown, .pageDown), ("\t", .tab),
    ]

    override var keyCommands: [UIKeyCommand]? {
        var cmds: [UIKeyCommand] = []
        for flags: UIKeyModifierFlags in [[], .shift, .control, .alternate] {
            for (input, _) in Self.named {
                let c = UIKeyCommand(input: input, modifierFlags: flags, action: #selector(hardwareKey(_:)))
                c.wantsPriorityOverSystemBehavior = true
                cmds.append(c)
            }
        }
        for u in UnicodeScalar("a").value...UnicodeScalar("z").value {
            let c = UIKeyCommand(input: String(UnicodeScalar(u)!), modifierFlags: .control, action: #selector(hardwareKey(_:)))
            c.wantsPriorityOverSystemBehavior = true
            cmds.append(c)
        }
        return cmds
    }

    @objc private func hardwareKey(_ c: UIKeyCommand) {
        guard let input = c.input else { return }
        var m: TerminalModifiers = []
        if c.modifierFlags.contains(.shift) { m.insert(.shift) }
        if c.modifierFlags.contains(.control) { m.insert(.ctrl) }
        if c.modifierFlags.contains(.alternate) { m.insert(.alt) }
        if let k = Self.named.first(where: { $0.0 == input })?.1 {
            onKey?(k, m)
        } else if let ch = input.first {
            onChar?(ch, m)
        }
    }

    var onChar: ((Character, TerminalModifiers) -> Void)?
}
