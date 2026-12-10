import AlcoveKit
import SwiftUI

/// 对话: Index's page. It opens on a new conversation with her, the
/// conversations that moved last listed under her like a chat list; a
/// conversation opens over it, the tab bar out of the way.
struct ChatTab: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav

    var body: some View {
        @Bindable var nav = nav
        NavigationStack(path: $nav.chat) {
            AgentHome(target: $nav.target) { nav.chat.append(.pair) }
                .background(Pc.paper.ignoresSafeArea())
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .topBarLeading) {
                        Button { nav.chat.append(.settings) } label: {
                            Image(systemName: "gearshape").font(.system(size: 16, weight: .medium))
                        }
                        .tint(Pc.ink)
                        .accessibilityLabel("设置")
                        .accessibilityIdentifier("open-settings")
                    }
                    ToolbarItem(placement: .principal) {
                        DeskMenu(addDesktop: { nav.chat.append(.pair) }) {
                            HStack(spacing: 6) {
                                LinkDot()
                                Text(model.active?.deviceName ?? "电脑").font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                                if model.readOnly { Text("只读").font(.caption2.weight(.medium)).foregroundStyle(Pc.ink3) }
                                Image(systemName: "chevron.down").font(.system(size: 9, weight: .bold)).foregroundStyle(Pc.ink3)
                            }
                            .frame(maxWidth: 220)
                        }
                        .buttonStyle(.plain)
                    }
                    ToolbarItem(placement: .topBarTrailing) {
                        Button { nav.startNew(in: nil) } label: {
                            Image(systemName: "square.and.pencil").font(.system(size: 17, weight: .medium))
                        }
                        .tint(Pc.ink)
                        .accessibilityLabel("新会话")
                        .accessibilityIdentifier("new-task")
                    }
                }
                .navigationDestination(for: Route.self) { RouteDestination(route: $0, path: $nav.chat) }
        }
        .onChange(of: nav.chat) { dismissKeyboard() }
    }
}

/// One conversation over 对话: its title and where it runs on top, which
/// opens its menu, and for a Claude or Codex terminal session a switch
/// between the conversation and the terminal itself.
struct ConversationPage: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var conversation: OpenConversation
    @Binding var path: [Route]
    @State private var showTerminal = false
    @State private var reviewing: OpenConversation?

    var body: some View {
        @Bindable var nav = nav
        let c = conversation
        ConversationScreen(conversation: c, showTerminal: $showTerminal, answering: $nav.answering) { path.append(.pair) }
            .id(c)
            .background(Pc.paper.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar(.hidden, for: .tabBar)
            .toolbar {
                ToolbarItem(placement: .principal) { header }
                if canToggleTerminal {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button { showTerminal.toggle() } label: {
                            HStack(spacing: 4) {
                                Image(systemName: showTerminal ? "bubble.left.and.bubble.right" : "terminal")
                                    .font(.system(size: 13, weight: .semibold))
                                Text(showTerminal ? "对话" : "终端")
                                    .font(.caption.weight(.semibold))
                            }
                            .foregroundStyle(Pc.ink)
                            .padding(.horizontal, 10)
                            .frame(height: 28)
                            .background(Pc.btn, in: Capsule())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(showTerminal ? "切到对话视图" : "切到终端画面")
                        .accessibilityIdentifier("terminal-view-toggle")
                    }
                }
            }
            .sheet(item: $reviewing) { c in ReviewSheet(workspace: c.workspace, task: c.session) }
    }

    private var header: some View {
        let c = conversation
        return Menu {
            if let ws = model.workspace(c.workspace) {
                Section(c.workspace == model.scratchID ? "默认文件夹" : ws.name) {
                    Text(ws.dir)
                }
            }
            if canToggleTerminal {
                Button { showTerminal.toggle() } label: {
                    Label(showTerminal ? "回到对话视图" : "查看终端画面", systemImage: showTerminal ? "bubble.left.and.bubble.right" : "terminal")
                }
            }
            Button { Task { await model.load(model.transcript(workspace: c.workspace, session: c.session)) } } label: {
                Label("重新读取会话", systemImage: "arrow.clockwise")
            }
            Button { reviewing = c } label: {
                Label("查看改动并评论", systemImage: "text.bubble")
            }
            if c.workspace != model.scratchID {
                Button {
                    nav.contacts = [.project(c.workspace)]
                    nav.tab = .contacts
                } label: { Label("查看项目", systemImage: "folder") }
            }
            if model.isRunning(c.session), !model.readOnly {
                Button(role: .destructive) {
                    Task { await model.cancel(workspace: c.workspace, session: c.session) }
                } label: { Label("停止这一轮", systemImage: "stop.circle") }
            }
        } label: {
            VStack(spacing: 1) {
                HStack(spacing: 4) {
                    Text(title).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                    Image(systemName: "chevron.down").font(.system(size: 9, weight: .bold)).foregroundStyle(Pc.ink3)
                }
                HStack(spacing: 2) {
                    IndexMark(phase: phase, size: 16)
                    Text("\(agent) · \(model.place(c.workspace))")
                        .font(.caption2).foregroundStyle(Pc.ink3).lineLimit(1)
                }
            }
            .frame(maxWidth: 230)
            .accessibilityElement(children: .combine)
        }
        .buttonStyle(.plain)
    }

    private var phase: IndexMark.Phase {
        if !model.online { return .stopped }
        if model.waiting(conversation.session) { return .waiting }
        return model.isRunning(conversation.session) ? .working : .idle
    }

    private var agent: String {
        let c = conversation
        if model.isTerminal(c.workspace, c.session) { return model.terminalTitle(c.workspace, c.session) }
        let kind = model.task(c.workspace, c.session)?.runtimeKind ?? "dsh"
        return kind == "dsh" ? model.agentName : model.runtimeTitle(kind)
    }

    private var canToggleTerminal: Bool {
        let c = conversation
        guard model.isTerminal(c.workspace, c.session) else { return false }
        let info = model.terminalInfo(c.session)
        let program = info?.program ?? model.task(c.workspace, c.session)?.terminal?.program ?? ""
        if program == "shell" { return false }
        if let u = info?.unreadable, !u.isEmpty { return false }
        return true
    }

    private var title: String {
        if let t = model.task(conversation.workspace, conversation.session)?.title, !t.isEmpty { return t }
        return "新会话"
    }
}

/// The desktops this phone is paired with, to switch between, and 添加电脑.
struct DeskMenu<Label: View>: View {
    @Environment(AppModel.self) private var model
    var addDesktop: () -> Void
    @ViewBuilder var label: Label

    var body: some View {
        Menu {
            Section {
                ForEach(model.desktops) { d in
                    Button { model.select(d.id) } label: {
                        if d.id == model.activeID { SwiftUI.Label(d.deviceName, systemImage: "checkmark") } else { Text(d.deviceName) }
                    }
                }
            }
            Button(action: addDesktop) { SwiftUI.Label("添加电脑", systemImage: "plus") }
        } label: { label }
        .accessibilityLabel("切换电脑")
    }
}

/// The link to the desktop as one small mark: connected, connecting, or not.
struct LinkDot: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        Group {
            switch model.link {
            case .online: Circle().fill(Pc.done).frame(width: 7, height: 7)
            case .connecting: Spinner(size: 11)
            case .offline, .idle: Circle().strokeBorder(Pc.danger, lineWidth: 1.5).frame(width: 8, height: 8)
            }
        }
        .frame(width: 11, height: 11)
    }
}

/// A new conversation: her greeting, a line for what waits on you, the
/// conversations that moved last, and at the foot a few ways to start and
/// the composer.
private struct AgentHome: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @Binding var target: NewTarget
    var onRepair: () -> Void
    @State private var draft = ""
    @FocusState private var focused: Bool

    var body: some View {
        let waiting = model.waitingCount
        let recent = model.recentConversations(limit: 30)
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                LinkStatus(onRepair: onRepair)
                greeting
                    .padding(.top, 20)
                    .padding(.bottom, 22)
                if waiting > 0 {
                    WaitingLine(count: waiting) { nav.tab = .inbox }
                        .padding(.bottom, 6)
                }
                if !recent.isEmpty {
                    ListSection(title: "最近会话")
                    LazyVStack(spacing: 0) {
                        ForEach(Array(recent.enumerated()), id: \.element.task.id) { i, r in
                            Button { nav.open(r.workspace, r.task.id) } label: {
                                ChatRow(workspace: r.workspace, task: r.task)
                            }
                            .buttonStyle(RowPress())
                            if i < recent.count - 1 { RowDivider() }
                        }
                    }
                }
            }
            .padding(.horizontal, 18)
            .padding(.bottom, 12)
        }
        .scrollDismissesKeyboard(.interactively)
        .safeAreaInset(edge: .bottom) {
            VStack(spacing: 0) {
                // Ways to start, while nothing waits on you.
                if draft.isEmpty, !focused, model.online, !model.readOnly, waiting == 0 {
                    Starters { prompt in
                        draft = prompt
                        focused = true
                    }
                    .transition(.opacity.combined(with: .move(edge: .bottom)))
                }
                Composer(mode: .new($target), draft: $draft, focused: $focused) { ws, sid in nav.open(ws, sid) }
            }
            .background {
                // The page fades out under the ways to start too.
                LinearGradient(stops: [.init(color: Pc.paper.opacity(0), location: 0), .init(color: Pc.paper, location: 0.35)],
                               startPoint: .top, endPoint: .bottom)
                    .ignoresSafeArea(edges: .bottom)
                    .allowsHitTesting(false)
            }
            .animation(.snappy(duration: 0.25), value: focused)
        }
    }

    /// Her mark in its light and the hour's greeting.
    private var greeting: some View {
        HStack(alignment: .center, spacing: 16) {
            ZStack {
                MarkGlow(phase: heroPhase, size: 96)
                IndexMark(phase: heroPhase, size: 52)
            }
            .frame(width: 52, height: 52)
            VStack(alignment: .leading, spacing: 4) {
                Text(Greeting.now()).font(.pcDisplay).foregroundStyle(Pc.ink)
                Text(question).font(.subheadline).foregroundStyle(Pc.ink3)
            }
            .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.horizontal, 2)
        .accessibilityElement(children: .combine)
    }

    private var question: String {
        let waiting = model.waitingCount
        if waiting == 1 { return "有一件事在等你点头。" }
        if waiting > 1 { return "有 \(waiting) 件事在等你点头。" }
        if !model.online { return "等电脑连上就能开始。" }
        if !model.runningConversations.isEmpty { return "我在忙，还能再接一件。" }
        return "今天要做点什么？"
    }

    private var heroPhase: IndexMark.Phase {
        if !model.online { return .stopped }
        if model.waitingCount > 0 { return .waiting }
        return model.runningConversations.isEmpty ? .idle : .working
    }
}

/// What waits on you, as one line that leads to 待办.
private struct WaitingLine: View {
    var count: Int
    var action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                StatusMark(tone: .waiting, size: 16)
                Text("\(count) 件事等你处理").font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
                Spacer(minLength: 4)
                Text("去待办").font(.footnote.weight(.medium)).foregroundStyle(Pc.ink3)
                Image(systemName: "chevron.right").font(.caption2.weight(.semibold)).foregroundStyle(Pc.ink3)
            }
            .padding(.horizontal, 14)
            .frame(height: 48)
            .glassSurface(in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous), interactive: true)
        }
        .buttonStyle(CardPress())
        .accessibilityIdentifier("waiting-line")
    }
}

/// A card that sinks a little while pressed.
struct CardPress: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.97 : 1)
            .opacity(configuration.isPressed ? 0.85 : 1)
            .animation(.easeOut(duration: 0.12), value: configuration.isPressed)
    }
}

/// Ways to start, over the composer: each fills it in to send or change.
private struct Starters: View {
    var pick: (String) -> Void

    private static let items: [(icon: String, title: String, prompt: String)] = [
        ("doc.text.magnifyingglass", "看看最近改了什么", "看看这里最近的提交和还没提交的改动，用几句话告诉我改了什么。"),
        ("checkmark.seal", "跑一遍测试", "跑一遍这里的测试，有失败的话找出原因告诉我。"),
        ("map", "讲讲这个项目", "读一下这里的代码，讲讲它的结构和主要模块。"),
        ("checklist", "整理待办", "找出代码里的 TODO 和 FIXME，按文件列个清单。"),
    ]

    var body: some View {
        ScrollView(.horizontal) {
            HStack(spacing: 8) {
                ForEach(Self.items, id: \.title) { s in
                    Button { pick(s.prompt) } label: {
                        HStack(spacing: 6) {
                            Image(systemName: s.icon).font(.system(size: 13, weight: .medium)).foregroundStyle(Pc.ink3)
                            Text(s.title).font(.footnote.weight(.medium)).foregroundStyle(Pc.ink)
                        }
                        .padding(.horizontal, 14)
                        .frame(height: 38)
                        .background(Pc.raised, in: Capsule())
                        .overlay(Capsule().strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale))
                    }
                    .buttonStyle(CardPress())
                }
            }
            .padding(.horizontal, 14)
        }
        .scrollIndicators(.hidden)
        .padding(.top, 8)
    }
}
