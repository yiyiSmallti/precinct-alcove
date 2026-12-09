import AlcoveKit
import SwiftUI

/// The phone after pairing: a personal agent. It opens on a new
/// conversation with Index; what waits for you and what is running sit
/// under her, past conversations and projects in the sidebar, which the page
/// slides aside to show.
struct AgentView: View {
    @Environment(AppModel.self) private var model
    @State private var path: [Route] = []
    @State private var current: OpenConversation?
    @State private var showTerminal = false
    @State private var target = NewTarget()
    @State private var drawer = false
    @State private var answering: PendingQuestion?
    @State private var reviewing: OpenConversation?
    @GestureState(resetTransaction: Transaction(animation: .snappy(duration: 0.28))) private var drag: CGFloat = 0

    var body: some View {
        GeometryReader { geo in
            let width = min(geo.size.width * 0.84, 340)
            let x = min(max((drawer ? width : 0) + drag, 0), width)
            let progress = x / width
            ZStack(alignment: .leading) {
                Sidebar(current: current, isNew: current == nil, isOpen: drawer, open: open, startNew: startNew, settings: {
                    setDrawer(false)
                    path = [.settings]
                }, addDesktop: {
                    setDrawer(false)
                    path = [.pair]
                })
                .frame(width: width)
                .offset(x: (progress - 1) * width * 0.18)
                .gesture(slide(width))
                .allowsHitTesting(drawer)
                .accessibilityHidden(!drawer)

                page
                    .background {
                        Pc.paper
                            .shadow(color: .black.opacity(0.14 * progress), radius: 18, x: -2)
                            .ignoresSafeArea()
                    }
                    .overlay {
                        // The page dims while aside; a tap or a drag back
                        // brings it in.
                        Color.black.opacity(0.10 * progress)
                            .ignoresSafeArea()
                            .contentShape(Rectangle())
                            .allowsHitTesting(drawer)
                            .onTapGesture { setDrawer(false) }
                            .gesture(slide(width))
                            .accessibilityAddTraits(.isButton)
                            .accessibilityLabel("关闭侧栏")
                            .accessibilityHidden(!drawer)
                    }
                    .overlay(alignment: .leading) {
                        // From the left edge the sidebar follows the finger.
                        if !drawer, path.isEmpty {
                            Color.clear
                                .frame(width: 18)
                                .contentShape(Rectangle())
                                .gesture(slide(width))
                                .padding(.top, 64)
                        }
                    }
                    .offset(x: x)
                    .ignoresSafeArea(.keyboard, edges: drawer ? .bottom : [])
            }
        }
        .background(Pc.ground.ignoresSafeArea())
        .noticeBanner()
        .onChange(of: model.activeID) { current = nil; showTerminal = false; target = NewTarget() }
        .onChange(of: model.workspaces.map(\.id)) { _, ids in
            // A project removed (here or on the desktop) takes its
            // conversations with it.
            if let c = current, !ids.contains(c.workspace) { current = nil }
            if let ws = target.workspace, !ids.contains(ws) { target.workspace = nil }
        }
        .onChange(of: path) { dismissKeyboard() }
    }

    private var page: some View {
        NavigationStack(path: $path) {
            Group {
                if let c = current {
                    ConversationScreen(conversation: c, showTerminal: $showTerminal, answering: $answering) { path.append(.pair) }.id(c)
                } else {
                    AgentHome(target: $target, answering: $answering, open: open, showAll: { setDrawer(true) }) { path.append(.pair) }
                }
            }
            .background(Pc.paper.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button { setDrawer(true) } label: { SidebarGlyph() }
                        .tint(Pc.ink)
                        .accessibilityLabel("会话和项目")
                        .accessibilityIdentifier("drawer")
                }
                ToolbarItem(placement: .principal) { header }
                ToolbarItem(placement: .topBarTrailing) {
                    HStack(spacing: 12) {
                        if let c = current, canToggleTerminal(c) {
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
                        Button { startNew(in: nil) } label: {
                            Image(systemName: "square.and.pencil").font(.system(size: 17, weight: .medium))
                        }
                        .tint(Pc.ink)
                        .accessibilityLabel("新会话")
                        .accessibilityIdentifier("new-task")
                    }
                }
            }
            .navigationDestination(for: Route.self) { route in
                switch route {
                case .settings: SettingsView(path: $path)
                case .pair: PairView()
                }
            }
            .sheet(item: $answering) { q in QuestionSheet(question: q) }
            .sheet(item: $reviewing) { c in ReviewSheet(workspace: c.workspace, task: c.session) }
        }
    }

    /// Opens or closes the sidebar with the finger, from either state.
    /// Measured on the screen: the page it is attached to moves with the
    /// finger, so its own coordinates would cancel the drag out.
    private func slide(_ width: CGFloat) -> some Gesture {
        DragGesture(minimumDistance: 10, coordinateSpace: .global)
            .updating($drag) { v, s, _ in s = v.translation.width }
            .onEnded { v in
                let end = (drawer ? width : 0) + v.predictedEndTranslation.width
                setDrawer(end > width / 2)
            }
    }

    /// On a new conversation, the desktop she works on, which switches
    /// desktops; in a conversation, its title and where it runs, which
    /// opens its menu.
    @ViewBuilder
    private var header: some View {
        if let c = current {
            Menu {
                if let ws = model.workspace(c.workspace) {
                    Section(c.workspace == model.scratchID ? "默认文件夹" : ws.name) {
                        Text(ws.dir)
                    }
                }
                if canToggleTerminal(c) {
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
                if model.isRunning(c.session), !model.readOnly {
                    Button(role: .destructive) {
                        Task { await model.cancel(workspace: c.workspace, session: c.session) }
                    } label: { Label("停止这一轮", systemImage: "stop.circle") }
                }
            } label: {
                VStack(spacing: 1) {
                    HStack(spacing: 4) {
                        Text(conversationTitle(c)).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                        Image(systemName: "chevron.down").font(.system(size: 9, weight: .bold)).foregroundStyle(Pc.ink3)
                    }
                    HStack(spacing: 2) {
                        IndexMark(phase: phase(c), size: 16)
                        Text("\(agent(c)) · \(c.workspace == model.scratchID ? "默认文件夹" : model.workspace(c.workspace)?.name ?? "")")
                            .font(.caption2).foregroundStyle(Pc.ink3).lineLimit(1)
                    }
                }
                .frame(maxWidth: 230)
                .accessibilityElement(children: .combine)
            }
            .buttonStyle(.plain)
        } else {
            DeskMenu(addDesktop: { path = [.pair] }) {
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
    }

    private func phase(_ c: OpenConversation) -> IndexMark.Phase {
        if !model.online { return .stopped }
        if model.waiting(c.session) { return .waiting }
        return model.isRunning(c.session) ? .working : .idle
    }

    private func agent(_ c: OpenConversation) -> String {
        if model.isTerminal(c.workspace, c.session) {
            return model.terminalTitle(c.workspace, c.session)
        }
        let kind = model.task(c.workspace, c.session)?.runtimeKind ?? "dsh"
        return kind == "dsh" ? model.agentName : model.runtimeTitle(kind)
    }

    private func canToggleTerminal(_ c: OpenConversation) -> Bool {
        guard model.isTerminal(c.workspace, c.session) else { return false }
        let info = model.terminalInfo(c.session)
        let program = info?.program ?? model.task(c.workspace, c.session)?.terminal?.program ?? ""
        if program == "shell" { return false }
        if let u = info?.unreadable, !u.isEmpty { return false }
        return true
    }

    private func conversationTitle(_ c: OpenConversation) -> String {
        if let t = model.task(c.workspace, c.session)?.title, !t.isEmpty { return t }
        return "新会话"
    }

    private func open(_ ws: String, _ sid: String) {
        current = OpenConversation(workspace: ws, session: sid)
        let info = model.terminalInfo(sid)
        let program = info?.program ?? model.task(ws, sid)?.terminal?.program ?? ""
        showTerminal = model.isTerminal(ws, sid) && (program == "shell" || !(info?.unreadable ?? "").isEmpty)
        setDrawer(false)
    }

    private func startNew(in ws: String?) {
        current = nil
        showTerminal = false
        target = NewTarget(workspace: ws == model.scratchID ? nil : ws)
        setDrawer(false)
    }

    private func setDrawer(_ on: Bool) {
        // The keyboard would otherwise stay up beside the sidebar and come
        // back over the composer after a push.
        if on { dismissKeyboard() }
        withAnimation(.snappy(duration: 0.3)) { drawer = on }
    }
}

/// The desktops this phone is paired with, to switch between, and 添加电脑.
private struct DeskMenu<Label: View>: View {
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

/// A new conversation: her greeting, what waits for you, the work to pick
/// up again, and at the foot a few ways to start and the composer.
private struct AgentHome: View {
    @Environment(AppModel.self) private var model
    @Binding var target: NewTarget
    @Binding var answering: PendingQuestion?
    var open: (String, String) -> Void
    var showAll: () -> Void
    var onRepair: () -> Void
    @State private var draft = ""
    @FocusState private var focused: Bool

    var body: some View {
        let approvals = model.approvals
        let questions = model.questions
        let panel = model.panelWaiting
        let recent = model.recentConversations(limit: 8)
        GeometryReader { geo in
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    LinkStatus(onRepair: onRepair)
                    Spacer(minLength: 28)
                    greeting
                    Spacer(minLength: 32)
                    if !approvals.isEmpty || !questions.isEmpty || !panel.isEmpty {
                        HomeSection(title: "等你处理", count: approvals.count + questions.count + panel.count)
                        VStack(spacing: 10) {
                            ForEach(panel) { t in
                                PanelTaskCard(task: t)
                            }
                            ForEach(approvals) { a in
                                ApprovalCard(approval: a) { open(a.workspaceId, a.request.sessionId) }
                            }
                            ForEach(questions) { q in
                                QuestionCard(question: q) { answering = q }
                            }
                        }
                        .padding(.bottom, 24)
                    }
                    if !recent.isEmpty {
                        HomeSection(title: "接着做", action: ("全部", showAll))
                        ScrollView(.horizontal) {
                            HStack(spacing: 10) {
                                ForEach(recent, id: \.task.id) { r in
                                    Button { open(r.workspace, r.task.id) } label: {
                                        RecentCard(workspace: r.workspace, task: r.task)
                                    }
                                    .buttonStyle(CardPress())
                                }
                            }
                            .padding(.horizontal, 18)
                        }
                        .scrollIndicators(.hidden)
                        .padding(.horizontal, -18)
                        .padding(.bottom, 8)
                    }
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 12)
                .frame(minHeight: geo.size.height, alignment: .top)
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .safeAreaInset(edge: .bottom) {
            VStack(spacing: 0) {
                // Ways to start, while nothing waits on you.
                if draft.isEmpty, !focused, model.online, !model.readOnly, approvals.isEmpty, questions.isEmpty {
                    Starters { prompt in
                        draft = prompt
                        focused = true
                    }
                    .transition(.opacity.combined(with: .move(edge: .bottom)))
                }
                Composer(mode: .new($target), draft: $draft, focused: $focused) { ws, sid in open(ws, sid) }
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
        VStack(alignment: .leading, spacing: 18) {
            ZStack {
                MarkGlow(phase: heroPhase, size: 132)
                IndexMark(phase: heroPhase, size: 64)
            }
            .frame(width: 64, height: 64)
            VStack(alignment: .leading, spacing: 6) {
                Text(Greeting.now()).foregroundStyle(Pc.ink)
                Text(question).foregroundStyle(Pc.ink3)
            }
            .font(.pcGreeting)
            .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.horizontal, 4)
        .accessibilityElement(children: .combine)
    }

    private var question: String {
        let waiting = model.approvals.count + model.questions.count
        if waiting == 1 { return "有一件事在等你点头。" }
        if waiting > 1 { return "有 \(waiting) 件事在等你点头。" }
        if !model.online { return "等电脑连上就能开始。" }
        if !model.runningConversations.isEmpty { return "我在忙，还能再接一件。" }
        return "今天要做点什么？"
    }

    private var heroPhase: IndexMark.Phase {
        if !model.online { return .stopped }
        if !model.approvals.isEmpty || !model.questions.isEmpty { return .waiting }
        return model.runningConversations.isEmpty ? .idle : .working
    }
}

/// A section's title on the new page, with a count or an action on the right.
private struct HomeSection: View {
    var title: String
    var count: Int = 0
    var action: (String, () -> Void)?

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            Text(title).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink2)
            if count > 0 {
                Text("\(count)").font(.caption.weight(.semibold).monospacedDigit()).foregroundStyle(Pc.wait)
            }
            Spacer(minLength: 0)
            if let action {
                Button(action: action.1) {
                    HStack(spacing: 2) {
                        Text(action.0)
                        Image(systemName: "chevron.right").font(.caption2.weight(.semibold))
                    }
                    .font(.footnote.weight(.medium))
                    .foregroundStyle(Pc.ink3)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 4)
        .padding(.bottom, 10)
    }
}

/// A conversation to pick up again: where it is, its title, who runs it,
/// and whether it runs, waits on you, or when it last moved.
private struct RecentCard: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var task: TaskMeta

    var body: some View {
        let waiting = model.waiting(task.id)
        let running = model.isRunning(task.id)
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 7) {
                if workspace == model.scratchID {
                    Image(systemName: "house")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(Pc.ink2)
                        .frame(width: 20, height: 20)
                        .background(Pc.paper, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                } else {
                    WorkspaceAvatar(name: model.place(workspace), size: 20, surface: Pc.paper)
                }
                Text(model.place(workspace)).font(.caption.weight(.medium)).foregroundStyle(Pc.ink3).lineLimit(1)
                Spacer(minLength: 4)
                if waiting {
                    let waitLabel = model.approvals.contains { $0.request.sessionId == task.id } ? "待确认"
                        : model.questions.contains { $0.request.sessionId == task.id } ? "待回答" : "终端等待"
                    StatusChip(text: waitLabel, tone: .waiting)
                } else if running {
                    StatusMark(tone: .running, size: 13)
                } else if task.isTerminal {
                    Image(systemName: "terminal").font(.system(size: 11, weight: .semibold)).foregroundStyle(Pc.ink3)
                }
            }
            Text(task.title.isEmpty ? "新会话" : task.title)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(Pc.ink)
                .lineLimit(2)
                .multilineTextAlignment(.leading)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.top, 12)
            Spacer(minLength: 8)
            HStack(spacing: 4) {
                Text(running ? "进行中" : When.ago(task.updatedAt))
                if let b = task.worktree?.branch, !b.isEmpty {
                    Text("·")
                    Image(systemName: "arrow.triangle.branch").font(.system(size: 9, weight: .semibold))
                    Text(b).lineLimit(1)
                }
            }
            .font(.caption.monospacedDigit())
            .foregroundStyle(running ? Pc.accent : Pc.ink3)
        }
        .padding(14)
        .frame(width: 214, height: 124, alignment: .topLeading)
        .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
        .contentShape(RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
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

/// One conversation in a list: its title, where it is if asked, and on the
/// right that it waits on you, that it runs, or when it last moved.
struct ConversationRow: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var task: TaskMeta
    var showWhere = false
    var selected = false

    var body: some View {
        let waiting = model.waiting(task.id)
        let running = model.isRunning(task.id)
        HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 5) {
                    if task.isTerminal {
                        Image(systemName: "terminal")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(Pc.ink3)
                    }
                    Text(task.title.isEmpty ? "新会话" : task.title)
                        .font(.subheadline.weight(selected ? .semibold : .regular))
                        .foregroundStyle(Pc.ink)
                        .lineLimit(1)
                }
                if showWhere {
                    Text(workspace == model.scratchID ? "默认文件夹" : model.workspace(workspace)?.name ?? "")
                        .font(.caption).foregroundStyle(Pc.ink3).lineLimit(1)
                }
            }
            Spacer(minLength: 6)
            if waiting {
                let waitLabel = model.approvals.contains { $0.request.sessionId == task.id } ? "待确认"
                    : model.questions.contains { $0.request.sessionId == task.id } ? "待回答" : "终端等待"
                StatusChip(text: waitLabel, tone: .waiting)
            } else if running {
                StatusMark(tone: .running, size: 13)
            } else {
                Text(When.ago(task.updatedAt)).font(.caption.monospacedDigit()).foregroundStyle(Pc.ink3)
            }
        }
        .padding(.horizontal, 14)
        .frame(minHeight: showWhere ? 54 : 44)
        .background(selected ? Pc.paper : Color.clear, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
        .contentShape(Rectangle())
    }
}

// MARK: - Sidebar

/// Behind the page on the stone ground: her name, 新会话, recent
/// conversations and projects, and at the foot the desktop she works on and
/// 设置.
private struct Sidebar: View {
    @Environment(AppModel.self) private var model
    var current: OpenConversation?
    var isNew: Bool
    var isOpen: Bool
    var open: (String, String) -> Void
    var startNew: (String?) -> Void
    var settings: () -> Void
    var addDesktop: () -> Void
    @State private var expanded: Set<String> = []
    @State private var allRecent = false
    @State private var query = ""
    @FocusState private var searching: Bool
    @State private var creating = false
    @State private var renaming: Workspace?
    @State private var removing: Workspace?

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 6) {
                IndexMark(phase: model.online ? .idle : .stopped, size: 32).padding(.leading, -6)
                Text(model.agentName).font(.system(size: 22, weight: .semibold, design: .serif)).foregroundStyle(Pc.ink)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 20)
            .frame(height: 52)
            SearchField(text: $query, focused: $searching)
                .padding(.horizontal, 16)
                .padding(.top, 4)
            SidebarRow(icon: "square.and.pencil", title: "新会话", selected: isNew) { startNew(nil) }
                .padding(.horizontal, 10)
                .padding(.top, 8)
                .accessibilityIdentifier("drawer-new")
            ScrollView {
                VStack(alignment: .leading, spacing: 2) {
                    if query.trimmingCharacters(in: .whitespaces).isEmpty {
                        recent
                        projects
                    } else {
                        results
                    }
                }
                .padding(.horizontal, 10)
                .padding(.bottom, 16)
            }
            .scrollIndicators(.hidden)
            .scrollDismissesKeyboard(.immediately)
            footer
        }
        .background(Pc.ground.ignoresSafeArea())
        .sheet(isPresented: $creating) {
            // A new project opens on a new conversation in it.
            NewProjectSheet { w in startNew(w.id) }
        }
        .projectEditing(renaming: $renaming)
        .onChange(of: isOpen) { _, now in
            guard now else {
                searching = false
                query = ""
                return
            }
            // Open the project of the conversation on screen and those
            // that wait on you.
            if let ws = current?.workspace, ws != model.scratchID { expanded.insert(ws) }
            // Without conversations in the default folder the projects are
            // all there is: open the busiest few.
            if model.scratchID.map({ model.tasks(in: $0).isEmpty }) ?? true {
                for w in model.projects.filter({ !model.tasks(in: $0.id).isEmpty }).prefix(3) { expanded.insert(w.id) }
            }
            for w in model.projects where model.tasks(in: w.id).contains(where: { model.waiting($0.id) }) {
                expanded.insert(w.id)
            }
        }
    }

    private var footer: some View {
        HStack(spacing: 10) {
            DeskMenu(addDesktop: addDesktop) {
                HStack(spacing: 10) {
                    Image(systemName: "desktopcomputer")
                        .font(.system(size: 15))
                        .foregroundStyle(Pc.ink2)
                        .frame(width: 38, height: 38)
                        .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
                    VStack(alignment: .leading, spacing: 2) {
                        Text(model.active?.deviceName ?? "电脑").font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                        HStack(spacing: 5) {
                            LinkDot()
                            Text(linkLine).font(.caption).foregroundStyle(Pc.ink3).lineLimit(1)
                        }
                    }
                    Spacer(minLength: 0)
                    Image(systemName: "chevron.up.chevron.down").font(.caption2.weight(.semibold)).foregroundStyle(Pc.ink3)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            Button(action: settings) {
                Image(systemName: "gearshape")
                    .font(.system(size: 17))
                    .foregroundStyle(Pc.ink)
                    .frame(width: 40, height: 40)
                    .background(Pc.btn, in: Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("设置")
            .accessibilityIdentifier("drawer-settings")
        }
        .padding(.horizontal, 16)
        .padding(.top, 10)
        .padding(.bottom, 6)
        .overlay(alignment: .top) {
            Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale).padding(.horizontal, 16)
        }
    }

    private var linkLine: String {
        var parts: [String] = []
        switch model.link {
        case .online(let t): parts.append(t.label)
        case .connecting: parts.append("连接中…")
        case .offline, .idle: parts.append("未连接")
        }
        if model.readOnly { parts.append("只读") }
        if !model.runtimes.isEmpty { parts.append("\(model.runtimes.count) 个在运行") }
        return parts.joined(separator: " · ")
    }

    /// Conversations in the default folder, under 今天 / 昨天 / 前 7 天 / 更早.
    @ViewBuilder
    private var recent: some View {
        let tasks = model.scratchID.map { model.tasks(in: $0) } ?? []
        if let ws = model.scratchID, !tasks.isEmpty {
            let shown = allRecent ? tasks : Array(tasks.prefix(8))
            let groups = Dictionary(grouping: shown) { t in model.isRunning(t.id) ? When.Bucket.today : When.bucket(t.updatedAt) }
            ForEach(When.Bucket.allCases.filter { groups[$0] != nil }, id: \.self) { b in
                SidebarSection(title: b.title)
                ForEach(groups[b]!) { t in
                    Button { open(ws, t.id) } label: {
                        ConversationRow(workspace: ws, task: t, selected: current?.session == t.id)
                    }
                    .buttonStyle(SidebarPress())
                }
            }
            if tasks.count > 8 {
                Button(allRecent ? "收起" : "显示更多（\(tasks.count - 8)）") {
                    withAnimation(.snappy(duration: 0.22)) { allRecent.toggle() }
                }
                .font(.caption.weight(.medium))
                .foregroundStyle(Pc.ink3)
                .padding(.leading, 14)
                .frame(height: 32)
            }
        }
    }

    /// Conversations anywhere whose title holds the query.
    @ViewBuilder
    private var results: some View {
        let q = query.trimmingCharacters(in: .whitespaces)
        let found = model.recentConversations(limit: .max).filter {
            $0.task.title.localizedCaseInsensitiveContains(q) || model.place($0.workspace).localizedCaseInsensitiveContains(q)
        }
        SidebarSection(title: found.isEmpty ? "搜索" : "找到 \(found.count) 个会话")
        if found.isEmpty {
            VStack(spacing: 8) {
                Image(systemName: "magnifyingglass").font(.system(size: 22)).foregroundStyle(Pc.ink3)
                Text("没有标题或项目含「\(q)」的会话").font(.footnote).foregroundStyle(Pc.ink3)
                    .multilineTextAlignment(.center)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, 28)
        }
        ForEach(found, id: \.task.id) { c in
            Button {
                searching = false
                open(c.workspace, c.task.id)
            } label: {
                ConversationRow(workspace: c.workspace, task: c.task, showWhere: true, selected: current?.session == c.task.id)
            }
            .buttonStyle(SidebarPress())
        }
    }

    @ViewBuilder
    private var projects: some View {
        if !model.projects.isEmpty || !model.readOnly {
            HStack(spacing: 0) {
                SidebarSection(title: "项目")
                Spacer(minLength: 0)
                if !model.readOnly {
                    Button { creating = true } label: {
                        Image(systemName: "plus")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(Pc.ink2)
                            .frame(width: 36, height: 30)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .padding(.top, 14)
                    .padding(.trailing, 2)
                    .disabled(!model.online)
                    .accessibilityLabel("新建项目")
                    .accessibilityIdentifier("drawer-new-project")
                }
            }
            if model.projects.isEmpty {
                SidebarRow(icon: "folder.badge.plus", title: "新建项目", tint: Pc.ink2) { creating = true }
                    .disabled(!model.online)
            }
            ForEach(model.projects) { w in
                let tasks = model.tasks(in: w.id)
                let waiting = tasks.filter { model.waiting($0.id) }.count
                let isOpen = expanded.contains(w.id)
                Button {
                    withAnimation(.snappy(duration: 0.22)) {
                        if isOpen { expanded.remove(w.id) } else { expanded.insert(w.id) }
                    }
                } label: {
                    HStack(spacing: 10) {
                        WorkspaceAvatar(name: w.name, size: 26, surface: Pc.paper)
                        Text(w.name).font(.subheadline.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                        Spacer(minLength: 4)
                        if waiting > 0 { StatusChip(text: "\(waiting) 待处理", tone: .waiting) }
                        Image(systemName: "chevron.right")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(Pc.ink3)
                            .rotationEffect(.degrees(isOpen ? 90 : 0))
                    }
                    .padding(.horizontal, 10)
                    .frame(minHeight: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(SidebarPress())
                .accessibilityLabel(w.name)
                .contextMenu {
                    Button("在这里新会话", systemImage: "square.and.pencil") { startNew(w.id) }
                    if !model.readOnly, model.online {
                        Button("改名…", systemImage: "pencil") { renaming = w }
                        Button("移除项目…", systemImage: "trash", role: .destructive) { removing = w }
                    }
                } preview: {
                    ProjectPreview(workspace: w, conversations: tasks.count)
                }
                .projectRemoval(w, removing: $removing)
                if isOpen {
                    VStack(alignment: .leading, spacing: 2) {
                        ForEach(tasks.prefix(10)) { t in
                            Button { open(w.id, t.id) } label: {
                                ConversationRow(workspace: w.id, task: t, selected: current?.session == t.id)
                            }
                            .buttonStyle(SidebarPress())
                        }
                        SidebarRow(icon: "plus", title: "在这里新会话", tint: Pc.ink2) { startNew(w.id) }
                    }
                    .padding(.leading, 22)
                }
            }
        }
    }
}

/// A project as its context menu shows it: name, folder and conversations.
/// 长按项目时的预览。预览画在独立的视图树里，拿不到 AppModel 环境，所需数据都由调用方传入。
private struct ProjectPreview: View {
    var workspace: Workspace
    var conversations: Int

    var body: some View {
        HStack(spacing: 12) {
            WorkspaceAvatar(name: workspace.name, size: 40)
            VStack(alignment: .leading, spacing: 3) {
                Text(workspace.name).font(.headline).foregroundStyle(Pc.ink)
                Text(workspace.dir).font(.pcMonoSmall).foregroundStyle(Pc.ink2).lineLimit(2)
                Text("\(conversations) 个会话").font(.caption).foregroundStyle(Pc.ink3)
            }
        }
        .padding(16)
        .frame(width: 300, alignment: .leading)
        .background(Pc.paper)
    }
}

private struct SearchField: View {
    @Binding var text: String
    var focused: FocusState<Bool>.Binding

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").font(.system(size: 14, weight: .medium)).foregroundStyle(Pc.ink3)
            TextField("搜索会话", text: $text)
                .font(.subheadline)
                .foregroundStyle(Pc.ink)
                .focused(focused)
                .submitLabel(.search)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
            if !text.isEmpty {
                Button {
                    text = ""
                } label: {
                    Image(systemName: "xmark.circle.fill").font(.system(size: 15)).foregroundStyle(Pc.ink3)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("清除搜索")
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 38)
        .background(Pc.btn, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
        .contentShape(Rectangle())
        .onTapGesture { focused.wrappedValue = true }
        .accessibilityIdentifier("drawer-search")
    }
}

private struct SidebarSection: View {
    var title: String

    var body: some View {
        Text(title)
            .font(.footnote.weight(.semibold))
            .foregroundStyle(Pc.ink3)
            .padding(.horizontal, 14)
            .padding(.top, 18)
            .padding(.bottom, 4)
    }
}

private struct SidebarRow: View {
    var icon: String
    var title: String
    var tint: Color = Pc.ink
    var selected = false
    var action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                Image(systemName: icon).font(.system(size: 15, weight: .medium)).frame(width: 22)
                Text(title).font(.subheadline.weight(.medium))
                Spacer(minLength: 4)
            }
            .foregroundStyle(tint)
            .padding(.horizontal, 12)
            .frame(minHeight: 44)
            .background(selected ? Pc.paper : Color.clear, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
            .contentShape(Rectangle())
        }
        .buttonStyle(SidebarPress())
    }
}

/// A row on the stone ground: 淡墨 while pressed.
private struct SidebarPress: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .contentShape(Rectangle())
            .background(configuration.isPressed ? Pc.btn : Color.clear, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
    }
}

func dismissKeyboard() {
    UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
}
