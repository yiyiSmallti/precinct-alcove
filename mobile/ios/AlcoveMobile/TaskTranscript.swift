import AlcoveKit
import Foundation
import Observation

/// One task's conversation, folded on the phone the way the desktop folds it.
@MainActor @Observable
final class TaskTranscript {
    let workspaceID: String
    let sessionID: String
    private(set) var rows: [TranscriptRow] = []
    private(set) var title = ""
    private(set) var status = ""
    private(set) var loading = true
    private(set) var loadError: String?
    /// The computer has older entries than those shown.
    private(set) var hasEarlier = false
    private(set) var loadingEarlier = false
    /// When the copy shown was saved on this phone; nil once the computer
    /// has answered.
    private(set) var offlineCopyAt: Date?
    /// Asks the computer for the page before an entry; nil when not connected.
    @ObservationIgnored var fetch: ((_ before: Int) async throws -> TranscriptResponse?)?
    /// Loads the newest entries again; returns once they are in.
    @ObservationIgnored var reload: (() async -> Void)?
    /// Whether calls without a result may still be under way.
    @ObservationIgnored var callsLive: () -> Bool = { false }
    /// The computer's name for exactly what is folded; nil once anything
    /// came after it.
    @ObservationIgnored private(set) var etag: String?
    /// Changed since the phone last saved a copy of it.
    @ObservationIgnored private var unsaved = false
    /// Events may have been missed (reconnect): refetch when the turn ends.
    var gapped = false

    private let fold: TranscriptSession
    @ObservationIgnored private var queued: [(String, JSONValue)] = []
    /// Subagents started while loading, before the fold knows them.
    @ObservationIgnored private var loadingAgents: Set<String> = []
    @ObservationIgnored private var syncScheduled = false
    /// Drops the answers of superseded loads; after a reconnect, lets a
    /// restarted desktop's snapshot in even if its sequence started lower.
    @ObservationIgnored private var loads = TranscriptLoadGate()

    init(workspaceID: String, sessionID: String) {
        self.workspaceID = workspaceID
        self.sessionID = sessionID
        fold = TranscriptSession(id: sessionID)
    }

    /// The entries a reload asks for: as many as are shown.
    var limit: Int { max(TranscriptResponse.page, fold.entries.count) }

    /// Puts the page before the first entry shown above it. Returns once
    /// rows has it, or it could not be had.
    func loadEarlier() async {
        guard hasEarlier, !loadingEarlier, let fetch else { return }
        loadingEarlier = true
        defer { loadingEarlier = false }
        do {
            // The page ends with the first entry shown, to join them there.
            // When the computer no longer has it at hand (the conversation
            // was cut back), only loading it anew shows what is true.
            for _ in 0..<3 {
                let before = fold.start
                guard before > 0, let r = try await fetch(before + 1) else { return }
                while loading { try await Task.sleep(for: .milliseconds(50)) }
                guard r.paged == true, fold.prepend(r.snapshot, at: r.first, alive: callsLive()) else {
                    if before == fold.start { loads.resetForReload(); etag = nil; await reload?() }
                    continue
                }
                etag = nil
                loadError = nil
                sync()
                return
            }
        } catch is CancellationError {
        } catch {
            loadError = error.localizedDescription
        }
    }

    /// Shows what the phone saved, until the computer answers.
    func show(_ copy: SavedConversation) {
        guard rows.isEmpty else { return }
        fold.restore(copy.snapshot, at: copy.start)
        etag = copy.etag
        offlineCopyAt = copy.savedAt
        loading = false
        loads.resetForReload() // The computer's answer replaces it whatever its seq.
        sync()
        unsaved = false
    }

    /// What to save of it for reading offline; nil when that is saved.
    func copy(of key: Data) -> SavedConversation? {
        guard unsaved, !loading, offlineCopyAt == nil, !rows.isEmpty else { return nil }
        unsaved = false
        let kept = fold.saved(limit: .max)
        return SavedConversation(publicKey: key, savedAt: Date(), workspace: workspaceID, session: sessionID,
                                 snapshot: kept.snapshot, start: kept.at, etag: etag)
    }

    func saveAgain() { unsaved = true }

    var running: Bool {
        status == "running" || rows.contains { $0.streaming || $0.busy }
    }

    func resetForReload() {
        loads.resetForReload()
    }

    /// Starts a load; its token goes with its answer.
    func beginLoad() -> Int {
        loading = true
        loadError = nil
        return loads.begin()
    }

    /// Whether the load of token is still the newest: a later one's answer
    /// is the one to take, even if this one's comes last.
    func isCurrentLoad(_ token: Int) -> Bool { loads.current(token) }

    /// saved is what the computer answered, its entries from at on; nil when
    /// it has none. unchanged: what is shown is still its answer.
    func finishLoad(_ token: Int, saved: TranscriptSnapshot?, at: Int = 0, etag tag: String? = nil, unchanged: Bool = false,
                    buffered: [(String, JSONValue)], status liveStatus: String?, alive: Bool = false) {
        // Keep what is shown unless the desktop's copy is at least as new:
        // mid-turn it is the previous turn's, and what was heard since
        // before this load is in neither buffered nor queued.
        guard let replace = loads.answer(token, seq: unchanged ? fold.lastSeq : saved?.seq, shown: fold.lastSeq) else { return }
        if let saved, replace, !unchanged {
            fold.restore(saved, alive: TranscriptSession.callsLive(alive: alive, status: liveStatus), at: at)
            etag = tag
        }
        for (m, p) in buffered + queued where fold.apply(method: m, params: p) { etag = nil }
        offlineCopyAt = nil
        queued = []
        loadingAgents = []
        // The app's status is corrected by each snapshot; the
        // fold's may predate a turn that ended while away.
        if let liveStatus { fold.status = liveStatus }
        loading = false
        sync()
        // Opened or refolded mid-turn: the start of the turn may be missing
        // until the desktop saves it at the end.
        gapped = running
    }

    func applyTerminalSnapshot(_ snap: TranscriptSnapshot, alive: Bool, status liveStatus: String) {
        if loads.pushed(seq: snap.seq, shown: fold.lastSeq, empty: rows.isEmpty) {
            fold.restore(snap, alive: TranscriptSession.callsLive(alive: alive, status: liveStatus))
            etag = nil
        }
        offlineCopyAt = nil
        fold.status = liveStatus
        loading = false
        loadError = nil
        sync()
    }

    func applyTerminalStatus(_ liveStatus: String, alive: Bool) {
        fold.status = liveStatus
        if !TranscriptSession.callsLive(alive: alive, status: liveStatus) { if fold.stopped(alive: alive) { etag = nil } }
        sync()
    }

    func failLoad(_ token: Int, _ message: String) {
        guard loads.current(token) else { return }
        loadError = message
        loading = false
        for (m, p) in queued where fold.apply(method: m, params: p) { etag = nil }
        queued = []
        loadingAgents = []
        sync()
    }

    /// Folds one live event; true if it was this task's.
    @discardableResult
    func receive(_ method: String, _ params: JSONValue) -> Bool {
        if loading {
            guard claims(method, params) else { return false }
            queued.append((method, params))
            return true
        }
        guard fold.apply(method: method, params: params) else { return false }
        etag = nil
        scheduleSync(immediate: method != "session.live")
        return true
    }

    /// Whether a notification heard while loading is this conversation's:
    /// its session's, or a subagent's it started (whose lifecycle carries
    /// parent and child, not sessionId) and that subagent's progress.
    private func claims(_ method: String, _ params: JSONValue) -> Bool {
        let ours = { (sid: String) in sid == self.sessionID || self.loadingAgents.contains(sid) || self.fold.hasAgent(sid) }
        if method == "subagent.started" || method == "subagent.finished" {
            let child = params["childSessionId"].string
            guard ours(params["parentSessionId"].string) || ours(child) else { return false }
            if method == "subagent.started" { loadingAgents.insert(child) }
            return true
        }
        return ours(TranscriptSession.sessionOf(params))
    }

    func exited() {
        if fold.exited() { etag = nil; sync() }
    }

    /// Whether the conversation or one of its running subagents is on
    /// runtimeID.
    func runs(on runtimeID: String, _ statuses: SessionStatuses) -> Bool {
        statuses.runs(sessionID, on: runtimeID) || fold.runningAgents.contains { statuses.runs($0, on: runtimeID) }
    }

    /// The session stopped without its turn's end reaching the phone.
    func stopped() {
        if fold.stopped() { etag = nil; sync() }
    }

    /// Streaming chunks arrive many times a second; redraw at most ~20 fps.
    private func scheduleSync(immediate: Bool) {
        if immediate { sync(); return }
        guard !syncScheduled else { return }
        syncScheduled = true
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) { [weak self] in
            MainActor.assumeIsolated { self?.sync() }
        }
    }

    private func sync() {
        syncScheduled = false
        unsaved = true
        rows = fold.rows
        hasEarlier = fold.start > 0
        title = fold.title
        status = fold.status
    }
}
