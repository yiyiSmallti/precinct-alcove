import AlcoveKit
import Foundation

/// The snapshot as the pages read it.
extension AppModel {
    /// The agent's name from the desktop's SOUL.md (Index unless renamed).
    var agentName: String {
        let n = snapshot?.soul?.name.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return n.isEmpty ? "Index" : n
    }

    /// The workspace of conversations outside a project (最近会话).
    /// The desktop's default folder; nil when it has none (an empty id).
    var scratchID: String? { snapshot?.scratchId.flatMap { $0.isEmpty ? nil : $0 } }

    /// The workspaces but 最近会话's, by name.
    var projects: [Workspace] { workspaces.filter { $0.id != scratchID } }

    /// Conversations running now, newest first, across all workspaces.
    var runningConversations: [(workspace: String, task: TaskMeta)] {
        guard let snap = snapshot else { return [] }
        return snap.tasks.flatMap { ws, ts in ts.filter { isRunning($0.id) }.map { (ws, $0) } }
            .sorted { ($0.task.updatedAt ?? .distantPast) > ($1.task.updatedAt ?? .distantPast) }
    }

    /// The conversations that moved last, across all workspaces: running
    /// ones first, then by when they last moved.
    func recentConversations(limit: Int, botID: String? = nil) -> [(workspace: String, task: TaskMeta)] {
        guard let snap = snapshot else { return [] }
        let all = snap.tasks.flatMap { ws, ts in
            ts.lazy.filter { botID == nil || $0.botId == botID }.map { (workspace: ws, task: $0) }
        }
        return Array(all.sorted { a, b in
            let ra = isRunning(a.task.id), rb = isRunning(b.task.id)
            if ra != rb { return ra }
            return (a.task.updatedAt ?? .distantPast) > (b.task.updatedAt ?? .distantPast)
        }.prefix(limit))
    }

    /// Where a conversation is, as the phone names it.
    func place(_ ws: String) -> String {
        ws == scratchID ? String(localized: "默认文件夹") : workspace(ws)?.name ?? ""
    }

    /// Whether a conversation waits on the user (an approval, a question, or
    /// a terminal session waiting on TUI input).
    func waiting(_ sessionID: String) -> Bool {
        approvals.contains { $0.request.sessionId == sessionID }
            || questions.contains { $0.request.sessionId == sessionID }
            || terminalInfos[sessionID]?.needsTerminal == true
    }

    func terminalInfo(_ sessionID: String) -> TerminalSessionInfo? {
        terminalInfos[sessionID]
    }

    func isTerminal(_ ws: String, _ sessionID: String) -> Bool {
        task(ws, sessionID)?.isTerminal == true || terminalInfos[sessionID] != nil
    }

    func terminalTitle(_ ws: String, _ sessionID: String) -> String {
        if let info = terminalInfos[sessionID] { return info.programTitle }
        if let meta = task(ws, sessionID)?.terminal { return meta.programTitle }
        return String(localized: "终端")
    }

    var workspaces: [Workspace] {
        guard let snap = snapshot else { return [] }
        // 最近会话 (tasks outside a project) first, then the rest by name.
        return snap.workspaces.sorted { a, b in
            if (a.id == snap.scratchId) != (b.id == snap.scratchId) { return a.id == snap.scratchId }
            return a.name.localizedStandardCompare(b.name) == .orderedAscending
        }
    }

    func workspace(_ id: String) -> Workspace? { snapshot?.workspaces.first { $0.id == id } }

    func tasks(in ws: String) -> [TaskMeta] {
        (snapshot?.tasks[ws] ?? []).sorted { ($0.updatedAt ?? .distantPast) > ($1.updatedAt ?? .distantPast) }
    }

    func task(_ ws: String, _ id: String) -> TaskMeta? { snapshot?.tasks[ws]?.first { $0.id == id } }

    func isRunning(_ sessionID: String) -> Bool {
        if let info = terminalInfos[sessionID] {
            return info.status == "running"
        }
        return transcripts[sessionID]?.running ?? (statuses[sessionID] == "running")
    }

    var runtimes: [RuntimeInfo] { snapshot?.runningRuntimes ?? [] }

    var providers: [RuntimeProvider] { (snapshot?.availableRuntimes ?? []).filter { $0.ready } }

    /// The workspace a runtime works in, by its directory.
    func workspace(of r: RuntimeInfo) -> Workspace? {
        snapshot?.workspaces.first { $0.dir == r.key.Cwd } ?? snapshot?.workspaces.first { r.key.Cwd.hasPrefix($0.dir + "/") }
    }

    /// The line under Index's row: the last of her conversation (its files
    /// named, as in its bubble), or a standing line before any was read.
    func butlerLine(_ last: BotMessage?) -> String {
        guard let last else { return String(localized: "随时吩咐，在电脑上替你做事") }
        var text = last.shownText
        if let title = last.card?.title, !title.isEmpty { text = text.isEmpty ? title : "\(title) · \(text)" }
        if text.isEmpty { return String(localized: "（卡片消息）") }
        return last.from == "me" ? String(localized: "你：\(text)") : text
    }

    /// The runtime's name as the phone shows it: the built-in executor by its
    /// kind (legacy dsh too), never a title an older desktop calls "Index".
    func runtimeTitle(_ kind: String) -> String {
        if Permission.isBuiltinExecutor(kind) { return String(localized: "内置执行者") }
        return snapshot?.availableRuntimes?.first { $0.kind == kind }?.title ?? kind
    }
}
