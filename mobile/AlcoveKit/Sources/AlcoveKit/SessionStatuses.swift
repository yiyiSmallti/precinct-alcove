import Foundation

/// Which of the desktop's sessions run, as the phone knows it: the status
/// notifications as they come, corrected by each snapshot for the ones
/// nobody heard (a turn that ended while the phone was away, a runtime
/// that exited mid-turn and could not say so).
public struct SessionStatuses: Sendable {
    public private(set) var all: [String: String] = [:]
    /// When each session's status last came, on clock.
    private var heard: [String: Int] = [:]
    private var clock = 0
    /// The runtime each session last ran on (its events say, and so do
    /// snapshots): a runtime that exits ends only its own sessions.
    private var runtimes: [String: String] = [:]

    public init() {}

    public subscript(_ sessionID: String) -> String? { all[sessionID] }

    /// Records a session.status notification.
    public mutating func note(_ sessionID: String, _ status: String) {
        clock += 1
        heard[sessionID] = clock
        all[sessionID] = status
    }

    /// Records the runtime an event of sessionID came from.
    public mutating func ran(_ sessionID: String, on runtimeID: String) {
        if !sessionID.isEmpty, !runtimeID.isEmpty { runtimes[sessionID] = runtimeID }
    }

    /// Whether sessionID last ran on runtimeID.
    public func runs(_ sessionID: String, on runtimeID: String) -> Bool {
        !runtimeID.isEmpty && runtimes[sessionID] == runtimeID
    }

    /// Take it just before asking for a snapshot; pass it to reconcile.
    public var mark: Int { clock }

    /// Corrects the statuses by a snapshot asked for at mark: a session
    /// none of the runtimes runs has stopped, one they run has started.
    /// A status heard since mark is newer than the snapshot and stays.
    /// Returns the sessions that stopped unheard.
    @discardableResult
    public mutating func reconcile(_ snap: RemoteSnapshot, mark: Int) -> [String] {
        for r in snap.runningRuntimes ?? [] {
            for sid in r.running { ran(sid, on: r.id) }
        }
        var running = Set((snap.runningRuntimes ?? []).flatMap(\.running))
        for ts in snap.terminalSessions ?? [] where ts.status == "running" {
            running.insert(ts.sessionId)
        }
        var stopped: [String] = []
        for (sid, st) in all where st == "running" && !running.contains(sid) && (heard[sid] ?? 0) <= mark {
            all[sid] = "idle"
            stopped.append(sid)
        }
        for sid in running where (heard[sid] ?? 0) <= mark { all[sid] = "running" }
        return stopped
    }
}
