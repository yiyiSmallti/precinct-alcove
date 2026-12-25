import AlcoveKit
import SwiftUI

/// An agent as 消息 lists it: Index, a runtime the desktop offers, or the
/// program of terminal sessions. Its key is what the desktop draws its
/// picture by (internal/shell/agent_logos.go): "index", a command name such
/// as "claude" or "codex", or "shell".
struct AgentContact: Identifiable, Hashable {
    var kind: String
    var title: String
    /// The runtime a new conversation with it asks for ("" the desktop's
    /// default); nil when the phone cannot start one (terminal programs).
    var runtime: String?
    /// The built-in executor as an executor (task details, task lists,
    /// pickers): a neutral mark, not Index's portrait; Index stays the
    /// butler contact.
    var builtin = false
    /// Index's own conversation on the desktop (the butler): a tap opens
    /// it and writes to her, instead of starting a task on the built-in
    /// executor. nil for every other agent.
    var butler: Bool?
    var id: String { butler == true ? "butler" : kind }

    /// The butler's contact, when the desktop offers her conversation.
    static func butler(_ name: String) -> AgentContact {
        AgentContact(kind: Permission.indexKind, title: name, runtime: nil, butler: true)
    }

    /// The built-in executor as 消息 lists it: its own row, named and
    /// marked as an executor whatever the desktop calls the runtime.
    static func executor(ready: Bool) -> AgentContact {
        AgentContact(kind: Permission.indexKind, title: String(localized: "内置执行者"), runtime: ready ? Permission.indexKind : nil, builtin: true)
    }
}

extension AppModel {
    /// An agent's key from a runtime kind, as the desktop reads it: Index's
    /// for her own, "-native" dropped, claude-code as claude.
    static func agentKey(kind: String) -> String { Permission.executorKey(kind) }

    /// Who runs a conversation, by key: a terminal session by its program,
    /// anything else by its runtime.
    func agentKey(_ ws: String, _ t: TaskMeta) -> String {
        if isTerminal(ws, t.id) {
            let program = terminalInfo(t.id)?.program ?? t.terminal?.program ?? "shell"
            return program.isEmpty ? "shell" : program
        }
        return Self.agentKey(kind: t.runtimeKind)
    }

    /// Whether the desktop offers Index's own conversation (a desktop with
    /// the daily assistant); without it nobody named Index is shown, and
    /// a message goes to the built-in executor as a plain task.
    var hasButler: Bool { snapshot?.assistant == true }

    /// Index (when the desktop offers her conversation), the built-in
    /// executor, the desktop's other ready runtimes, and the programs of
    /// its terminal sessions, once each.
    var agentContacts: [AgentContact] {
        var list: [AgentContact] = hasButler ? [.butler(agentName)] : []
        list.append(.executor(ready: providers.contains { $0.kind == Permission.indexKind }))
        var seen: Set<String> = [Permission.indexKind]
        for p in providers where p.kind != "terminal" {
            let key = Self.agentKey(kind: p.kind)
            guard seen.insert(key).inserted else { continue }
            list.append(AgentContact(kind: key, title: p.displayTitle, runtime: p.kind))
        }
        let terminals = (snapshot?.tasks ?? [:]).flatMap { ws, ts in ts.filter { isTerminal(ws, $0.id) }.map { (ws, $0) } }
        for (ws, t) in terminals.sorted(by: { ($0.1.updatedAt ?? .distantPast) > ($1.1.updatedAt ?? .distantPast) }) {
            let key = agentKey(ws, t)
            guard seen.insert(key).inserted else { continue }
            list.append(AgentContact(kind: key, title: terminalTitle(ws, t.id), runtime: nil))
        }
        return list
    }

    /// The agent with a key, also when the desktop no longer lists it.
    /// Index's key is the built-in executor: whoever runs a task, never the
    /// butler (hers is her own conversation, see butlerContact).
    func contact(for key: String) -> AgentContact {
        if key == Permission.indexKind { return .executor(ready: providers.contains { $0.kind == Permission.indexKind }) }
        return agentContacts.first { $0.kind == key } ?? AgentContact(kind: key, title: runtimeTitle(key), runtime: nil)
    }

    /// Index as the butler, where the desktop offers her conversation;
    /// nil where it does not, so nobody draws her where she is not.
    var butlerContact: AgentContact? { hasButler ? .butler(agentName) : nil }

    /// The last line of Index's own conversation once it was read, else
    /// nothing: her row shows that, and never a task of the executor's.
    var butlerLastMessage: BotMessage? { hasButler ? botMessages[butlerBotID]?.last : nil }

    /// Where 消息's own composer sends (ComposerTarget.of): to her where the
    /// desktop has her, else a new task on the built-in executor.
    var composerTarget: ComposerTarget {
        .of(assistant: hasButler, butlerName: agentName, executorName: runtimeTitle(Permission.indexKind))
    }

    /// The approvals and questions of the assistant's own sessions, as
    /// the desktop names them in its snapshot.
    var butlerRequests: (approvals: [PendingApproval], questions: [PendingQuestion]) {
        let mine = Set(snapshot?.assistantSessions ?? [])
        return (approvals.filter { mine.contains($0.request.sessionId) }, questions.filter { mine.contains($0.request.sessionId) })
    }

    /// A runtime as an executor: the built-in executor wears a neutral mark
    /// and name, while Index's own contact keeps her portrait and name.
    func executorContact(for kind: String) -> AgentContact {
        if Permission.isBuiltinExecutor(kind) {
            return AgentContact(kind: Permission.indexKind, title: runtimeTitle(Permission.indexKind),
                                runtime: Permission.indexKind, builtin: true)
        }
        return contact(for: Self.agentKey(kind: kind))
    }

    /// The executor of a task: a terminal session by its program, anything
    /// else by its runtime.
    func executorContact(_ ws: String, _ t: TaskMeta) -> AgentContact {
        if isTerminal(ws, t.id) { return contact(for: agentKey(ws, t)) }
        return executorContact(for: t.runtimeKind)
    }

    /// The bots 消息 lists: a local coding CLI's bot gives way to its
    /// executor when the desktop offers that executor for new conversations.
    var listedBots: [BotSummary] {
        let options = providers
        return bots.filter { !$0.hiddenInContactList(providers: options) }
    }

    /// The conversations an agent ran, newest first, across workspaces.
    func conversations(by key: String) -> [(workspace: String, task: TaskMeta)] {
        recentConversations(limit: .max).filter { agentKey($0.workspace, $0.task) == key }
    }

    /// The runtime a new conversation with an agent asks for.
    func newKind(for key: String) -> String { contact(for: key).runtime ?? "" }
}

/// An agent's picture, as the desktop draws it: Index's portrait in a
/// circle, a neutral mark for the built-in executor, a runtime's or a
/// terminal program's logo on a white tile, a terminal for a shell, and a
/// grey tile with the initial for the rest.
/// The logos are the desktop's (internal/shell/agent-logos, sources in its
/// SOURCES.md).
struct AgentAvatar: View {
    var agent: AgentContact
    var size: CGFloat = 46

    var body: some View {
        Group {
            if agent.builtin {
                Image(systemName: "person.fill")
                    .font(.system(size: size * 0.44, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: size, height: size)
                    .background(Color(red: 0x5B / 255, green: 0x64 / 255, blue: 0x72 / 255),
                                in: RoundedRectangle(cornerRadius: size * 0.24, style: .continuous))
            } else if agent.kind == Permission.indexKind {
                Image("index-avatar")
                    .resizable()
                    .scaledToFill()
                    .frame(width: size, height: size)
                    .clipShape(Circle())
            } else if UIImage(named: "agent-\(agent.kind)") != nil {
                Image("agent-\(agent.kind)")
                    .resizable()
                    .scaledToFill()
                    .frame(width: size, height: size)
                    .background(Color.white)
                    .clipShape(RoundedRectangle(cornerRadius: size * 0.24, style: .continuous))
            } else if agent.kind == "shell" {
                Image(systemName: "terminal")
                    .font(.system(size: size * 0.42, weight: .semibold))
                    .foregroundStyle(Pc.termInk)
                    .frame(width: size, height: size)
                    .background(Pc.term, in: RoundedRectangle(cornerRadius: size * 0.24, style: .continuous))
            } else {
                Text(String(agent.title.prefix(1)).uppercased())
                    .font(.system(size: size * 0.58, weight: .bold))
                    .foregroundStyle(.white)
                    .frame(width: size, height: size)
                    .background(Color(red: 0x5B / 255, green: 0x64 / 255, blue: 0x72 / 255),
                                in: RoundedRectangle(cornerRadius: size * 0.24, style: .continuous))
            }
        }
        .accessibilityHidden(true)
    }
}

/// Renders a desktop-identical stone avatar (`internal/core/stoneface`) on iOS.
struct StoneFaceView: View {
    var face: StoneFace
    var size: CGFloat = 50

    var body: some View {
        Canvas { ctx, sz in
            let s = Double(min(sz.width, sz.height))
            let base = face.colour.rgb
            let white: (UInt8, UInt8, UInt8) = (0xff, 0xff, 0xff)
            let black: (UInt8, UInt8, UInt8) = (0x10, 0x12, 0x18)

            func mix(_ a: (UInt8, UInt8, UInt8), _ b: (UInt8, UInt8, UInt8), _ t: Double) -> Color {
                func lerp(_ x: UInt8, _ y: UInt8) -> Double {
                    (Double(x) + (Double(y) - Double(x)) * t).rounded() / 255.0
                }
                return Color(red: lerp(a.0, b.0), green: lerp(a.1, b.1), blue: lerp(a.2, b.2))
            }

            func fill(_ color: Color, dx: Double = 0, dy: Double = 0, _ build: (inout StonePen) -> Void) {
                var pen = StonePen(s: s, dx: dx, dy: dy)
                build(&pen)
                ctx.fill(pen.path, with: .color(color))
            }

            ctx.fill(Path(CGRect(origin: .zero, size: sz)), with: .color(mix(base, white, 0.84)))

            // Shadow, underside, body, shine.
            fill(mix(base, white, 0.66)) { $0.ellipse(0.5, 0.84, 0.31, 0.045) }
            fill(mix(base, black, 0.28), dy: 0.035) { $0.drawBody(face.shape) }
            fill(mix(base, white, 0.0)) { $0.drawBody(face.shape) }
            fill(mix(base, white, 0.42)) { $0.drawShine(face.shape) }

            // Eyes: sclera, dark pupil looking slightly up-right, glint.
            let ink = mix(base, black, 0.78)
            let y = face.shape.eyeY
            for x in [0.415, 0.585] {
                fill(.white) { $0.ellipse(x, y, 0.062, 0.075) }
                fill(ink) { $0.ellipse(x + 0.012, y - 0.008, 0.036, 0.046) }
                fill(.white) { $0.ellipse(x + 0.024, y - 0.026, 0.012, 0.012) }
            }
        }
        .frame(width: size, height: size)
        .clipShape(Circle())
    }
}

private struct StonePen {
    static let zoom = 1.14
    static let lift = 0.035
    static let k = 0.5523

    let s: Double
    let dx: Double
    let dy: Double
    var path = Path()

    func pt(_ x: Double, _ y: Double) -> CGPoint {
        let px = ((x + dx - 0.5) * Self.zoom + 0.5) * s
        let py = ((y + dy - 0.5) * Self.zoom + 0.5 - Self.lift) * s
        return CGPoint(x: px, y: py)
    }

    mutating func move(_ x: Double, _ y: Double) { path.move(to: pt(x, y)) }
    mutating func line(_ x: Double, _ y: Double) { path.addLine(to: pt(x, y)) }
    mutating func cube(_ x1: Double, _ y1: Double, _ x2: Double, _ y2: Double, _ x: Double, _ y: Double) {
        path.addCurve(to: pt(x, y), control1: pt(x1, y1), control2: pt(x2, y2))
    }

    mutating func poly(_ pts: [Double]) {
        guard pts.count >= 4 else { return }
        move(pts[0], pts[1])
        var i = 2
        while i + 1 < pts.count {
            line(pts[i], pts[i + 1])
            i += 2
        }
        path.closeSubpath()
    }

    mutating func smooth(_ pts: [Double]) {
        let n = pts.count / 2
        guard n >= 3 else { return }
        func at(_ i: Int) -> (Double, Double) {
            let idx = ((i % n) + n) % n
            return (pts[2 * idx], pts[2 * idx + 1])
        }
        let p0 = at(0)
        move(p0.0, p0.1)
        for i in 0..<n {
            let a = at(i - 1), b = at(i), c = at(i + 1), d = at(i + 2)
            cube(b.0 + (c.0 - a.0) / 6, b.1 + (c.1 - a.1) / 6,
                 c.0 - (d.0 - b.0) / 6, c.1 - (d.1 - b.1) / 6,
                 c.0, c.1)
        }
        path.closeSubpath()
    }

    mutating func ellipse(_ cx: Double, _ cy: Double, _ rx: Double, _ ry: Double) {
        let k = Self.k
        move(cx + rx, cy)
        cube(cx + rx, cy + ry * k, cx + rx * k, cy + ry, cx, cy + ry)
        cube(cx - rx * k, cy + ry, cx - rx, cy + ry * k, cx - rx, cy)
        cube(cx - rx, cy - ry * k, cx - rx * k, cy - ry, cx, cy - ry)
        cube(cx + rx * k, cy - ry, cx + rx, cy - ry * k, cx + rx, cy)
        path.closeSubpath()
    }

    mutating func arc(_ cx: Double, _ cy: Double, _ rx: Double, _ ry: Double, _ a0: Double, _ a1: Double, _ width: Double) {
        let n = 24
        func at(_ a: Double, _ grow: Double) -> (Double, Double) {
            let r = a * .pi / 180
            return (cx + (rx + grow) * cos(r), cy + (ry + grow) * sin(r))
        }
        let h = width / 2
        let p0 = at(a0, h)
        move(p0.0, p0.1)
        for i in 1...n {
            let p = at(a0 + (a1 - a0) * Double(i) / Double(n), h)
            line(p.0, p.1)
        }
        for i in stride(from: n, through: 0, by: -1) {
            let p = at(a0 + (a1 - a0) * Double(i) / Double(n), -h)
            line(p.0, p.1)
        }
        path.closeSubpath()
        for a in [a0, a1] {
            let p = at(a, 0)
            ellipse(p.0, p.1, h, h)
        }
    }

    mutating func roundRect(_ x0: Double, _ y0: Double, _ x1: Double, _ y1: Double, _ r: Double) {
        let k = Self.k
        move(x0 + r, y0)
        line(x1 - r, y0)
        cube(x1 - r + r * k, y0, x1, y0 + r - r * k, x1, y0 + r)
        line(x1, y1 - r)
        cube(x1, y1 - r + r * k, x1 - r + r * k, y1, x1 - r, y1)
        line(x0 + r, y1)
        cube(x0 + r - r * k, y1, x0, y1 - r + r * k, x0, y1 - r)
        line(x0, y0 + r)
        cube(x0, y0 + r - r * k, x0 + r - r * k, y0, x0 + r, y0)
        path.closeSubpath()
    }

    mutating func drawBody(_ shape: StoneFace.Shape) {
        switch shape {
        case .pebble:
            ellipse(0.5, 0.58, 0.34, 0.25)
        case .boulder:
            smooth([0.2, 0.7, 0.17, 0.52, 0.26, 0.35, 0.42, 0.26, 0.6, 0.27, 0.76, 0.36, 0.83, 0.55, 0.79, 0.72, 0.6, 0.8, 0.38, 0.8])
        case .block:
            roundRect(0.2, 0.33, 0.8, 0.8, 0.11)
        case .crystal:
            poly([0.5, 0.14, 0.72, 0.34, 0.7, 0.72, 0.5, 0.86, 0.3, 0.72, 0.28, 0.34])
        case .peak:
            smooth([0.16, 0.8, 0.22, 0.6, 0.34, 0.42, 0.46, 0.2, 0.54, 0.2, 0.66, 0.4, 0.8, 0.58, 0.84, 0.8])
        case .drop:
            move(0.5, 0.16)
            cube(0.58, 0.3, 0.79, 0.47, 0.79, 0.64)
            cube(0.79, 0.8, 0.66, 0.86, 0.5, 0.86)
            cube(0.34, 0.86, 0.21, 0.8, 0.21, 0.64)
            cube(0.21, 0.47, 0.42, 0.3, 0.5, 0.16)
            path.closeSubpath()
        }
    }

    mutating func drawShine(_ shape: StoneFace.Shape) {
        switch shape {
        case .pebble:
            arc(0.5, 0.6, 0.27, 0.2, 200, 245, 0.028)
        case .boulder:
            arc(0.5, 0.56, 0.26, 0.23, 195, 245, 0.028)
        case .block:
            roundRect(0.27, 0.39, 0.5, 0.435, 0.022)
        case .crystal:
            poly([0.5, 0.19, 0.5, 0.36, 0.33, 0.37])
        case .peak:
            smooth([0.33, 0.5, 0.42, 0.32, 0.47, 0.26, 0.46, 0.33, 0.39, 0.46])
        case .drop:
            smooth([0.3, 0.6, 0.33, 0.5, 0.41, 0.4, 0.43, 0.44, 0.37, 0.52, 0.33, 0.62])
        }
    }
}

/// The agent of the conversation on screen, for the rows of its transcript.
private struct ChatAgentKey: EnvironmentKey {
    static let defaultValue: AgentContact? = nil
}

extension EnvironmentValues {
    var chatAgent: AgentContact? {
        get { self[ChatAgentKey.self] }
        set { self[ChatAgentKey.self] = newValue }
    }
}
