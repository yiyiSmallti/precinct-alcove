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
    private var lastSeq: UInt64 = 0
    private var initialized = false
    private var pendingFrames: [TerminalFramePush] = []
    private var watchGen = 0

    init(workspaceID: String, sessionID: String) {
        self.workspaceID = workspaceID
        self.sessionID = sessionID
        self.screen = TerminalScreen(cols: 80, rows: 24)
    }

    /// Marks the start of a new watch request (initial open or reconnect) so
    /// frames arriving before the initial screen response are queued in order.
    @discardableResult
    func beginWatch() -> Int {
        watchGen += 1
        initialized = false
        loading = true
        error = nil
        lastSeq = 0
        pendingFrames = []
        return watchGen
    }

    func applyInitial(_ r: TerminalWatchResponse, gen: Int) {
        guard gen == watchGen else { return }
        loading = false
        error = nil
        alive = r.alive
        cols = max(r.cols, 1)
        rows = max(r.rows, 1)
        lastSeq = r.seq
        screen = TerminalScreen(cols: cols, rows: rows)
        if let data = r.data, !data.isEmpty {
            screen.feed(data)
        }
        initialized = true
        let queued = pendingFrames.filter { $0.seq > lastSeq }.sorted { $0.seq < $1.seq }
        pendingFrames = []
        for f in queued {
            feedFrame(f)
        }
        lines = screen.lines
    }

    func applyFrame(_ f: TerminalFramePush) {
        if !initialized {
            pendingFrames.append(f)
            if pendingFrames.count > 512 {
                pendingFrames.removeFirst(pendingFrames.count - 512)
            }
            return
        }
        guard f.seq > lastSeq else { return }
        feedFrame(f)
        lines = screen.lines
    }

    private func feedFrame(_ f: TerminalFramePush) {
        guard f.seq > lastSeq else { return }
        lastSeq = f.seq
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

    @ViewBuilder
    private var footer: some View {
        let liveOnline = model.online && mirror?.alive == true
        HStack(spacing: 10) {
            Circle()
                .fill(liveOnline ? Pc.done : Pc.ink3)
                .frame(width: 7, height: 7)
            Text(!model.online ? "连接已断开，重连后将自动刷新画面" : mirror?.alive == true ? "终端原样画面（只看）" : "程序已退出，显示最后的终端内容")
                .font(.caption)
                .foregroundStyle(Self.surfaceFg.opacity(0.75))
                .lineLimit(1)
            if let mirror, mirror.cols > 0, mirror.rows > 0 {
                Text("\(mirror.cols)×\(mirror.rows)")
                    .font(.caption2.monospacedDigit())
                    .foregroundStyle(Self.surfaceFg.opacity(0.45))
            }
            Spacer(minLength: 4)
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
