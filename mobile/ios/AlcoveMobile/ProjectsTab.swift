import AlcoveKit
import SwiftUI

/// 项目: the default folder and the projects, each like a group chat:
/// its conversations, whoever ran them, and a composer that starts one
/// there.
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
                    list
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 24)
            }
            .scrollDismissesKeyboard(.immediately)
            .background(Pc.paper.ignoresSafeArea())
            .navigationTitle("项目")
            .navigationBarTitleDisplayMode(.large)
            .searchable(text: $query, prompt: "搜索项目")
            .toolbar {
                ToolbarItem(placement: .topBarLeading) { MeButton() }
                if !model.readOnly {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button { creating = true } label: {
                            Text("新建项目").font(.subheadline.weight(.semibold))
                        }
                        .tint(Pc.accent)
                        .disabled(!model.online)
                        .accessibilityLabel("新建项目")
                        .accessibilityIdentifier("projects-new-project")
                    }
                }
            }
            .navigationDestination(for: Route.self) { RouteDestination(route: $0, path: $nav.contacts) }
            .sheet(isPresented: $creating) {
                // A new project shows in the list, ready to open.
                NewProjectSheet { _ in }
            }
            .projectEditing(renaming: $renaming)
        }
    }

    @ViewBuilder
    private func actions(for workspace: Workspace, scratch: Bool) -> some View {
        if model.canCompose {
            Button("在这里新会话", systemImage: "square.and.pencil") { nav.startNew(in: scratch ? nil : workspace.id) }
            if !scratch, model.online {
                Button("改名…", systemImage: "pencil") { renaming = workspace }
                Button("移除项目…", systemImage: "trash", role: .destructive) { removing = workspace }
            }
        }
    }

    @ViewBuilder
    private var list: some View {
        let q = query.trimmingCharacters(in: .whitespaces)
        let all = model.workspaces.filter { q.isEmpty || model.place($0.id).localizedCaseInsensitiveContains(q) || $0.dir.localizedCaseInsensitiveContains(q) }
        if all.isEmpty, !q.isEmpty {
            VStack(spacing: 8) {
                Image(systemName: "magnifyingglass").scaledFont(24, relativeTo: .title2).foregroundStyle(Pc.ink3).accessibilityHidden(true)
                Text("没有名字或路径含「\(q)」的项目").font(.footnote).foregroundStyle(Pc.ink3)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, 48)
        }
        ForEach(Array(all.enumerated()), id: \.element.id) { i, w in
            let isScratch = w.id == model.scratchID
            HStack(spacing: 6) {
                Button { nav.push(.project(w.id)) } label: { ProjectContactRow(workspace: w.id) }
                    .buttonStyle(RowPress())
                    .accessibilityLabel(model.place(w.id))
                    .contextMenu { actions(for: w, scratch: isScratch) }
                if model.canCompose {
                    Menu {
                        actions(for: w, scratch: isScratch)
                    } label: {
                        Image(systemName: "ellipsis.circle")
                            .font(.title3)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .accessibilityLabel("\(model.place(w.id))的项目操作")
                    .accessibilityIdentifier("project-menu-\(w.id)")
                }
            }
            .projectRemoval(w, removing: $removing)
            if i < all.count - 1 { RowDivider() }
        }
        if model.projects.isEmpty, q.isEmpty, !model.readOnly {
            if !all.isEmpty { RowDivider() }
            Button { creating = true } label: {
                ContactRow(title: "新建项目", subtitle: "选电脑上的文件夹作为项目") {
                    Image(systemName: "folder.badge.plus")
                        .font(.system(size: 18))
                        .foregroundStyle(Pc.accent)
                        .frame(width: 46, height: 46)
                        .background(Pc.well, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
                        .accessibilityHidden(true)
                }
            }
            .buttonStyle(RowPress())
            .disabled(!model.online)
        }
    }
}

/// A contact: a picture, a name, a line under it, and what is on the right.
struct ContactRow<Avatar: View, Trailing: View>: View {
    var title: String
    var subtitle: String
    @ViewBuilder var avatar: Avatar
    @ViewBuilder var trailing: Trailing
    @Environment(\.dynamicTypeSize) private var type

    var body: some View {
        let lines = type.isAccessibilitySize ? 3 : 1
        HStack(spacing: 12) {
            avatar
            VStack(alignment: .leading, spacing: 3) {
                Text(LocalizedStringKey(title)).font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(lines)
                if !subtitle.isEmpty {
                    Text(LocalizedStringKey(subtitle)).font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(lines)
                }
            }
            .multilineTextAlignment(.leading)
            Spacer(minLength: 4)
            trailing
            Image(systemName: "chevron.right").font(.caption.weight(.semibold)).foregroundStyle(Pc.lineStrong).accessibilityHidden(true)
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

private struct ProjectContactRow: View {
    @Environment(AppModel.self) private var model
    var workspace: String

    var body: some View {
        let tasks = model.tasks(in: workspace)
        let waiting = tasks.filter { model.waiting($0.id, in: workspace) }.count
        let running = tasks.filter { model.isRunning($0.id) }.count
        ContactRow(title: model.place(workspace), subtitle: tasks.isEmpty ? (model.workspace(workspace)?.dir ?? "") : String(localized: "\(tasks.count) 个会话 · \(When.ago(tasks.first?.updatedAt))")) {
            ProjectAvatar(workspace: workspace, size: 46)
        } trailing: {
            if waiting > 0 {
                StatusChip(text: String(localized: "\(waiting) 待处理"), tone: .waiting)
            } else if running > 0 {
                StatusChip(text: String(localized: "\(running) 进行中"), tone: .running)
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
                .accessibilityHidden(true)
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
    var emptyTitle = "还没有会话"
    @ViewBuilder var avatar: Avatar
    @ViewBuilder var actions: Actions

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                VStack(spacing: 10) {
                    avatar
                    Text(title).font(.pcTitle).foregroundStyle(Pc.ink).multilineTextAlignment(.center)
                        .accessibilityIdentifier("contact-title")
                    if !detail.isEmpty {
                        Text(detail).font(.pcMonoSmall).foregroundStyle(Pc.ink3).multilineTextAlignment(.center).lineLimit(3)
                    }
                    if canStart {
                        Button(action: start) {
                            Label("新会话", systemImage: "square.and.pencil")
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(Pc.onAccent)
                                .padding(.horizontal, 22)
                                .frame(minHeight: 40)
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
                ListSection(title: conversations.isEmpty ? emptyTitle : "会话", count: conversations.count, tone: .quiet)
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

/// A project: its folder and its conversations, renaming or removing it
/// in the corner, and at the foot a composer that starts a conversation in
/// it.
struct ProjectPage: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var workspace: String
    @Binding var path: [Route]
    @State private var renaming: Workspace?
    @State private var removing: Workspace?
    @State private var target: NewTarget
    @State private var activityFilter: ProjectFilter?
    @State private var draft = ""
    @FocusState private var focused: Bool

    init(workspace: String, path: Binding<[Route]>) {
        self.workspace = workspace
        _path = path
        _target = State(initialValue: NewTarget(workspace: workspace))
    }

    var body: some View {
        let w = model.workspace(workspace)
        let isScratch = workspace == model.scratchID
        let tasks = model.tasks(in: workspace)
        let visible = activityFilter.map { filter in tasks.filter { filter.matches($0, workspace: workspace, in: model) } } ?? tasks
        ContactPage(title: model.place(workspace), detail: w?.dir ?? "",
                    conversations: visible.map { (workspace: workspace, task: $0) },
                    showWhere: false, canStart: false, start: {}, open: nav.open,
                    emptyTitle: activityFilter == nil ? "还没有会话" : "没有匹配的会话") {
            ProjectAvatar(workspace: workspace, size: 72)
        } actions: {
            ProjectTools(workspace: workspace)
            ProjectOverview(workspace: workspace, tasks: tasks, filter: $activityFilter)
        }
        .safeAreaInset(edge: .bottom) {
            if !model.readOnly {
                Composer(mode: .new($target), draft: $draft, focused: $focused) { ws, sid in nav.open(ws, sid) }
            }
        }
        .toolbar(.hidden, for: .tabBar)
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

/// An agent's conversations everywhere, what it runs now, and a new
/// conversation with it.
struct AgentPage: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var kind: String

    var body: some View {
        let agent = model.executorContact(for: kind)
        ContactPage(title: agent.title, detail: detail,
                    conversations: model.conversations(by: kind), showWhere: true,
                    // One window per agent: new conversations start from
                    // 消息 or a project, not from an agent's page.
                    canStart: false,
                    start: {},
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
        case Permission.indexKind: return String(localized: "电脑内置的执行者")
        case "shell": return String(localized: "电脑终端里的 Shell")
        default:
            let c = model.contact(for: kind)
            if c.runtime == nil { return String(localized: "在电脑终端里运行") }
            return model.providers.first { $0.kind == c.runtime }?.readOnly == true ? String(localized: "只读") : ""
        }
    }

    private func runs(_ r: RuntimeInfo) -> Bool {
        AppModel.agentKey(kind: r.key.Kind) == kind
    }
}
