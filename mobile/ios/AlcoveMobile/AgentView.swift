import AlcoveKit
import SwiftUI

/// 消息: the agents on the desktop like chats, each with its latest
/// conversation, and at the foot a composer that writes to Index where the
/// desktop has her conversation, else starts a task on the built-in
/// executor. Nothing to set up first: how a task runs waits behind the
/// composer's options button and the conversation's header.
struct ChatTab: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @State private var recent = false
    @State private var query = ""
    @State private var draft = ""
    @FocusState private var focused: Bool

    var body: some View {
        @Bindable var nav = nav
        NavigationStack(path: $nav.chat) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    LinkStatus { nav.push(.pair) }
                    if query.trimmingCharacters(in: .whitespaces).isEmpty {
                        if model.waitingCount > 0 {
                            WaitingLine(count: model.waitingCount) { nav.showWaiting() }
                                .padding(.top, 8)
                                .padding(.bottom, 4)
                        }
                        ConversationFilter(recent: $recent)
                            .padding(.vertical, 8)
                        if recent { results } else { threads }
                    } else {
                        results
                    }
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 12)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(Pc.paper.ignoresSafeArea())
            .navigationTitle("消息")
            .navigationBarTitleDisplayMode(.large)
            .searchable(text: $query, prompt: "搜索会话、项目或助手")
            .toolbar {
                ToolbarItem(placement: .topBarLeading) { MeButton() }
                if let target = model.desktopTarget {
                    ToolbarItem(placement: .topBarTrailing) {
                        DesktopButton(target: target, preview: false) {
                            nav.remoteDesktop = DesktopPresentation(controller: RemoteDesktopController(target: target))
                        }
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button { nav.startNew(in: nav.target.workspace, kind: nav.target.kind) } label: {
                        Text("新会话").font(.subheadline.weight(.semibold))
                    }
                    .disabled(!model.canCompose)
                    .tint(Pc.accent)
                    .accessibilityLabel("新会话")
                    .accessibilityIdentifier("new-task")
                }
            }
            .safeAreaInset(edge: .bottom) {
                // To Index where the desktop has her conversation; else a
                // new task on the built-in executor (ComposerTarget).
                if model.composerTarget.isButler {
                    Composer(mode: .butler, draft: $draft, focused: $focused) { _, sid in
                        if sid == butlerBotID { nav.push(.butler) }
                    }
                } else {
                    Composer(mode: .new($nav.target), draft: $draft, focused: $focused) { ws, sid in nav.open(ws, sid) }
                }
            }
            .navigationDestination(for: Route.self) { RouteDestination(route: $0, path: $nav.chat) }
        }
        .onChange(of: nav.chat) { dismissKeyboard() }
    }

    /// One row per agent (Index where the desktop offers her conversation,
    /// then the built-in executor), followed by synced desktop bots.
    @ViewBuilder
    private var threads: some View {
        let agents = model.agentContacts
        let bots = model.listedBots
        LazyVStack(spacing: 0) {
            ForEach(Array(agents.enumerated()), id: \.element.id) { i, a in
                AgentThreadRow(agent: a)
                if i < agents.count - 1 { RowDivider() }
            }
        }
        .padding(.top, 6)
        // Group chats sit in the same list as the bots, as on the desktop;
        // a desktop from before them lists none.
        let rooms = model.rooms
        if !bots.isEmpty || !rooms.isEmpty {
            ListSection(title: "助手", count: bots.count + rooms.count, tone: .quiet)
                .padding(.top, 14)
            LazyVStack(spacing: 0) {
                ForEach(Array(bots.enumerated()), id: \.element.id) { i, b in
                    BotThreadRow(bot: b)
                    if i < bots.count - 1 || !rooms.isEmpty { RowDivider() }
                }
                ForEach(Array(rooms.enumerated()), id: \.element.id) { i, r in
                    RoomThreadRow(room: r)
                    if i < rooms.count - 1 { RowDivider() }
                }
            }
        }
    }

    /// Conversations and bots whose title, name, or place holds the query.
    @ViewBuilder
    private var results: some View {
        let q = query.trimmingCharacters(in: .whitespaces)
        let foundBots = q.isEmpty ? [] : model.listedBots.filter {
            $0.name.localizedCaseInsensitiveContains(q) || ($0.signature ?? "").localizedCaseInsensitiveContains(q)
        }
        let foundRooms = q.isEmpty ? [] : model.rooms.filter {
            $0.name.localizedCaseInsensitiveContains(q) || ($0.goal ?? "").localizedCaseInsensitiveContains(q)
        }
        let all = model.recentConversations(limit: .max)
        let found = q.isEmpty ? all : all.filter {
            $0.task.title.localizedCaseInsensitiveContains(q) || model.place($0.workspace).localizedCaseInsensitiveContains(q)
                || model.agentTitle($0.workspace, $0.task).localizedCaseInsensitiveContains(q)
        }
        if q.isEmpty && found.isEmpty {
            EmptyState(symbol: "bubble.left.and.bubble.right", title: "还没有会话",
                       text: model.readOnly ? "电脑上的会话会同步到这里。" : "在下方输入任务，或点右上角「新会话」。") {}
                .frame(maxWidth: .infinity)
                .padding(.top, 40)
        } else if found.isEmpty && foundBots.isEmpty && foundRooms.isEmpty {
            VStack(spacing: 8) {
                Image(systemName: "magnifyingglass").scaledFont(24, relativeTo: .title2).foregroundStyle(Pc.ink3).accessibilityHidden(true)
                Text("没有含「\(q)」的会话或助手").font(.footnote).foregroundStyle(Pc.ink3)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, 48)
        } else {
            if !foundBots.isEmpty || !foundRooms.isEmpty {
                ListSection(title: "助手", count: foundBots.count + foundRooms.count, tone: .quiet)
                LazyVStack(spacing: 0) {
                    ForEach(Array(foundBots.enumerated()), id: \.element.id) { i, b in
                        BotThreadRow(bot: b)
                        if i < foundBots.count - 1 || !foundRooms.isEmpty { RowDivider() }
                    }
                    ForEach(Array(foundRooms.enumerated()), id: \.element.id) { i, r in
                        RoomThreadRow(room: r)
                        if i < foundRooms.count - 1 { RowDivider() }
                    }
                }
            }
            if !found.isEmpty {
                ListSection(title: "会话", count: found.count, tone: .quiet)
                LazyVStack(spacing: 0) {
                    ForEach(found, id: \.task.id) { c in
                        Button { nav.open(c.workspace, c.task.id) } label: { ChatRow(workspace: c.workspace, task: c.task) }
                            .buttonStyle(RowPress())
                    }
                }
            }
        }
    }
}

/// An agent as a chat: its picture, name, its latest conversation, and
/// when that moved or that it waits on you. A tap opens that conversation
/// (a new one when there is none); long-pressed, a new one or the others.
private struct AgentThreadRow: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var agent: AgentContact

    var body: some View {
        // The butler's row is her own conversation: its last line and
        // time. A task of the built-in executor's is never shown here (that
        // is the executor's own row, whatever key the two share).
        if agent.butler == true { butlerRow } else { executorRow }
    }

    private var butlerRow: some View {
        let last = model.butlerLastMessage
        let requests = model.butlerRequests
        let waiting = requests.approvals.count + requests.questions.count
        return Button { nav.push(.butler) } label: {
            HStack(spacing: 12) {
                AgentAvatar(agent: agent, size: 50)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(agent.title).font(.body.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                        Spacer(minLength: 4)
                        if let ts = last?.ts {
                            Text(When.ago(ts)).font(.caption.monospacedDigit()).foregroundStyle(Pc.ink3)
                        }
                    }
                    HStack(spacing: 6) {
                        Text(model.butlerLine(last)).font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                        Spacer(minLength: 4)
                        if waiting > 0 {
                            StatusChip(text: String(localized: "\(waiting) 待处理"), tone: .waiting)
                        }
                    }
                }
            }
            .padding(.vertical, 11)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPress())
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("agent-butler")
    }

    private var executorRow: some View {
        let convs = model.conversations(by: agent.kind)
        let latest = convs.first
        let running = convs.filter { model.isRunning($0.task.id) }.count
        let waiting = convs.filter { model.waiting($0.task.id) }.count
        return Button {
            if let latest { nav.open(latest.workspace, latest.task.id) } else { startNew() }
        } label: {
            HStack(spacing: 12) {
                AgentAvatar(agent: agent, size: 50)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(agent.title).font(.body.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                        Spacer(minLength: 4)
                        if let latest {
                            Text(model.isRunning(latest.task.id) ? String(localized: "进行中") : When.ago(latest.task.updatedAt))
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(model.isRunning(latest.task.id) ? Pc.accent : Pc.ink3)
                        }
                    }
                    HStack(spacing: 6) {
                        Text(preview(latest)).font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                        Spacer(minLength: 4)
                        if waiting > 0 {
                            StatusChip(text: String(localized: "\(waiting) 待处理"), tone: .waiting)
                        } else if running > 1 {
                            StatusChip(text: String(localized: "\(running) 个进行中"), tone: .running)
                        } else if running == 1 {
                            StatusMark(tone: .running, size: 12)
                        }
                    }
                }
            }
            .padding(.vertical, 11)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPress())
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("agent-\(agent.kind)")
        .contextMenu {
            if !convs.isEmpty {
                Button("全部会话（\(convs.count)）", systemImage: "clock.arrow.circlepath") { nav.push(.agent(agent.kind)) }
            }
        }
    }

    private var canStart: Bool { agent.runtime != nil && model.canCompose }

    private func startNew() {
        guard canStart else { nav.push(.agent(agent.kind)); return }
        nav.startNew(in: nil, kind: model.newKind(for: agent.kind))
    }

    private func preview(_ c: (workspace: String, task: TaskMeta)?) -> String {
        guard let c else {
            switch agent.kind {
            case Permission.indexKind: return String(localized: "在电脑上替你做事")
            case "shell": return String(localized: "电脑终端里的会话")
            default: return String(localized: "还没有会话，点开开始")
            }
        }
        let title = c.task.title.isEmpty ? String(localized: "新会话") : c.task.title
        return c.workspace == model.scratchID ? title : "\(model.place(c.workspace)) · \(title)"
    }
}

/// Who a page talks with, as its header shows: the agent's mark and name
/// in a pill, where it runs under them.
private struct ChatHeader: View {
    var agent: AgentContact
    var place: String
    var phase: IndexMark.Phase = .idle

    var body: some View {
        VStack(spacing: 1) {
            HStack(spacing: 5) {
                AgentAvatar(agent: agent, size: 20)
                Text(agent.title).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                Image(systemName: "chevron.down").scaledFont(9, weight: .bold, relativeTo: .subheadline).foregroundStyle(Pc.ink3).accessibilityHidden(true)
            }
            HStack(spacing: 4) {
                if phase == .working { StatusMark(tone: .running, size: 9) }
                if phase == .waiting { StatusMark(tone: .waiting, size: 9) }
                Text(place).font(.caption2).foregroundStyle(Pc.ink3).lineLimit(1)
            }
        }
        .frame(maxWidth: 230)
    }
}

/// One conversation: the agent on top, which opens the conversation's own
/// page (mode, model, changes, terminal, the agent's other conversations),
/// a new conversation with the same agent beside it.
struct ConversationPage: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var conversation: OpenConversation
    @Binding var path: [Route]
    @State private var showTerminal = UserDefaults.standard.string(forKey: PhoneSetting.sessionView) == SessionView.terminal.rawValue
    @State private var info = false

    var body: some View {
        @Bindable var nav = nav
        let c = conversation
        ConversationScreen(conversation: c, showTerminal: $showTerminal, answering: $nav.answering) { path.append(.pair) }
            .id(c)
            .modifier(ConversationDesktop())
            .background(Pc.paper.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar(.hidden, for: .tabBar)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    Button { info = true } label: {
                        ChatHeader(agent: agent, place: subtitle, phase: phase)
                            .accessibilityElement(children: .combine)
                    }
                    .buttonStyle(.plain)
                    .accessibilityHint("会话信息")
                    .accessibilityIdentifier("conversation-header")
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("会话设置与改动", systemImage: "slider.horizontal.3") { info = true }
                        .accessibilityIdentifier("conversation-options")
                }
                if canToggleTerminal {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button { showTerminal.toggle() } label: {
                            Image(systemName: showTerminal ? "bubble.left.and.bubble.right" : "terminal")
                                .font(.system(size: 15, weight: .medium))
                        }
                        .tint(Pc.ink)
                        .accessibilityLabel(showTerminal ? "切到对话视图" : "切到终端画面")
                        .accessibilityIdentifier("terminal-view-toggle")
                    }
                }
            }
            .sheet(isPresented: $info) {
                ConversationInfoSheet(conversation: c, showTerminal: $showTerminal, canToggleTerminal: canToggleTerminal) {
                    // The changes are a page of this stack, not a sheet
                    // stacked on the info sheet.
                    path.append(.review(c))
                }
                .environment(nav)
            }
    }

    /// The title and where it runs; a title that only repeats the agent's
    /// name (a terminal's) is left out.
    private var subtitle: String {
        let place = model.place(conversation.workspace)
        return title == agent.title ? place : "\(title) · \(place)"
    }

    private var agent: AgentContact {
        let c = conversation
        guard let t = model.task(c.workspace, c.session) else { return model.contact(for: Permission.indexKind) }
        return model.contact(for: model.agentKey(c.workspace, t))
    }

    private var phase: IndexMark.Phase {
        if !model.online { return .stopped }
        if model.waiting(conversation.session) { return .waiting }
        return model.isRunning(conversation.session) ? .working : .idle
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
        return String(localized: "新会话")
    }
}

/// A conversation not yet begun with an agent, in a place: who it is, and
/// the composer. Sent, the conversation takes this page's place.
struct NewChatPage: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @State private var target: NewTarget
    @State private var draft = ""
    @FocusState private var focused: Bool

    init(kind: String, workspace: String?) {
        _target = State(initialValue: NewTarget(workspace: workspace, kind: kind))
    }

    var body: some View {
        let agent = contact
        VStack(spacing: 12) {
            Spacer()
            AgentAvatar(agent: agent, size: 72)
            Text("和 \(agent.title) 开始新会话").font(.pcTitle).foregroundStyle(Pc.ink).multilineTextAlignment(.center)
            Text("在「\(model.place(target.workspace ?? model.scratchID ?? ""))」里做").font(.subheadline).foregroundStyle(Pc.ink3)
            Spacer()
            Spacer()
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 24)
        .contentShape(Rectangle())
        .onTapGesture { focused = false }
        .background(Pc.paper.ignoresSafeArea())
        .navigationBarTitleDisplayMode(.inline)
        .toolbar(.hidden, for: .tabBar)
        .toolbar {
            ToolbarItem(placement: .principal) {
                ChatHeader(agent: agent, place: model.place(target.workspace ?? model.scratchID ?? ""))
            }
        }
        .safeAreaInset(edge: .bottom) {
            Composer(mode: .new($target), draft: $draft, focused: $focused) { ws, sid in nav.open(ws, sid) }
        }
        .onAppear { focused = true }
    }

    private var contact: AgentContact {
        // A new conversation is a task on an executor: the built-in
        // executor's own row, never the butler (hers is her conversation).
        let k = target.kind
        if model.runsOnIndex(k) { return .executor(ready: model.providers.contains { $0.kind == Permission.indexKind }) }
        return model.contact(for: AppModel.agentKey(kind: k))
    }
}

/// 我: the phone, the desktops it is paired with (switch or add one), the
/// runtimes running there, and 设置 — kept off the pages you work on.
struct MeSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @Environment(\.dismiss) private var dismiss
    @State private var path: [Route] = []

    var body: some View {
        NavigationStack(path: $path) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    VStack(spacing: 6) {
                        Image(systemName: "iphone")
                            .font(.system(size: 30, weight: .light))
                            .foregroundStyle(Pc.ink2)
                            .frame(width: 72, height: 72)
                            .background(Pc.well, in: Circle())
                            .accessibilityHidden(true)
                        Text(model.phoneName).font(.pcTitle).foregroundStyle(Pc.ink)
                        HStack(spacing: 5) {
                            LinkDot()
                            Text(linkLine).font(.subheadline).foregroundStyle(Pc.ink3)
                        }
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.bottom, 8)

                    ComputerTools()
                    ListSection(title: "电脑")
                    ForEach(model.desktops) { d in
                        Button { model.select(d.id) } label: {
                            ContactRow(title: d.deviceName, subtitle: d.id == model.activeID ? "正在使用" : "点一下切换") {
                                Image(systemName: "desktopcomputer")
                                    .font(.system(size: 17))
                                    .foregroundStyle(Pc.ink2)
                                    .frame(width: 42, height: 42)
                                    .background(Pc.well, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                                    .accessibilityHidden(true)
                            } trailing: {
                                if d.id == model.activeID {
                                    Image(systemName: "checkmark").font(.body.weight(.semibold)).foregroundStyle(Pc.accent)
                                }
                            }
                        }
                        .buttonStyle(RowPress())
                        RowDivider(inset: 54)
                    }
                    Button { path.append(.pair) } label: {
                        ContactRow(title: "添加电脑", subtitle: "在电脑的设置 › 设备里生成配对码") {
                            Image(systemName: "plus")
                                .font(.system(size: 17, weight: .medium))
                                .foregroundStyle(Pc.accent)
                                .frame(width: 42, height: 42)
                                .background(Pc.well, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                                .accessibilityHidden(true)
                        }
                    }
                    .buttonStyle(RowPress())
                    .accessibilityIdentifier("me-add-desktop")

                    if !model.runtimes.isEmpty {
                        ListSection(title: "正在运行", count: model.runtimes.count, tone: .running)
                        VStack(spacing: 8) {
                            ForEach(model.runtimes) { RuntimeRow(runtime: $0) }
                        }
                    }

                    ListSection(title: "更多")
                    if let target = model.desktopTarget {
                        Button {
                            dismiss()
                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.2) {
                                guard model.desktopTarget?.publicKey == target.publicKey else { return }
                                nav.remoteDesktop = DesktopPresentation(controller: RemoteDesktopController(target: target))
                            }
                        } label: {
                            ContactRow(title: "远程桌面", subtitle: String(localized: "直连优先，支持专用高速中继")) {
                                Image(systemName: "macwindow.on.rectangle")
                                    .font(.system(size: 17))
                                    .foregroundStyle(Pc.accent)
                                    .frame(width: 42, height: 42)
                                    .background(Pc.well, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                                    .accessibilityHidden(true)
                            }
                        }
                        .buttonStyle(RowPress())
                        .accessibilityIdentifier("me-remote-desktop")
                        RowDivider(inset: 54)
                    }
                    Button { path.append(.settings) } label: {
                        ContactRow(title: "设置", subtitle: "外观、聊天、通知、语音、电脑和项目") {
                            Image(systemName: "gearshape")
                                .font(.system(size: 17))
                                .foregroundStyle(Pc.ink2)
                                .frame(width: 42, height: 42)
                                .background(Pc.well, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                                .accessibilityHidden(true)
                        }
                    }
                    .buttonStyle(RowPress())
                    .accessibilityIdentifier("me-settings")
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 24)
            }
            .background(Pc.paper.ignoresSafeArea())
            .navigationTitle("我")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }.accessibilityIdentifier("me-done")
                }
            }
            .navigationDestination(for: Route.self) { r in
                switch r {
                case .settings: SettingsView(path: $path)
                case .settingsPage(let page): SettingsPageView(page: page, path: $path)
                default: PairView()
                }
            }
        }
        .onChange(of: model.activeID) { dismiss() }
    }

    private var linkLine: String {
        var parts = [model.active?.deviceName ?? String(localized: "this.computer", defaultValue: "电脑")]
        switch model.link {
        case .online(let t): parts.append(NSLocalizedString(t.label, comment: ""))
        case .connecting: parts.append(String(localized: "连接中…"))
        case .offline, .idle: parts.append(String(localized: "未连接"))
        }
        if model.readOnly { parts.append(String(localized: "只读")) }
        return parts.joined(separator: " · ")
    }
}

/// What waits on you, as one line that leads to 待办.
private struct WaitingLine: View {
    var count: Int
    var action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                Image(systemName: "tray.full.fill")
                    .foregroundStyle(Pc.wait)
                    .dynamicTypeSize(...DynamicTypeSize.xLarge)
                    .frame(width: 34, height: 34)
                    .background(Pc.wait.opacity(0.13), in: Circle())
                    .accessibilityHidden(true)
                Text("\(count) 件事等你处理").font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
                Spacer(minLength: 4)
                Text("去待办").font(.footnote.weight(.semibold)).foregroundStyle(Pc.wait)
                Image(systemName: "chevron.right").font(.caption2.weight(.semibold)).foregroundStyle(Pc.ink3).accessibilityHidden(true)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 12)
            .background(Pc.wait.opacity(0.075), in: RoundedRectangle(cornerRadius: Pc.rPaper))
            .overlay(RoundedRectangle(cornerRadius: Pc.rPaper).strokeBorder(Pc.wait.opacity(0.18)))
        }
        .buttonStyle(CardPress())
        .accessibilityIdentifier("waiting-line")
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

/// A card that sinks a little while pressed.
struct CardPress: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.97 : 1)
            .opacity(configuration.isPressed ? 0.85 : 1)
            .animation(.easeOut(duration: 0.12), value: configuration.isPressed)
    }
}

// MARK: - Synced Desktop Bots

/// A synced desktop bot's avatar: agent logo for local-agent bots, else
/// the desktop stone face when set, or a stable generated portrait.
struct BotAvatar: View {
    var bot: BotSummary
    var size: CGFloat = 50

    private var localAgentKind: String? {
        if let avatar = bot.avatar, avatar.hasPrefix("agent:") {
            let kind = String(avatar.dropFirst("agent:".count))
            return kind.isEmpty ? nil : kind
        }
        if bot.source == "local-agent", (bot.avatar ?? "").isEmpty {
            return bot.id
        }
        return nil
    }

    var body: some View {
        Group {
            if let kind = localAgentKind {
                AgentAvatar(agent: AgentContact(kind: kind, title: bot.name, runtime: nil), size: size)
            } else if (bot.avatar ?? "").isEmpty {
                AssistantPortrait(id: bot.id, status: bot.status, size: size)
            } else {
                StoneFaceView(face: StoneFace.resolve(avatar: bot.avatar, id: bot.id), size: size)
            }
        }
        .accessibilityHidden(true)
    }
}

/// One row for a synced desktop bot in 消息.
private struct BotThreadRow: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var bot: BotSummary

    var body: some View {
        let last = model.botMessages[bot.id]?.last
        let preview: String = {
            if let t = last?.text?.trimmingCharacters(in: .whitespacesAndNewlines), !t.isEmpty { return t }
            if let sig = bot.signature, !sig.isEmpty { return sig }
            return String(localized: "电脑上的助手")
        }()
        Button { nav.push(.bot(bot.id)) } label: {
            HStack(spacing: 12) {
                BotAvatar(bot: bot, size: 50)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(bot.name).font(.body.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                        Spacer(minLength: 4)
                        if let ts = last?.ts {
                            Text(When.ago(ts)).font(.caption.monospacedDigit()).foregroundStyle(Pc.ink3)
                        }
                    }
                    HStack(spacing: 6) {
                        Text(preview).font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                        Spacer(minLength: 4)
                        if bot.status == "busy" {
                            StatusChip(text: bot.busy.map { String(localized: "\($0) 进行中") } ?? String(localized: "忙碌"), tone: .running)
                        } else if bot.status == "disabled" {
                            StatusChip(text: "已停用", tone: .quiet)
                        }
                    }
                }
            }
            .padding(.vertical, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPress())
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("bot-row-\(bot.id)")
    }
}

/// Conversation view for a synced desktop bot.
struct BotChatPage: View {
    @Environment(AppModel.self) private var model
    var botID: String
    @State private var draft = ""
    @State private var sending = false
    @State private var opened = false
    @FocusState private var focused: Bool
    private var style = ChatStyle()

    init(botID: String) { self.botID = botID }

    @Environment(Navigator.self) private var nav

    private func send() {
        let original = draft
        guard !original.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        submit {
            if await model.sendToBot(botID, text: original), draft == original { draft = "" }
        }
    }

    private func submit(_ action: @escaping @MainActor () async -> Void) {
        guard !sending, !model.readOnly, model.online, model.bot(id: botID)?.status != "disabled" else { return }
        sending = true
        Task {
            defer { sending = false }
            await action()
        }
    }

    /// Index's own conversation: shown as hers, with her requests.
    private var isButler: Bool { botID == butlerBotID }
    private var title: String {
        if isButler { return model.agentName }
        return model.bot(id: botID)?.name ?? botID
    }

    var body: some View {
        let bot = model.bot(id: botID)
        let messages = model.botMessages[botID] ?? []
        let loading = model.botLoading.contains(botID)
        let disabled = model.readOnly || !model.online || bot?.status == "disabled"

        let related = model.recentConversations(limit: .max, botID: botID)
        let lastReply = messages.lastIndex { $0.from == "me" } ?? -1
        // The butler's approvals and questions wait in her own sessions,
        // which the desktop names; a bot's wait in the tasks it was given.
        let approvals = isButler ? model.butlerRequests.approvals : model.approvals.filter { a in
            related.contains { $0.workspace == a.workspaceId && $0.task.id == a.request.sessionId }
        }
        let questions = isButler ? model.butlerRequests.questions : model.questions.filter { q in
            related.contains { $0.workspace == q.workspaceId && $0.task.id == q.request.sessionId }
        }
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 12) {
                    if let sig = bot?.signature, !sig.isEmpty {
                        Text(sig)
                            .font(.footnote)
                            .foregroundStyle(Pc.ink3)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .padding(.top, 8)
                    }
                    if loading && messages.isEmpty {
                        ProgressView()
                            .frame(maxWidth: .infinity)
                            .padding(.top, 36)
                    } else if messages.isEmpty {
                        Text("还没有对话，发一条消息开始吧")
                            .font(.footnote)
                            .foregroundStyle(Pc.ink3)
                            .frame(maxWidth: .infinity)
                            .padding(.top, 36)
                    } else {
                        ForEach(Array(messages.enumerated()), id: \.element.id) { index, msg in
                            BotMessageBubble(message: msg, answered: index < lastReply, disabled: disabled || sending) { option in
                                submit { _ = await model.sendToBot(botID, text: option) }
                            } action: { id in
                                submit { await model.performBotAction(botID, messageID: msg.id, action: id) }
                            }
                            .environment(\.visualDraft, disabled ? nil : $draft)
                            .id(msg.id)
                        }
                    }
                    ForEach(approvals) { a in
                        ApprovalCard(approval: a) { nav.open(a.workspaceId, a.request.sessionId) }
                    }
                    ForEach(questions) { q in
                        QuestionCard(question: q) { nav.answering = q }
                    }
                    Color.clear.frame(height: 1).id("bot-bottom")
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(Pc.paper.ignoresSafeArea())
            .refreshable {
                await model.refresh()
                await model.loadBotHistory(botID)
            }
            .onChange(of: messages.last?.id) {
                withAnimation(.snappy) { proxy.scrollTo("bot-bottom", anchor: .bottom) }
            }
            .onAppear {
                guard !opened else { return }
                opened = true
                DispatchQueue.main.async { proxy.scrollTo("bot-bottom", anchor: .bottom) }
            }
        }
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar(.hidden, for: .tabBar)
        .modifier(ConversationDesktop())
        .safeAreaInset(edge: .top, spacing: 0) {
            if isButler {
                HStack(spacing: 6) {
                    AgentAvatar(agent: .butler(model.agentName), size: 20)
                    Text(model.agentName).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
                    Spacer()
                    if !related.isEmpty { Button("全部任务") { nav.push(.agent(Permission.indexKind)) } }
                }
                .font(.subheadline)
                .tint(Pc.accent)
                .padding(.horizontal, 16)
                .frame(minHeight: 44)
                .background(Pc.well)
            } else {
                BotTaskBar(tasks: related)
            }
        }
        .safeAreaInset(edge: .bottom) {
            if !model.readOnly {
                HStack(alignment: .bottom, spacing: 8) {
                    TextField(bot?.status == "disabled" ? String(localized: "这个助手已停用")
                              : isButler ? model.composerTarget.placeholder
                              : String(localized: "给 \(bot?.name ?? String(localized: "助手")) 发消息…"), text: $draft, axis: .vertical)
                        .font(style.body)
                        .lineLimit(1...5)
                        .focused($focused)
                        .sendsOnReturn($draft, focused: focused, send: send)
                        .disabled(disabled)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 10)
                    let empty = draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    Button(action: send) {
                        SendLabel(ready: !empty && !disabled, sending: sending)
                    }
                    .buttonStyle(.plain)
                    .disabled(empty || disabled || sending)
                    .accessibilityLabel("发送")
                }
                .padding(6)
                .modifier(ComposerSurface(focused: focused && !disabled, sending: sending))
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .background(Pc.paper.opacity(0.96))
            }
        }
        .task(id: botID) {
            await model.loadBotHistory(botID)
            await model.refresh()
        }
        .accessibilityIdentifier(isButler ? "butler-page" : "bot-page")
    }
}

private struct BotTaskBar: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    let tasks: [(workspace: String, task: TaskMeta)]

    var body: some View {
        HStack(spacing: 12) {
            if let current = tasks.first(where: { model.waiting($0.task.id) }) ?? tasks.first {
                Button {
                    nav.open(current.workspace, current.task.id)
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "doc.text").accessibilityHidden(true)
                        Text(current.task.title).lineLimit(1).foregroundStyle(Pc.ink)
                        Spacer(minLength: 0)
                        Text(model.waitLabel(current.task.id) ?? String(localized: "打开任务"))
                            .fontWeight(.semibold)
                        Image(systemName: "chevron.right").accessibilityHidden(true)
                    }
                }
                .accessibilityIdentifier("bot-open-task")
                if tasks.count > 1 {
                    Menu {
                        ForEach(tasks, id: \.task.id) { item in
                            Button {
                                nav.open(item.workspace, item.task.id)
                            } label: {
                                Text(item.task.title)
                                Text(model.waitLabel(item.task.id) ?? model.place(item.workspace))
                            }
                        }
                    } label: {
                        Text("全部任务")
                    }
                }
            } else {
                Spacer()
                Button { nav.showWaiting() } label: { Label("待办", systemImage: "tray") }
            }
        }
        .font(.subheadline)
        .tint(Pc.accent)
        .padding(.horizontal, 16)
        .frame(minHeight: 44)
        .background(Pc.well)
    }
}

private struct BotMessageBubble: View {
    let message: BotMessage
    let answered: Bool
    let disabled: Bool
    let choose: (String) -> Void
    let action: (String) -> Void
    private let style = ChatStyle()

    var body: some View {
        let isMe = message.from == "me"
        // The owner's lines name the files sent with them; a bot's show
        // their text (its attachments are its own).
        let text = isMe ? message.shownText : (message.text?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "")
        let card = message.card
        VStack(alignment: isMe ? .trailing : .leading, spacing: 6) {
            if isMe {
                Text(text)
                    .font(style.body)
                    .lineSpacing(style.bubbleLine)
                    .foregroundStyle(Pc.onAccent)
                    .textSelection(.enabled)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 10)
                    .background(Pc.accent, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                    .padding(.leading, 44)
            } else {
                if let title = card?.title, !title.isEmpty {
                    Text(title).font(.headline).foregroundStyle(Pc.ink)
                }
                let content = [card?.body, card?.question, text].compactMap { $0 }.first { !$0.isEmpty }
                if let content {
                    AssistantText(text: content, streaming: false)
                } else if card?.title == nil && card?.options == nil && card?.actions == nil {
                    Text("（卡片消息）").foregroundStyle(Pc.ink3)
                }
                if card?.kind == "choice" {
                    if !answered {
                        ForEach(Array((card?.options ?? []).enumerated()), id: \.offset) { _, option in
                            Button(option) { choose(option) }.buttonStyle(.bordered).disabled(disabled)
                        }
                    }
                } else {
                    ForEach(card?.actions ?? []) { item in
                        Button(item.label) { action(item.id) }
                            .disabled(disabled)
                            .buttonStyle(.bordered)
                            .tint(item.style == "danger" ? Pc.danger : Pc.accent)
                    }
                }
            }
            if let ts = message.ts {
                Text(When.ago(ts)).font(.caption2).foregroundStyle(Pc.ink3)
            }
        }
        .frame(maxWidth: .infinity, alignment: isMe ? .trailing : .leading)
    }
}
