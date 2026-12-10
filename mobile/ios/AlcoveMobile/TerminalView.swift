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
        lines = screen.lines
    }

    func applyFrame(_ f: TerminalFramePush) {
        guard let f = gate.frame(f) else { return }
        feedFrame(f)
        lines = screen.lines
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
    var unreadable: String?
    @State private var mirror: TerminalMirrorState?
    @State private var copied = false
    @State private var resuming = false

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
                                        Text(Self.attributed(line))
                                            .font(.system(size: 12, design: .monospaced))
                                            .fixedSize(horizontal: true, vertical: false)
                                            .frame(minHeight: 15, alignment: .leading)
                                            .id(idx)
                                    }
                                    Color.clear.frame(height: 1).id("term-bottom")
                                }
                                .padding(.horizontal, 12)
                                .padding(.vertical, 10)
                                .textSelection(.enabled)
                            }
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

            if canType {
                TerminalInputBar { data in
                    model.typeIntoTerminal(workspace: workspace, session: session, data)
                }
            }
            footer
        }
        .accessibilityIdentifier("terminal-mirror-view")
        .task(id: session) {
            mirror = model.startWatchingTerminal(workspace: workspace, session: session)
        }
        .onDisappear {
            model.stopWatchingTerminal(workspace: workspace, session: session)
        }
    }

    /// Keys go to the program only while it runs and this phone may act.
    private var canType: Bool { model.online && !model.readOnly && mirror?.alive == true }

    @ViewBuilder
    private var footer: some View {
        let liveOnline = model.online && mirror?.alive == true
        HStack(spacing: 10) {
            Circle()
                .fill(liveOnline ? Pc.done : Pc.ink3)
                .frame(width: 7, height: 7)
            Text(!model.online ? "连接已断开，重连后将自动刷新画面" : mirror?.alive == true ? (model.readOnly ? "终端原样画面（只读）" : "终端原样画面") : "程序已退出，显示最后的终端内容")
                .font(.caption)
                .foregroundStyle(Self.surfaceFg.opacity(0.75))
                .lineLimit(1)
            if let mirror, mirror.cols > 0, mirror.rows > 0 {
                Text("\(mirror.cols)×\(mirror.rows)")
                    .font(.caption2.monospacedDigit())
                    .foregroundStyle(Self.surfaceFg.opacity(0.45))
            }
            Spacer(minLength: 4)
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

    private static func attributed(_ line: TerminalLine) -> AttributedString {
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
            var font = Font.system(size: 12, weight: st.bold ? .bold : .regular, design: .monospaced)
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

/// Typing into a terminal from the phone: a line of text sent with Return
/// (an empty line sends Return alone, as "press any key" prompts want), and
/// the keys a phone keyboard lacks.
struct TerminalInputBar: View {
    var send: (Data) -> Void
    @State private var text = ""
    @FocusState private var focused: Bool

    private static let bg = Color(red: 0.12, green: 0.13, blue: 0.16)
    private static let keyBg = Color(red: 0.20, green: 0.21, blue: 0.25)
    private static let fg = Color(red: 0.90, green: 0.91, blue: 0.93)
    private static let ctrlLetters: [Character] = ["C", "D", "Z", "L", "R", "A", "E", "U", "W", "K"]

    var body: some View {
        VStack(spacing: 8) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    key("Esc", .escape)
                    key("Tab", .tab)
                    Menu {
                        ForEach(Self.ctrlLetters, id: \.self) { c in
                            Button("Ctrl-\(String(c))") {
                                if let d = TerminalKey.control(c) { send(d) }
                            }
                        }
                    } label: {
                        keyLabel("Ctrl")
                    }
                    .accessibilityLabel("Ctrl 组合键")
                    key("↑", .up, label: "上")
                    key("↓", .down, label: "下")
                    key("←", .left, label: "左")
                    key("→", .right, label: "右")
                    key("⌫", .backspace, label: "退格")
                    key("PgUp", .pageUp)
                    key("PgDn", .pageDown)
                }
                .padding(.horizontal, 14)
            }
            HStack(spacing: 8) {
                TextField("", text: $text, prompt: Text("输入后按回车发送").foregroundStyle(Self.fg.opacity(0.4)))
                    .font(.system(size: 14, design: .monospaced))
                    .foregroundStyle(Self.fg)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .submitLabel(.send)
                    .focused($focused)
                    .onSubmit(submit)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(Self.keyBg, in: RoundedRectangle(cornerRadius: 8))
                    .accessibilityIdentifier("terminal-input")
                Button(action: submit) {
                    Image(systemName: "return")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(Self.fg)
                        .frame(width: 38, height: 36)
                        .background(Self.keyBg, in: RoundedRectangle(cornerRadius: 8))
                }
                .buttonStyle(.plain)
                .accessibilityLabel("回车")
            }
            .padding(.horizontal, 14)
        }
        .padding(.vertical, 8)
        .background(Self.bg)
    }

    private func submit() {
        var data = TerminalKey.text(text)
        data.append(TerminalKey.enter.bytes)
        send(data)
        text = ""
        focused = true
    }

    private func key(_ title: String, _ k: TerminalKey, label: String? = nil) -> some View {
        Button { send(k.bytes) } label: { keyLabel(title) }
            .buttonStyle(.plain)
            .accessibilityLabel(label ?? title)
    }

    private func keyLabel(_ title: String) -> some View {
        Text(title)
            .font(.system(size: 13, weight: .medium, design: .monospaced))
            .foregroundStyle(Self.fg)
            .padding(.horizontal, 10)
            .frame(minWidth: 36, minHeight: 30)
            .background(Self.keyBg, in: RoundedRectangle(cornerRadius: 6))
    }
}
