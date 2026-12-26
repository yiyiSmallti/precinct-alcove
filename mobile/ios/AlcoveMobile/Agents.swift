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
