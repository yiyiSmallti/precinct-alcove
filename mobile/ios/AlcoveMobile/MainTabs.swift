import AlcoveKit
import SwiftUI

/// The three tabs of the phone after pairing.
enum MainTab: Hashable {
    case chat, contacts, inbox
}

/// Where the phone is: the tab on screen and each tab's stack. A
/// conversation opens on the tab it was opened from, and leaves any other
/// tab's stack, so it (and its terminal watch) is never on screen twice.
@Observable
final class Navigator {
    var tab: MainTab = .chat
    var chat: [Route] = []
    var contacts: [Route] = []
    var inbox: [Route] = []
    var inboxFilter: InboxTab.Filter = .waiting

    func showWaiting() {
        inbox = []
        inboxFilter = .waiting
        tab = .inbox
    }

    /// Where 消息's own composer sends a new task: the built-in executor in
    /// the default folder, unless changed behind its options button. Only
    /// where the desktop has no butler to write to (ComposerTarget): with
    /// her, the composer goes to her conversation and this is not used.
    var target = NewTarget()
    /// The question being answered, over whichever tab asked it.
    var answering: PendingQuestion?
    /// 我: the desktop, settings and pairing, over whichever tab.
    var me = false
    /// The originating stack stays intact under the full-screen viewer.
    var remoteDesktop: DesktopPresentation?

    /// The stack of the tab on screen.
    var path: [Route] {
        get {
            switch tab {
            case .chat: chat
            case .contacts: contacts
            case .inbox: inbox
            }
        }
        set {
            switch tab {
            case .chat: chat = newValue
            case .contacts: contacts = newValue
            case .inbox: inbox = newValue
            }
        }
    }

    func push(_ r: Route) {
        dismissKeyboard()
        path.append(r)
    }

    /// Opens a conversation on the tab on screen; a new conversation's page
    /// there gives way to it.
    func open(_ ws: String, _ sid: String) {
        let c = OpenConversation(workspace: ws, session: sid)
        dismissKeyboard()
        let here = tab
        for t in [MainTab.chat, .contacts, .inbox] where t != here {
            var p = stack(t)
            if let i = p.firstIndex(of: .conversation(c)) {
                p = Array(p.prefix(i))
                setStack(t, p)
            }
        }
        var p = path
        if case .newChat = p.last { p.removeLast() }
        if let i = p.firstIndex(of: .conversation(c)) { p = Array(p.prefix(i)) }
        p.append(.conversation(c))
        path = p
    }

    /// A new conversation with an agent, in a project (nil: the default
    /// folder), on the tab on screen.
    func startNew(in ws: String?, kind: String = "") {
        push(.newChat(kind: kind, workspace: ws))
    }

    private func stack(_ t: MainTab) -> [Route] {
        switch t {
        case .chat: chat
        case .contacts: contacts
        case .inbox: inbox
        }
    }

    private func setStack(_ t: MainTab, _ p: [Route]) {
        switch t {
        case .chat: chat = p
        case .contacts: contacts = p
        case .inbox: inbox = p
        }
    }

    /// Back to the top of every tab, as on another desktop.
    func reset() {
        remoteDesktop = nil
        chat = []
        contacts = []
        inbox = []
        inboxFilter = .waiting
        target = NewTarget()
        answering = nil
    }

    /// Opens what a notification is about, over whatever is on screen.
    @MainActor func show(_ t: AlertTarget, in model: AppModel) {
        let covered = me || remoteDesktop != nil || answering != nil
        me = false
        remoteDesktop = nil
        answering = nil
        if !covered { PhoneLinks.dismissSheets() }
        let place = t.workspace ?? t.session.flatMap { sid in
            model.snapshot?.tasks.first { $0.value.contains { $0.id == sid } }?.key
        }
        if let ws = place, let sid = t.session {
            open(ws, sid)
        } else if let bot = t.bot {
            if path.last != .bot(bot) { push(.bot(bot)) }
        } else {
            showWaiting()
        }
    }

    /// Drops the pages of projects that are gone, and their conversations.
    func forget(missing ids: [String]) {
        let keep: (Route) -> Bool = { r in
            switch r {
            case .conversation(let c): return ids.contains(c.workspace)
            case .project(let w): return ids.contains(w)
            case .newChat(_, let w): return w.map { ids.contains($0) } ?? true
            default: return true
            }
        }
        if !chat.allSatisfy(keep) { chat = Array(chat.prefix { keep($0) }) }
        if !contacts.allSatisfy(keep) { contacts = Array(contacts.prefix { keep($0) }) }
        if !inbox.allSatisfy(keep) { inbox = Array(inbox.prefix { keep($0) }) }
        if let ws = target.workspace, !ids.contains(ws) { target.workspace = nil }
    }
}

/// 消息, 项目 and 待办 under a tab bar: Liquid Glass on iOS 26 and later,
/// the system's translucent bar before.
struct MainTabs: View {
    @Environment(AppModel.self) private var model
    @State private var nav = Navigator()

    var body: some View {
        @Bindable var nav = nav
        // Stacked above the tab view, not inset into it: the tabs'
        // navigation bars ignore a top inset and would draw over it.
        VStack(spacing: 0) {
            if model.active?.isDemo == true { DemoBanner() }
            else if model.stale, model.snapshot != nil { OfflineBanner() }
            tabs(nav)
        }
        .environment(nav)
        .noticeBanner()
        .sheet(item: $nav.answering) { q in QuestionSheet(question: q) }
        .sheet(isPresented: $nav.me) { MeSheet().environment(nav) }
        .fullScreenCover(item: $nav.remoteDesktop) { item in
            RemoteDesktopView(controller: item.controller)
        }
        .onChange(of: model.activeID) { nav.reset(); openTapped() }
        .onChange(of: model.opening, initial: true) { openTapped() }
        .onChange(of: model.workspaces.map(\.id)) { _, ids in
            // A project removed (here or on the desktop) takes its
            // conversations with it. A saved list may be missing newer ones.
            if model.synced { nav.forget(missing: ids) }
        }
        .onChange(of: nav.tab) { dismissKeyboard() }
    }

    /// A tapped notification may be another computer's: that one comes to
    /// the front first, which empties the tabs, and then opens it.
    private func openTapped() {
        guard let t = model.opening else { return }
        guard model.desktops.contains(where: { $0.id == t.desktop }) else {
            model.opening = nil
            model.notice = String(localized: "这条通知来自一台已经忘记的电脑")
            return
        }
        guard model.activeID == t.desktop else { model.select(t.desktop); return }
        model.opening = nil
        nav.show(t, in: model)
    }

    private func tabs(_ nav: Navigator) -> some View {
        @Bindable var nav = nav
        return TabView(selection: $nav.tab) {
            ChatTab()
                .tabItem { Label("消息", systemImage: "bubble.left.and.bubble.right") }
                .tag(MainTab.chat)
            ContactsTab()
                .tabItem { Label("项目", systemImage: "folder") }
                .tag(MainTab.contacts)
            InboxTab()
                .tabItem { Label("待办", systemImage: "tray.full") }
                .tag(MainTab.inbox)
                .badge(model.waitingCount)
        }
        .glassTabBar()
    }
}

/// Over every tab while the demo computer is in front, so nobody takes its
/// canned projects for a real computer's.
private struct DemoBanner: View {
    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "play.display").font(.caption.weight(.semibold))
            Text("演示模式 · 本机模拟，没有连接真实电脑").font(.caption.weight(.medium))
        }
        .foregroundStyle(Pc.ink2)
        .dynamicTypeSize(...DynamicTypeSize.accessibility1) // room for the page
        .frame(maxWidth: .infinity)
        .padding(.vertical, 6)
        .background(Pc.tint(Pc.wait), ignoresSafeAreaEdges: .top)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("demo-banner")
    }
}

/// Over every tab while what it shows was saved earlier.
private struct OfflineBanner: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "icloud.slash").font(.caption.weight(.semibold))
            Text("离线数据 · 更新于 \(When.ago(model.snapshotAt))").font(.caption.weight(.medium))
        }
        .foregroundStyle(Pc.ink2)
        .frame(maxWidth: .infinity)
        .padding(.vertical, 6)
        .background(Pc.well, ignoresSafeAreaEdges: .top)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("offline-banner")
    }
}

/// The round picture top left of every tab that opens 我, with the link's
/// dot on it.
struct MeButton: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav

    var body: some View {
        Button { nav.me = true } label: {
            Image(systemName: "person.crop.circle")
                .font(.system(size: 22, weight: .regular))
                .foregroundStyle(Pc.ink2)
                .overlay(alignment: .bottomTrailing) {
                    LinkDot().scaleEffect(0.8).offset(x: 3, y: 3)
                }
        }
        .buttonStyle(.plain)
        .accessibilityLabel("我")
        .accessibilityIdentifier("open-me")
    }
}

extension View {
    /// The tab bar shrinks while reading down a list on iOS 26 and later;
    /// earlier systems keep their standard bar.
    @ViewBuilder
    func glassTabBar() -> some View {
        if #available(iOS 26.0, *) {
            tabBarMinimizeBehavior(.onScrollDown)
        } else {
            self
        }
    }

    /// A floating surface: Liquid Glass on iOS 26 and later, the regular
    /// material before.
    @ViewBuilder
    func glassSurface<S: Shape>(in shape: S, interactive: Bool = false) -> some View {
        if #available(iOS 26.0, *) {
            glassEffect(interactive ? .regular.interactive() : .regular, in: shape)
        } else {
            background(.regularMaterial, in: shape)
                .overlay(shape.stroke(Pc.line, lineWidth: 1 / UIScreen.main.scale))
        }
    }
}

extension AppModel {
    /// Terminal sessions waiting on a key from the user.
    var terminalsWaiting: [TerminalSessionInfo] {
        terminalInfos.values.filter { $0.needsTerminal == true }.sorted { $0.sessionId < $1.sessionId }
    }

    /// Everything that waits on the user: the 待办 tab's badge.
    var waitingCount: Int {
        approvals.count + questions.count + panelWaiting.count + terminalsWaiting.count
    }

    /// How a conversation waits on the user, if it does.
    func waitLabel(_ sessionID: String, in workspace: String) -> String? {
        if approvals.contains(where: { $0.workspaceId == workspace && $0.request.sessionId == sessionID }) { return String(localized: "待确认") }
        if questions.contains(where: { $0.workspaceId == workspace && $0.request.sessionId == sessionID }) { return String(localized: "待回答") }
        if let terminal = terminalInfo(sessionID), terminal.workspaceId == workspace, terminal.needsTerminal == true {
            return String(localized: "终端等待")
        }
        return nil
    }

    /// Who runs a conversation: the built-in executor (runtime kind "index"
    /// or legacy "dsh"), another runtime, or a terminal program.
    func agentTitle(_ ws: String, _ t: TaskMeta) -> String {
        if isTerminal(ws, t.id) { return terminalTitle(ws, t.id) }
        return runtimeTitle(t.runtimeKind)
    }
}

/// The pages a tab's stack pushes.
struct RouteDestination: View {
    var route: Route
    @Binding var path: [Route]

    var body: some View {
        switch route {
        case .settings: SettingsView(path: $path)
        case .settingsPage(let page): SettingsPageView(page: page, path: $path)
        case .pair: PairView()
        case .conversation(let c): ConversationPage(conversation: c, path: $path)
        case .project(let id): ProjectPage(workspace: id, path: $path)
        case .agent(let kind): AgentPage(kind: kind)
        case .bot(let id): BotChatPage(botID: id)
        case .butler: BotChatPage(botID: butlerBotID)
        case .room(let id): RoomChatPage(roomID: id)
        case .newChat(let kind, let ws): NewChatPage(kind: kind, workspace: ws)
        case .review(let c): ReviewPage(workspace: c.workspace, task: c.session)
        }
    }
}

// MARK: - Rows

/// A conversation as an IM chat list shows it: who and where on the left,
/// title and the latest of it, and on the right when it moved or that it
/// waits on you.
struct ChatRow: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var task: TaskMeta
    var showWhere = true
    var compact = false

    var body: some View {
        let running = model.isRunning(task.id)
        let wait = model.waitLabel(task.id, in: workspace)
        HStack(spacing: 12) {
            if compact {
                AgentAvatar(agent: model.executorContact(workspace, task), size: 36)
            } else {
                ChatAvatar(workspace: workspace, task: task)
            }
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(task.title.isEmpty ? String(localized: "新会话") : task.title)
                        .font(.body.weight(.medium))
                        .foregroundStyle(Pc.ink)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    if wait == nil {
                        Text(running ? String(localized: "进行中") : When.ago(task.updatedAt))
                            .font(.caption.monospacedDigit())
                            .foregroundStyle(running ? Pc.accent : Pc.ink3)
                    }
                }
                HStack(spacing: 6) {
                    Text(subtitle).font(compact ? .footnote : .subheadline).foregroundStyle(Pc.ink2).lineLimit(1)
                    Spacer(minLength: 4)
                    if wait == nil && running {
                        StatusMark(tone: .running, size: 12)
                    }
                }
            }
            if let wait {
                Text(wait).foregroundStyle(Pc.wait).font(.footnote.weight(.semibold))
                    .fixedSize(horizontal: true, vertical: false)
                Image(systemName: "chevron.right").font(.caption2.weight(.semibold))
                    .foregroundStyle(Pc.ink3).accessibilityHidden(true)
            }
        }
        .padding(.vertical, compact ? 8 : 10)
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
    }

    private var subtitle: String {
        var parts = [model.agentTitle(workspace, task)]
        if showWhere { parts.append(model.place(workspace)) }
        if let b = task.worktree?.branch, !b.isEmpty { parts.append(b) }
        return parts.joined(separator: " · ")
    }
}

/// A conversation's picture in a list: the project's, with a small mark of
/// who runs it.
struct ChatAvatar: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var task: TaskMeta

    var body: some View {
        ZStack(alignment: .bottomTrailing) {
            if workspace == model.scratchID {
                Image(systemName: "house")
                    .font(.system(size: 18, weight: .medium))
                    .foregroundStyle(Pc.ink2)
                    .frame(width: 46, height: 46)
                    .background(Pc.well, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
            } else {
                WorkspaceAvatar(name: model.place(workspace), size: 46)
            }
            AgentAvatar(agent: model.executorContact(workspace, task), size: 20)
                .clipShape(Circle())
            .overlay(Circle().stroke(Pc.paper, lineWidth: 2))
            .offset(x: 4, y: 4)
        }
        .frame(width: 50, height: 50, alignment: .topLeading)
        .accessibilityHidden(true)
    }
}

/// A list section's title on paper.
struct ListSection: View {
    var title: String
    var count: Int = 0
    var tone: Tone = .waiting

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            Text(LocalizedStringKey(title)).font(.footnote.weight(.semibold)).foregroundStyle(Pc.ink3)
            if count > 0 {
                Text("\(count)").font(.caption.weight(.semibold).monospacedDigit()).foregroundStyle(tone.color)
            }
            Spacer(minLength: 0)
        }
        .padding(.top, 22)
        .padding(.bottom, 4)
    }
}

/// A hairline between list rows, from the text's edge.
struct RowDivider: View {
    var inset: CGFloat = 62

    var body: some View {
        Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale).padding(.leading, inset)
    }
}

/// A row pressed: 淡墨 behind it.
struct RowPress: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .contentShape(Rectangle())
            .background(configuration.isPressed ? Pc.btn : Color.clear)
    }
}

func dismissKeyboard() {
    UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
}
