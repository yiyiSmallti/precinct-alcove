import AlcoveKit
import SwiftUI

/// The three tabs of the phone after pairing.
enum MainTab: Hashable {
    case chat, contacts, inbox
}

/// Where the phone is: the tab on screen, each tab's stack, and the new
/// conversation being written. Every conversation opens on 对话's stack, so
/// one conversation (and its terminal watch) is never on screen twice.
@Observable
final class Navigator {
    var tab: MainTab = .chat
    var chat: [Route] = []
    var contacts: [Route] = []
    var inbox: [Route] = []
    /// Where a new conversation on 对话 goes and who does it.
    var target = NewTarget()
    /// The question being answered, over whichever tab asked it.
    var answering: PendingQuestion?

    /// Opens a conversation on 对话.
    func open(_ ws: String, _ sid: String) {
        let c = OpenConversation(workspace: ws, session: sid)
        dismissKeyboard()
        if chat != [.conversation(c)] { chat = [.conversation(c)] }
        tab = .chat
    }

    /// A new conversation on 对话, in a project (nil: the default folder)
    /// and by a runtime ("" : the desktop's default).
    func startNew(in ws: String?, kind: String = "") {
        target = NewTarget(workspace: ws, kind: kind)
        chat = []
        tab = .chat
    }

    /// Back to the top of every tab, as on another desktop.
    func reset() {
        chat = []
        contacts = []
        inbox = []
        target = NewTarget()
        answering = nil
    }

    /// Drops the pages of projects that are gone, and their conversations.
    func forget(missing ids: [String]) {
        let keep: (Route) -> Bool = { r in
            switch r {
            case .conversation(let c): return ids.contains(c.workspace)
            case .project(let w): return ids.contains(w)
            default: return true
            }
        }
        if !chat.allSatisfy(keep) { chat = Array(chat.prefix { keep($0) }) }
        if !contacts.allSatisfy(keep) { contacts = Array(contacts.prefix { keep($0) }) }
        if !inbox.allSatisfy(keep) { inbox = Array(inbox.prefix { keep($0) }) }
        if let ws = target.workspace, !ids.contains(ws) { target.workspace = nil }
    }
}

/// 对话, 通讯录 and 待办 under a tab bar: Liquid Glass on iOS 26 and later,
/// the system's translucent bar before.
struct MainTabs: View {
    @Environment(AppModel.self) private var model
    @State private var nav = Navigator()

    var body: some View {
        @Bindable var nav = nav
        TabView(selection: $nav.tab) {
            ChatTab()
                .tabItem { Label("对话", systemImage: "bubble.left.and.bubble.right") }
                .tag(MainTab.chat)
            ContactsTab()
                .tabItem { Label("通讯录", systemImage: "person.2") }
                .tag(MainTab.contacts)
            InboxTab()
                .tabItem { Label("待办", systemImage: "tray.full") }
                .tag(MainTab.inbox)
                .badge(model.waitingCount)
        }
        .glassTabBar()
        .environment(nav)
        .noticeBanner()
        .sheet(item: $nav.answering) { q in QuestionSheet(question: q) }
        .onChange(of: model.activeID) { nav.reset() }
        .onChange(of: model.workspaces.map(\.id)) { _, ids in
            // A project removed (here or on the desktop) takes its
            // conversations with it.
            nav.forget(missing: ids)
        }
        .onChange(of: nav.tab) { dismissKeyboard() }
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
    func waitLabel(_ sessionID: String) -> String? {
        if approvals.contains(where: { $0.request.sessionId == sessionID }) { return "待确认" }
        if questions.contains(where: { $0.request.sessionId == sessionID }) { return "待回答" }
        if terminalInfo(sessionID)?.needsTerminal == true { return "终端等待" }
        return nil
    }

    /// Who runs a conversation: Index, a runtime, or a terminal program.
    func agentTitle(_ ws: String, _ t: TaskMeta) -> String {
        if isTerminal(ws, t.id) { return terminalTitle(ws, t.id) }
        let kind = t.runtimeKind
        return kind == "dsh" || kind == Permission.indexKind ? agentName : runtimeTitle(kind)
    }
}

/// The pages a tab's stack pushes.
struct RouteDestination: View {
    var route: Route
    @Binding var path: [Route]

    var body: some View {
        switch route {
        case .settings: SettingsView(path: $path)
        case .pair: PairView()
        case .conversation(let c): ConversationPage(conversation: c, path: $path)
        case .project(let id): ProjectPage(workspace: id, path: $path)
        case .agent(let kind): AgentPage(kind: kind)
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

    var body: some View {
        let running = model.isRunning(task.id)
        let wait = model.waitLabel(task.id)
        HStack(spacing: 12) {
            ChatAvatar(workspace: workspace, task: task)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(task.title.isEmpty ? "新会话" : task.title)
                        .font(.body.weight(.medium))
                        .foregroundStyle(Pc.ink)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    Text(running ? "进行中" : When.ago(task.updatedAt))
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(running ? Pc.accent : Pc.ink3)
                }
                HStack(spacing: 6) {
                    Text(subtitle).font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                    Spacer(minLength: 4)
                    if let wait {
                        StatusChip(text: wait, tone: .waiting)
                    } else if running {
                        StatusMark(tone: .running, size: 12)
                    }
                }
            }
        }
        .padding(.vertical, 10)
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
            Group {
                if task.isTerminal {
                    Image(systemName: "terminal").font(.system(size: 9, weight: .bold)).foregroundStyle(Pc.termInk)
                        .frame(width: 20, height: 20)
                        .background(Pc.term, in: Circle())
                } else if task.runtimeKind == "dsh" || task.isIndex {
                    IndexMark(phase: .idle, size: 18)
                        .frame(width: 20, height: 20)
                        .background(Pc.paper, in: Circle())
                } else {
                    Text(String(model.runtimeTitle(task.runtimeKind).prefix(1)))
                        .font(.system(size: 10, weight: .bold))
                        .foregroundStyle(Pc.onAccent)
                        .frame(width: 20, height: 20)
                        .background(Pc.accent, in: Circle())
                }
            }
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
            Text(title).font(.footnote.weight(.semibold)).foregroundStyle(Pc.ink3)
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
