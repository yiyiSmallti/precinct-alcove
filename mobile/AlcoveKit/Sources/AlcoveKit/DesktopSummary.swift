import Foundation

public struct DesktopSummary: Sendable {
    public let projects, tasks, running, waiting: Int

    public init(_ snapshot: RemoteSnapshot, terminals: [TerminalSessionInfo]? = nil) {
        let sessions = terminals ?? snapshot.terminalSessions ?? []
        projects = snapshot.workspaces.count
        tasks = snapshot.tasks.values.reduce(0) { $0 + $1.count }
        var active = Set((snapshot.runningRuntimes ?? []).flatMap(\.running))
        active.formUnion(sessions.filter { $0.status == "running" }.map(\.sessionId))
        running = active.count
        waiting = (snapshot.pendingApprovals ?? []).count + (snapshot.pendingQuestions ?? []).count
            + snapshot.panelTasks.filter(\.waitsOnUser).count
            + Set(sessions.filter { $0.needsTerminal == true }.map(\.sessionId)).count
    }
}
