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
    var id: String { kind }
}

extension AppModel {
    /// An agent's key from a runtime kind, as the desktop reads it: Index's
    /// for her own, "-native" dropped, claude-code as claude.
    static func agentKey(kind: String) -> String {
        var k = kind.lowercased()
        if k.isEmpty || k == "dsh" || k == Permission.indexKind { return Permission.indexKind }
        if k.hasSuffix("-native") { k.removeLast("-native".count) }
        if k == "claude-code" { k = "claude" }
        return k
    }

    /// Who runs a conversation, by key: a terminal session by its program,
    /// anything else by its runtime.
    func agentKey(_ ws: String, _ t: TaskMeta) -> String {
        if isTerminal(ws, t.id) {
            let program = terminalInfo(t.id)?.program ?? t.terminal?.program ?? "shell"
            return program.isEmpty ? "shell" : program
        }
        return Self.agentKey(kind: t.runtimeKind)
    }

    /// Index, the desktop's other ready runtimes, and the programs of its
    /// terminal sessions, once each.
    var agentContacts: [AgentContact] {
        var list = [AgentContact(kind: Permission.indexKind, title: agentName,
                                 runtime: providers.contains { $0.kind == Permission.indexKind } ? Permission.indexKind : "")]
        var seen: Set<String> = [Permission.indexKind]
        for p in providers where p.kind != "terminal" {
            let key = Self.agentKey(kind: p.kind)
            guard seen.insert(key).inserted else { continue }
            list.append(AgentContact(kind: key, title: p.title, runtime: p.kind))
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
    func contact(for key: String) -> AgentContact {
        agentContacts.first { $0.kind == key } ?? AgentContact(kind: key, title: runtimeTitle(key), runtime: nil)
    }

    /// The conversations an agent ran, newest first, across workspaces.
    func conversations(by key: String) -> [(workspace: String, task: TaskMeta)] {
        recentConversations(limit: .max).filter { agentKey($0.workspace, $0.task) == key }
    }

    /// The runtime a new conversation with an agent asks for.
    func newKind(for key: String) -> String { contact(for: key).runtime ?? "" }
}

/// An agent's picture, as the desktop draws it: Index's portrait in a
/// circle, a runtime's or a terminal program's logo on a white tile, a
/// terminal for a shell, and a grey tile with the initial for the rest.
/// The logos are the desktop's (internal/shell/agent-logos, sources in its
/// SOURCES.md).
struct AgentAvatar: View {
    var agent: AgentContact
    var size: CGFloat = 46

    var body: some View {
        Group {
            if agent.kind == Permission.indexKind {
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
