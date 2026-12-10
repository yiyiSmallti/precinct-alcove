import AlcoveKit
import SwiftUI

/// An agent the phone can hand work to, as 通讯录 lists it.
struct AgentContact: Identifiable, Hashable {
    /// The runtime kind; Index's is Permission.indexKind, terminal sessions'
    /// "terminal".
    var kind: String
    var title: String
    var id: String { kind }
}

extension AppModel {
    /// Index, the desktop's other ready runtimes, and terminal sessions when
    /// there are any.
    var agentContacts: [AgentContact] {
        var list = [AgentContact(kind: Permission.indexKind, title: agentName)]
        for p in providers where p.kind != Permission.indexKind && p.kind != "dsh" && p.kind != "terminal" {
            list.append(AgentContact(kind: p.kind, title: p.title))
        }
        let all: [TaskMeta] = snapshot.map { Array($0.tasks.values.joined()) } ?? []
        if all.contains(where: { $0.isTerminal }) { list.append(AgentContact(kind: "terminal", title: "终端会话")) }
        return list
    }

    /// The conversations an agent ran, newest first, across workspaces.
    func conversations(by kind: String) -> [(workspace: String, task: TaskMeta)] {
        recentConversations(limit: .max).filter { r in
            switch kind {
            case "terminal": return r.task.isTerminal
            case Permission.indexKind: return !r.task.isTerminal && (r.task.runtimeKind == "dsh" || r.task.isIndex)
            default: return !r.task.isTerminal && r.task.runtimeKind == kind
            }
        }
    }

    /// The runtime a new conversation with an agent asks for: Index's only
    /// when the desktop offers it by name.
    func newKind(for agent: String) -> String {
        if agent == Permission.indexKind { return providers.contains { $0.kind == agent } ? agent : "" }
        return agent
    }
}

/// 通讯录: the desktop, its agents and its projects, like contacts; each
/// opens its own page, and a conversation in it opens on 对话.
struct ContactsTab: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @State private var query = ""
    @State private var creating = false
    @State private var renaming: Workspace?
    @State private var removing: Workspace?

    var body: some View {
        @Bindable var nav = nav
        NavigationStack(path: $nav.contacts) {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    if query.trimmingCharacters(in: .whitespaces).isEmpty {
                        desktop
                        agents
                        projects
                    } else {
                        results
                    }
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 24)
            }
            .scrollDismissesKeyboard(.immediately)
            .background(Pc.paper.ignoresSafeArea())
            .navigationTitle("通讯录")
            .navigationBarTitleDisplayMode(.large)
            .searchable(text: $query, prompt: "搜索项目、Agent 和会话")
            .toolbar {
                if !model.readOnly {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button { creating = true } label: {
                            Image(systemName: "folder.badge.plus").font(.system(size: 16, weight: .medium))
                        }
                        .tint(Pc.ink)
                        .disabled(!model.online)
                        .accessibilityLabel("新建项目")
                        .accessibilityIdentifier("contacts-new-project")
                    }
                }
            }
            .navigationDestination(for: Route.self) { RouteDestination(route: $0, path: $nav.contacts) }
            .sheet(isPresented: $creating) {
                // A new project opens on a new conversation in it.
                NewProjectSheet { w in nav.startNew(in: w.id) }
            }
            .projectEditing(renaming: $renaming)
        }
    }

    /// The desktop the phone works with: switch or add one, or its settings.
    private var desktop: some View {
        VStack(alignment: .leading, spacing: 0) {
            ListSection(title: "电脑")
            DeskMenu(addDesktop: { nav.contacts.append(.pair) }) {
                HStack(spacing: 12) {
                    Image(systemName: "desktopcomputer")
                        .font(.system(size: 19))
                        .foregroundStyle(Pc.ink2)
                        .frame(width: 46, height: 46)
                        .background(Pc.well, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
                    VStack(alignment: .leading, spacing: 3) {
                        Text(model.active?.deviceName ?? "电脑").font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                        HStack(spacing: 5) {
                            LinkDot()
                            Text(linkLine).font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                        }
                    }
                    Spacer(minLength: 0)
                    Image(systemName: "chevron.up.chevron.down").font(.caption.weight(.semibold)).foregroundStyle(Pc.ink3)
                }
                .padding(.vertical, 10)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            RowDivider()
            Button { nav.contacts.append(.settings) } label: {
                ContactRow(title: "设置", subtitle: "模型、项目、运行时和已配对的电脑") {
                    Image(systemName: "gearshape")
                        .font(.system(size: 19))
                        .foregroundStyle(Pc.ink2)
                        .frame(width: 46, height: 46)
                        .background(Pc.well, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
                }
            }
            .buttonStyle(RowPress())
            .accessibilityIdentifier("contacts-settings")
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

    private var agents: some View {
        let list = model.agentContacts
        return VStack(alignment: .leading, spacing: 0) {
            ListSection(title: "Agent")
            ForEach(Array(list.enumerated()), id: \.element.id) { i, a in
                Button { nav.contacts.append(.agent(a.kind)) } label: {
                    AgentContactRow(agent: a)
                }
                .buttonStyle(RowPress())
                if i < list.count - 1 { RowDivider() }
            }
        }
    }

    @ViewBuilder
    private var projects: some View {
        ListSection(title: "项目")
        if let s = model.scratchID {
            Button { nav.contacts.append(.project(s)) } label: { ProjectContactRow(workspace: s) }
                .buttonStyle(RowPress())
            if !model.projects.isEmpty { RowDivider() }
        }
        ForEach(Array(model.projects.enumerated()), id: \.element.id) { i, w in
            Button { nav.contacts.append(.project(w.id)) } label: { ProjectContactRow(workspace: w.id) }
                .buttonStyle(RowPress())
                .accessibilityLabel(w.name)
                .contextMenu {
                    Button("在这里新会话", systemImage: "square.and.pencil") { nav.startNew(in: w.id) }
                    if !model.readOnly, model.online {
                        Button("改名…", systemImage: "pencil") { renaming = w }
                        Button("移除项目…", systemImage: "trash", role: .destructive) { removing = w }
                    }
                }
                .projectRemoval(w, removing: $removing)
            if i < model.projects.count - 1 { RowDivider() }
        }
        if model.projects.isEmpty, !model.readOnly {
            Button { creating = true } label: {
                ContactRow(title: "新建项目", subtitle: "把电脑上的文件夹设为项目") {
                    Image(systemName: "folder.badge.plus")
                        .font(.system(size: 18))
                        .foregroundStyle(Pc.accent)
                        .frame(width: 46, height: 46)
                        .background(Pc.well, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
                }
            }
            .buttonStyle(RowPress())
            .disabled(!model.online)
        }
    }

    /// Projects, agents and conversations whose name holds the query.
    @ViewBuilder
    private var results: some View {
        let q = query.trimmingCharacters(in: .whitespaces)
        let agents = model.agentContacts.filter { $0.title.localizedCaseInsensitiveContains(q) }
        let places = model.workspaces.filter { model.place($0.id).localizedCaseInsensitiveContains(q) }
        let found = model.recentConversations(limit: .max).filter { $0.task.title.localizedCaseInsensitiveContains(q) }
        if agents.isEmpty, places.isEmpty, found.isEmpty {
            VStack(spacing: 8) {
                Image(systemName: "magnifyingglass").font(.system(size: 24)).foregroundStyle(Pc.ink3)
                Text("没有含「\(q)」的项目、Agent 或会话").font(.footnote).foregroundStyle(Pc.ink3)
                    .multilineTextAlignment(.center)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, 48)
        }
        if !agents.isEmpty {
            ListSection(title: "Agent")
            ForEach(agents) { a in
                Button { nav.contacts.append(.agent(a.kind)) } label: { AgentContactRow(agent: a) }
                    .buttonStyle(RowPress())
            }
        }
        if !places.isEmpty {
            ListSection(title: "项目")
            ForEach(places) { w in
                Button { nav.contacts.append(.project(w.id)) } label: { ProjectContactRow(workspace: w.id) }
                    .buttonStyle(RowPress())
            }
        }
        if !found.isEmpty {
            ListSection(title: "会话", count: found.count, tone: .quiet)
            ForEach(found, id: \.task.id) { c in
                Button { nav.open(c.workspace, c.task.id) } label: { ChatRow(workspace: c.workspace, task: c.task) }
                    .buttonStyle(RowPress())
            }
        }
    }
}

/// A contact: a picture, a name, a line under it, and what is on the right.
struct ContactRow<Avatar: View, Trailing: View>: View {
    var title: String
    var subtitle: String
    @ViewBuilder var avatar: Avatar
    @ViewBuilder var trailing: Trailing

    var body: some View {
        HStack(spacing: 12) {
            avatar
            VStack(alignment: .leading, spacing: 3) {
                Text(title).font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                if !subtitle.isEmpty {
                    Text(subtitle).font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                }
            }
            Spacer(minLength: 4)
            trailing
            Image(systemName: "chevron.right").font(.caption.weight(.semibold)).foregroundStyle(Pc.lineStrong)
        }
        .padding(.vertical, 10)
        .contentShape(Rectangle())
    }
}

extension ContactRow where Trailing == EmptyView {
    init(title: String, subtitle: String, @ViewBuilder avatar: () -> Avatar) {
        self.init(title: title, subtitle: subtitle, avatar: avatar, trailing: { EmptyView() })
    }
}

/// An agent's picture: Index's mark, a terminal, or its initial.
struct AgentAvatar: View {
    @Environment(AppModel.self) private var model
    var agent: AgentContact
    var size: CGFloat = 46

    var body: some View {
        Group {
            switch agent.kind {
            case Permission.indexKind:
                IndexMark(phase: model.online ? (model.runningConversations.isEmpty ? .idle : .working) : .stopped, size: size * 0.82)
                    .frame(width: size, height: size)
                    .background(Pc.well, in: Circle())
            case "terminal":
                Image(systemName: "terminal")
                    .font(.system(size: size * 0.4, weight: .semibold))
                    .foregroundStyle(Pc.termInk)
                    .frame(width: size, height: size)
                    .background(Pc.term, in: Circle())
            default:
                Text(String(agent.title.prefix(1)))
                    .font(.system(size: size * 0.42, weight: .semibold, design: .serif))
                    .foregroundStyle(Pc.onAccent)
                    .frame(width: size, height: size)
                    .background(Pc.accent, in: Circle())
            }
        }
        .accessibilityHidden(true)
    }
}

private struct AgentContactRow: View {
    @Environment(AppModel.self) private var model
    var agent: AgentContact

    var body: some View {
        let convs = model.conversations(by: agent.kind)
        let running = convs.filter { model.isRunning($0.task.id) }.count
        let waiting = convs.filter { model.waiting($0.task.id) }.count
        ContactRow(title: agent.title, subtitle: subtitle(convs.count)) {
            AgentAvatar(agent: agent)
        } trailing: {
            if waiting > 0 {
                StatusChip(text: "\(waiting) 待处理", tone: .waiting)
            } else if running > 0 {
                StatusChip(text: "\(running) 进行中", tone: .running)
            }
        }
    }

    private func subtitle(_ n: Int) -> String {
        var parts: [String] = []
        if agent.kind == Permission.indexKind { parts.append("你的助手") }
        if agent.kind == "terminal" { parts.append("Claude Code、Codex 和 Shell") }
        parts.append(n == 0 ? "还没有会话" : "\(n) 个会话")
        return parts.joined(separator: " · ")
    }
}

private struct ProjectContactRow: View {
    @Environment(AppModel.self) private var model
    var workspace: String

    var body: some View {
        let tasks = model.tasks(in: workspace)
        let waiting = tasks.filter { model.waiting($0.id) }.count
        let running = tasks.filter { model.isRunning($0.id) }.count
        ContactRow(title: model.place(workspace), subtitle: tasks.isEmpty ? (model.workspace(workspace)?.dir ?? "") : "\(tasks.count) 个会话 · \(When.ago(tasks.first?.updatedAt))") {
            ProjectAvatar(workspace: workspace, size: 46)
        } trailing: {
            if waiting > 0 {
                StatusChip(text: "\(waiting) 待处理", tone: .waiting)
            } else if running > 0 {
                StatusChip(text: "\(running) 进行中", tone: .running)
            }
        }
    }
}

/// A project's picture; the default folder's is a house.
struct ProjectAvatar: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var size: CGFloat

    var body: some View {
        if workspace == model.scratchID {
            Image(systemName: "house")
                .font(.system(size: size * 0.4, weight: .medium))
                .foregroundStyle(Pc.ink2)
                .frame(width: size, height: size)
                .background(Pc.well, in: RoundedRectangle(cornerRadius: size * 0.28, style: .continuous))
        } else {
            WorkspaceAvatar(name: model.place(workspace), size: size)
        }
    }
}

// MARK: - Pages

/// A contact's page: its picture and name, what it is, a button to start a
/// conversation, and its conversations.
private struct ContactPage<Avatar: View, Actions: View>: View {
    var title: String
    var detail: String
    var conversations: [(workspace: String, task: TaskMeta)]
    var showWhere: Bool
    var canStart: Bool
    var start: () -> Void
    var open: (String, String) -> Void
    @ViewBuilder var avatar: Avatar
    @ViewBuilder var actions: Actions

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                VStack(spacing: 10) {
                    avatar
                    Text(title).font(.pcTitle).foregroundStyle(Pc.ink).multilineTextAlignment(.center)
                    if !detail.isEmpty {
                        Text(detail).font(.pcMonoSmall).foregroundStyle(Pc.ink3).multilineTextAlignment(.center).lineLimit(3)
                    }
                    if canStart {
                        Button(action: start) {
                            Label("新会话", systemImage: "square.and.pencil")
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(Pc.onAccent)
                                .padding(.horizontal, 22)
                                .frame(height: 40)
                                .background(Pc.accent, in: Capsule())
                        }
                        .buttonStyle(CardPress())
                        .padding(.top, 6)
                        .accessibilityIdentifier("contact-new-conversation")
                    }
                }
                .frame(maxWidth: .infinity)
                .padding(.top, 8)
                .padding(.bottom, 8)
                actions
                ListSection(title: conversations.isEmpty ? "还没有会话" : "会话", count: conversations.count, tone: .quiet)
                LazyVStack(spacing: 0) {
                    ForEach(Array(conversations.enumerated()), id: \.element.task.id) { i, c in
                        Button { open(c.workspace, c.task.id) } label: {
                            ChatRow(workspace: c.workspace, task: c.task, showWhere: showWhere)
                        }
                        .buttonStyle(RowPress())
                        if i < conversations.count - 1 { RowDivider() }
                    }
                }
            }
            .padding(.horizontal, 18)
            .padding(.bottom, 24)
        }
        .background(Pc.paper.ignoresSafeArea())
        .navigationBarTitleDisplayMode(.inline)
    }
}

/// A project in 通讯录: its folder, its conversations, a new one in it, and
/// renaming or removing it.
struct ProjectPage: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var workspace: String
    @Binding var path: [Route]
    @State private var renaming: Workspace?
    @State private var removing: Workspace?

    var body: some View {
        let w = model.workspace(workspace)
        let isScratch = workspace == model.scratchID
        ContactPage(title: model.place(workspace), detail: w?.dir ?? "",
                    conversations: model.tasks(in: workspace).map { (workspace: workspace, task: $0) },
                    showWhere: false, canStart: !model.readOnly && model.online,
                    start: { nav.startNew(in: isScratch ? nil : workspace) },
                    open: nav.open) {
            ProjectAvatar(workspace: workspace, size: 72)
        } actions: { EmptyView() }
        .toolbar {
            if let w, !isScratch, !model.readOnly, model.online {
                ToolbarItem(placement: .topBarTrailing) {
                    Menu {
                        Button("改名…", systemImage: "pencil") { renaming = w }
                        Button("移除项目…", systemImage: "trash", role: .destructive) { removing = w }
                    } label: {
                        Image(systemName: "ellipsis").font(.system(size: 16, weight: .semibold))
                    }
                    .tint(Pc.ink)
                    .accessibilityLabel("项目操作")
                    .accessibilityIdentifier("project-menu")
                }
            }
        }
        .projectEditing(renaming: $renaming)
        .modifier(OptionalRemoval(workspace: w, removing: $removing))
    }
}

/// projectRemoval for a project that may be gone already.
private struct OptionalRemoval: ViewModifier {
    var workspace: Workspace?
    @Binding var removing: Workspace?

    func body(content: Content) -> some View {
        if let workspace { content.projectRemoval(workspace, removing: $removing) } else { content }
    }
}

/// An agent in 通讯录: what it is, its conversations everywhere, and a new
/// conversation with it.
struct AgentPage: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var kind: String

    var body: some View {
        let agent = model.agentContacts.first { $0.kind == kind } ?? AgentContact(kind: kind, title: model.runtimeTitle(kind))
        ContactPage(title: agent.title, detail: detail,
                    conversations: model.conversations(by: kind), showWhere: true,
                    canStart: kind != "terminal" && !model.readOnly && model.online,
                    start: { nav.startNew(in: nil, kind: model.newKind(for: kind)) },
                    open: nav.open) {
            AgentAvatar(agent: agent, size: 72)
        } actions: {
            let running = model.runtimes.filter { runs($0) }
            if !running.isEmpty {
                ListSection(title: "正在运行", count: running.count, tone: .running)
                VStack(spacing: 8) {
                    ForEach(running) { RuntimeRow(runtime: $0) }
                }
            }
        }
    }

    private var detail: String {
        switch kind {
        case Permission.indexKind: return "你的助手，在电脑上替你做事"
        case "terminal": return "在电脑终端里运行的 Claude Code、Codex 和 Shell"
        default: return model.providers.first { $0.kind == kind }?.readOnly == true ? "只读" : ""
        }
    }

    private func runs(_ r: RuntimeInfo) -> Bool {
        let k = r.key.Kind
        if kind == Permission.indexKind { return k == "dsh" || k == Permission.indexKind }
        return k == kind
    }
}
