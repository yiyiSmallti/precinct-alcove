import Foundation

/// Folds a runtime session's notifications into the conversation the phone
/// draws. A port of internal/runtime/events (events.Session): user messages,
/// replies and reasoning streamed in from live chunks and then replaced by the
/// final message, tool calls with their running output and results, context
/// compactions, subagents, and how each turn ended. The desktop pushes the
/// same raw notifications it folds itself (remote.event), so both sides show
/// the same thing. Not thread-safe: apply events on one thread.
public final class TranscriptEntry {
    public enum Kind: String, Sendable {
        case user, assistant, reasoning, tool, notice, compaction
        /// The runtime switched the session's permission mode itself (a
        /// plan approved in plan mode); unlike a notice the turn goes on.
        case mode
    }

    public fileprivate(set) var key = 0
    /// The desktop's id of a saved entry; nil for one folded here.
    public fileprivate(set) var uid: String?
    public var kind: Kind
    public var text = ""
    public var streaming = false
    public var toolName = ""
    public var args = ""
    public var result = ""
    public var isError = false
    public var done = false
    public var output = ""
    public var agent = ""
    public var agentStatus = ""
    public var agentSteps = 0
    public var agentTool = ""
    public var agentArgs = ""
    public var agentResult = ""

    init(kind: Kind, text: String = "") {
        self.kind = kind
        self.text = text
    }

    public var busy: Bool { kind == .tool && (!done || agentStatus == "running") }
}

/// A value copy of an entry for views.
public struct TranscriptRow: Identifiable, Equatable, Sendable {
    public var id: Int
    public var kind: TranscriptEntry.Kind
    public var text: String
    public var streaming: Bool
    public var toolName: String
    public var args: String
    public var result: String
    public var isError: Bool
    public var done: Bool
    public var output: String
    public var agent: String
    public var agentStatus: String
    public var agentSteps: Int
    public var agentTool: String
    public var agentResult: String

    public var busy: Bool { kind == .tool && (!done || agentStatus == "running") }
}

public final class TranscriptSession {
    public let id: String
    public var title = ""
    /// running | idle | …
    public var status = ""
    /// Tokens the conversation took as of the latest reply.
    public var context = 0
    public private(set) var entries: [TranscriptEntry] = []
    /// Tool calls and subagents that finished (they may have changed files).
    public private(set) var finished = 0

    private var tools: [String: TranscriptEntry] = [:]
    private var live: [String: TranscriptEntry] = [:]
    private var think: [String: TranscriptEntry] = [:]
    private var calls: [String: TranscriptEntry] = [:]
    private var attempts: [String: String] = [:]
    private var settled: Set<String> = []
    private var compactions: [String: TranscriptEntry] = [:]
    private var closed: Set<String> = []
    private var compactCall: [String: Int] = [:]
    private var seq = -1
    /// The seq of the saved transcript restored last: events up to it are
    /// already among the entries.
    private var savedSeq = -1
    /// Calls the restored transcript has; their streamed copies are not
    /// shown again.
    private var savedCalls: Set<String> = []
    /// The restored calls, for what is still heard of them.
    private var restoredCalls: [String: TranscriptEntry] = [:]
    /// Streamed calls (turn/step/index) not shown again.
    private var skipped: Set<String> = []
    /// Results of calls on a page not loaded yet.
    private var early: [String: (result: String, isError: Bool)] = [:]
    /// Where the entries begin in the conversation: more than 0 when only
    /// its newest pages were loaded.
    public private(set) var start = 0
    private var next = 0
    private var agents: [String: TranscriptEntry] = [:]
    private var agentCalls: Set<String> = []

    static let outputMax = 32 << 10

    public init(id: String) { self.id = id }

    public var running: Bool { status == "running" }

    /// The newest persisted event folded in; a saved transcript with a
    /// lower seq is older than what is shown.
    public var lastSeq: Int { seq }

    public var rows: [TranscriptRow] {
        entries.map {
            TranscriptRow(id: $0.key, kind: $0.kind, text: $0.text, streaming: $0.streaming, toolName: $0.toolName,
                          args: $0.args, result: $0.result, isError: $0.isError, done: $0.done, output: $0.output,
                          agent: $0.agent, agentStatus: $0.agentStatus, agentSteps: $0.agentSteps,
                          agentTool: $0.agentTool, agentResult: $0.agentResult)
        }
    }

    private func reset() {
        entries = []
        next = 0
        seq = -1
        savedSeq = -1
        savedCalls = []; restoredCalls = [:]; skipped = []; early = [:]
        start = 0
        tools = [:]; live = [:]; think = [:]; calls = [:]
        attempts = [:]; settled = []
        compactions = [:]; closed = []; compactCall = [:]
        agents = [:]; agentCalls = []
    }

    /// The session a runtime notification is about, or "".
    public static func sessionOf(_ params: JSONValue) -> String { params["sessionId"].string }

    /// Marks running subagents stopped: their runtime is gone.
    @discardableResult
    public func exited() -> Bool {
        var any = false
        for e in entries where !e.agent.isEmpty && e.agentStatus == "running" {
            e.agentStatus = "stopped"; e.agentTool = ""; e.agentArgs = ""; any = true
        }
        return any
    }

    static let exited = "没有结果（运行时已退出）"
    static let interrupted = "没有结果（这一轮已中断）"

    /// The session stopped without its turn's end reaching the phone (its
    /// runtime exited, or the phone was away): nothing streams any more and
    /// a call without a result never gets one, as the saved copy shows it.
    /// alive is set when the program still runs and only its turn ended.
    @discardableResult
    public func stopped(alive: Bool = false) -> Bool {
        var changed = false
        if status == "running" { status = "idle"; changed = true }
        for en in Array(live.values) + Array(think.values) { en.streaming = false; changed = true }
        live = [:]; think = [:]
        for en in calls.values { dropCall(en); changed = true } // never made
        calls = [:]
        for (cid, en) in compactions where !closed.contains(cid) {
            en.streaming = false
            closed.insert(cid)
            changed = true
        }
        for e in entries where e.kind == .tool && !e.done {
            e.done = true
            e.isError = true
            if e.result.isEmpty { e.result = alive ? Self.interrupted : Self.exited }
            changed = true
        }
        return changed
    }

    /// Whether the conversation shows as running: its status, or a reply
    /// still streaming or a call or subagent not finished.
    public var busy: Bool { running || entries.contains { $0.streaming || $0.busy } }

    /// Whether a subagent session's notifications belong to this one.
    public func hasAgent(_ sessionID: String) -> Bool { agents[sessionID] != nil }

    /// The sessions of the subagents still running.
    public var runningAgents: [String] {
        entries.filter { !$0.agent.isEmpty && $0.agentStatus == "running" }.map(\.agent)
    }

    public var agentsRunning: Int { entries.filter { !$0.agent.isEmpty && $0.agentStatus == "running" }.count }

    /// Folds one runtime notification and reports whether anything visible
    /// changed. Other sessions' notifications are ignored.
    @discardableResult
    public func apply(method: String, params: JSONValue) -> Bool {
        if method == "subagent.started" || method == "subagent.finished" {
            return applySubagent(method, params)
        }
        let sid = params["sessionId"].string
        if sid != id {
            if let a = agents[sid], method == "session.event" {
                return applyAgentEvent(a, sid, params["event"])
            }
            return false
        }
        switch method {
        case "session.live":
            return applyLive(params)
        case "session.status":
            let st = params["status"].string
            if st == status { return false }
            status = st
            return true
        case "session.event":
            return applyEvent(params["event"])
        default:
            return false
        }
    }

    private func applyEvent(_ e: JSONValue) -> Bool {
        let type = field(e, "type").string
        if type != "assistant/live-chunk" {
            let s = field(e, "seq").double ?? 0
            let n = Int(s)
            if Double(n) == s {
                if n <= seq { return n <= savedSeq && settleSaved(type, field(e, "data")) }
                seq = n
            }
        }
        let data = field(e, "data")
        switch type {
        case "user/message":
            let kind = field(field(data, "source"), "kind").string
            guard data.isObject, kind == "user" || kind == "plugin" else { return false }
            add(TranscriptEntry(kind: .user, text: textOf(field(data, "content"))))
            return true
        case "assistant/live-chunk":
            guard data.isObject else { return false }
            return liveChunk(field(data, "turn").int, field(data, "step").int, field(data, "chunk"))
        case "assistant/message":
            guard data.isObject else { return false }
            let u = field(data, "usage")
            if u.isObject {
                context = field(u, "inputTokens").int + field(u, "cacheReadTokens").int
                    + field(u, "cacheWriteTokens").int + field(u, "outputTokens").int
            }
            let prefix = stepPrefix(field(data, "turn").int, field(data, "step").int)
            settled.insert(prefix)
            attempts[prefix] = nil
            var thinks = dropStreamed(&think, prefix)
            var liveTexts = dropStreamed(&live, prefix)
            var callList = dropStreamed(&calls, prefix)
            // Entries follow the final message's block order: streamed text
            // keeps its place, every other block goes right after the
            // previous one (or before the first remaining streamed text).
            var prev: TranscriptEntry?
            func place(_ en: TranscriptEntry) {
                if let p = prev { moveAfter(p, en) } else if let first = liveTexts.first { moveBefore(first, en) }
                prev = en
            }
            for b in field(field(data, "message"), "content").array {
                switch field(b, "type").string {
                case "text":
                    let t = field(b, "text").string
                    if t.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { continue }
                    if !liveTexts.isEmpty {
                        let en = liveTexts.removeFirst()
                        en.text = t; en.streaming = false
                        prev = en
                        continue
                    }
                    let en = TranscriptEntry(kind: .assistant, text: t)
                    add(en)
                    place(en)
                case "reasoning":
                    let t = field(b, "text").string
                    if t.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { continue }
                    if !thinks.isEmpty {
                        let en = thinks.removeFirst()
                        en.text = t
                        prev = en
                        continue
                    }
                    let en = TranscriptEntry(kind: .reasoning, text: t)
                    add(en)
                    place(en)
                case "tool-call":
                    let t = tool(field(b, "id").string, field(b, "name").string, field(b, "arguments").string)
                    t.streaming = false
                    callList.removeAll { $0 === t }
                    place(t)
                default:
                    break
                }
            }
            for en in liveTexts { remove(en) } // streamed text the final message no longer has
            for en in callList { dropCall(en) } // a call the final message does not make
            return true
        case "tool/call":
            let callID = field(data, "callId").string
            guard !callID.isEmpty else { return false }
            tool(callID, field(data, "name").string, field(data, "arguments").string)
            return true
        case "tool/result":
            let m = field(data, "message")
            let callID = field(m, "toolCallId").string
            guard !callID.isEmpty else { return false }
            if isEarlier(callID) {
                early[callID] = (textOf(field(m, "content")), field(m, "isError").bool)
                finished += 1
                return false
            }
            let t = tool(callID, "", "")
            if !t.done { finished += 1 }
            t.result = textOf(field(m, "content"))
            t.isError = field(m, "isError").bool
            t.done = true
            t.output = ""
            if let agentID = startedAgent(t.result), !t.isError { link(t, agentID) }
            return true
        case "turn/end":
            let reason = field(data, "reason")
            for (_, en) in live { en.streaming = false }
            live = [:]
            for (_, en) in think { en.streaming = false }
            think = [:]
            for (_, en) in calls { dropCall(en) } // never made: the turn ended while it was written
            calls = [:]
            for (cid, en) in compactions where !closed.contains(cid) {
                en.streaming = false
                closed.insert(cid)
            }
            let kind = field(reason, "kind").string
            if kind.isEmpty || kind == "completed" { return true }
            let en = TranscriptEntry(kind: .notice, text: Self.notice(reason))
            en.isError = kind == "error"
            add(en)
            return true
        case "compaction/start":
            compaction(field(data, "compactionId").string)
            return true
        case "compaction/summary":
            guard data.isObject else { return false }
            let cid = field(data, "compactionId").string
            let en = compaction(cid)
            en.text = textOf(field(data, "summary"))
            closed.insert(cid)
            return true
        case "compaction/end":
            let cid = field(data, "compactionId").string
            let en = compaction(cid)
            en.streaming = false
            closed.insert(cid)
            let err = field(data, "error")
            if !err.isNull {
                en.isError = true
                en.result = Self.firstMessage(err)
                if en.result.isEmpty, let b = try? JSONEncoder().encode(err) { en.result = String(decoding: b, as: UTF8.self) }
            }
            return true
        case "session/permission-mode":
            let m = field(data, "mode").string
            guard !m.isEmpty else { return false }
            var text = "切到「\(Permission.label(m))」"
            if field(data, "reason").string == "plan-approved" { text = "计划已批准，" + text }
            add(TranscriptEntry(kind: .mode, text: text))
            return true
        case "session/title":
            let t = field(data, "title").string
            guard data.isObject, t != title else { return false }
            title = t
            return true
        default:
            return false
        }
    }

    /// An event the restored transcript already has. What streamed for it
    /// before the restore (a reply, a call and its output, a compaction
    /// summary, as when a finished conversation's buffered notifications
    /// are folded after its saved copy) duplicates a restored entry: it
    /// goes, and its late chunks are ignored.
    private func settleSaved(_ type: String, _ data: JSONValue) -> Bool {
        var changed = false
        func discard(_ en: TranscriptEntry) {
            if entries.contains(where: { $0 === en }) { remove(en); changed = true }
        }
        func savedCall(_ id: String) {
            if id.isEmpty { return }
            savedCalls.insert(id)
            if let t = tools[id], t !== restoredCalls[id] { discard(t); dropCall(t) }
        }
        func savedCompaction(_ cid: String, closing: Bool) {
            if let en = compactions[cid] {
                discard(en)
            } else {
                compactions[cid] = TranscriptEntry(kind: .compaction) // stands for the restored one, unshown
            }
            if closing { closed.insert(cid) }
        }
        switch type {
        case "assistant/message":
            let prefix = stepPrefix(field(data, "turn").int, field(data, "step").int)
            settled.insert(prefix)
            attempts[prefix] = nil
            changed = dropAttempt(prefix)
            for b in field(field(data, "message"), "content").array where field(b, "type").string == "tool-call" {
                savedCall(field(b, "id").string)
            }
        case "tool/call":
            savedCall(field(data, "callId").string)
        case "tool/result":
            savedCall(field(field(data, "message"), "toolCallId").string)
        case "turn/end":
            for en in Array(live.values) + Array(think.values) { discard(en) }
            for en in calls.values { discard(en); dropCall(en) }
            live = [:]; think = [:]; calls = [:]
            for (cid, en) in compactions where !closed.contains(cid) {
                discard(en)
                closed.insert(cid)
            }
        case "compaction/start":
            savedCompaction(field(data, "compactionId").string, closing: false)
        case "compaction/summary", "compaction/end":
            savedCompaction(field(data, "compactionId").string, closing: true)
        default:
            break
        }
        return changed
    }

    private func add(_ en: TranscriptEntry) {
        next += 1
        en.key = next
        entries.append(en)
    }

    private func remove(_ en: TranscriptEntry) {
        entries.removeAll { $0 === en }
    }

    private func moveAfter(_ at: TranscriptEntry, _ en: TranscriptEntry) {
        if at === en { return }
        remove(en)
        if let i = entries.firstIndex(where: { $0 === at }) {
            entries.insert(en, at: i + 1)
        } else {
            entries.append(en)
        }
    }

    private func moveBefore(_ at: TranscriptEntry, _ en: TranscriptEntry) {
        if at === en { return }
        remove(en)
        if let i = entries.firstIndex(where: { $0 === at }) {
            entries.insert(en, at: i)
        } else {
            entries.append(en)
        }
    }

    private func stream(_ m: inout [String: TranscriptEntry], _ key: String, _ kind: TranscriptEntry.Kind, _ text: String) {
        let en: TranscriptEntry
        if let e = m[key] {
            en = e
        } else {
            en = TranscriptEntry(kind: kind)
            en.streaming = true
            add(en)
            m[key] = en
        }
        en.text += text
    }

    /// Forgets the streamed entries of one turn/step; returns them in display order.
    private func dropStreamed(_ m: inout [String: TranscriptEntry], _ prefix: String) -> [TranscriptEntry] {
        var out: [TranscriptEntry] = []
        for (k, en) in m where k.hasPrefix(prefix) {
            m[k] = nil
            en.streaming = false
            out.append(en)
        }
        return entries.filter { e in out.contains { $0 === e } }
    }

    private func stepPrefix(_ turn: Int, _ step: Int) -> String { "\(turn)/\(step)/" }

    private func liveChunk(_ turn: Int, _ step: Int, _ c: JSONValue) -> Bool {
        let prefix = stepPrefix(turn, step)
        if settled.contains(prefix) { return false }
        let key = prefix + String(field(c, "index").int)
        switch field(c, "type").string {
        case "text-delta": stream(&live, key, .assistant, field(c, "text").string)
        case "reasoning-delta": stream(&think, key, .reasoning, field(c, "text").string)
        case "tool-call-delta": streamCall(key, field(c, "id").string, field(c, "name").string, field(c, "argumentsDelta").string)
        default: return false
        }
        return true
    }

    private func dropAttempt(_ prefix: String) -> Bool {
        var changed = false
        skipped = skipped.filter { !$0.hasPrefix(prefix) }
        for en in dropStreamed(&live, prefix) { remove(en); changed = true }
        for en in dropStreamed(&think, prefix) { remove(en); changed = true }
        for en in dropStreamed(&calls, prefix) { dropCall(en); changed = true }
        return changed
    }

    private func streamCall(_ key: String, _ id: String, _ name: String, _ delta: String) {
        var en = calls[key]
        if en == nil {
            if skipped.contains(key) { return }
            if !id.isEmpty, tools[id] != nil || savedCalls.contains(id) || restoredCalls[id] != nil { // already settled
                skipped.insert(key)
                return
            }
            let e = TranscriptEntry(kind: .tool)
            e.streaming = true
            add(e)
            calls[key] = e
            en = e
        }
        guard let en else { return }
        if !id.isEmpty, tools[id] == nil { tools[id] = en }
        if !name.isEmpty { en.toolName = name }
        en.args += delta
    }

    private func dropCall(_ en: TranscriptEntry) {
        for (k, t) in tools where t === en { tools[k] = nil }
        remove(en)
    }

    @discardableResult
    private func compaction(_ cid: String) -> TranscriptEntry {
        if let en = compactions[cid] { return en }
        let en = TranscriptEntry(kind: .compaction)
        en.streaming = true
        add(en)
        compactions[cid] = en
        return en
    }

    /// Folds the bridge's session.live notification: a reply chunk (with
    /// its attempt), an abandoned attempt, a call's command output or a
    /// compaction summary delta. Either may come before or after the event
    /// it belongs to.
    private func applyLive(_ p: JSONValue) -> Bool {
        guard p["sessionId"].string == id else { return false }
        let prefix = stepPrefix(field(p, "turn").int, field(p, "step").int)
        let attempt = field(p, "attempt").string
        let kind = field(p, "kind").string
        switch kind {
        case "chunk":
            if settled.contains(prefix) { return false }
            var changed = false
            if let a = attempts[prefix], a != attempt { changed = dropAttempt(prefix) } // a retry starts over
            attempts[prefix] = attempt
            return liveChunk(field(p, "turn").int, field(p, "step").int, field(p, "chunk")) || changed
        case "abandon":
            if settled.contains(prefix) || attempts[prefix] != attempt { return false }
            attempts[prefix] = nil
            return dropAttempt(prefix)
        default:
            break
        }
        let text = field(p, "text").string
        if text.isEmpty { return false }
        switch kind {
        case "tool-output":
            let callID = field(p, "callId").string
            if callID.isEmpty || savedCalls.contains(callID) && tools[callID] == nil || isEarlier(callID) { return false }
            let t = tool(callID, "", "")
            if t.done { return false }
            t.output = Self.tail(t.output + text, max: Self.outputMax)
            return true
        case "compaction":
            let cid = field(p, "compactionId").string
            if cid.isEmpty || closed.contains(cid) { return false }
            let en = compaction(cid)
            let call = field(p, "call").int
            if let c = compactCall[cid], c != call { en.text = "" } // the summary call was retried
            compactCall[cid] = call
            en.text += text
            return true
        default:
            return false
        }
    }

    /// Whether a call nothing is known of was made on a page not loaded.
    private func isEarlier(_ callID: String) -> Bool {
        start > 0 && tools[callID] == nil && restoredCalls[callID] == nil
    }

    @discardableResult
    private func tool(_ callID: String, _ name: String, _ args: String) -> TranscriptEntry {
        let t: TranscriptEntry
        if let e = tools[callID] {
            t = e
        } else if let e = restoredCalls[callID] {
            t = e
            tools[callID] = e
        } else {
            t = TranscriptEntry(kind: .tool)
            add(t)
            tools[callID] = t
        }
        if !name.isEmpty { t.toolName = name }
        if !args.isEmpty { t.args = args }
        return t
    }

    private func startedAgent(_ result: String) -> String? {
        let r = result.trimmingCharacters(in: .whitespacesAndNewlines)
        guard r.hasPrefix("started subagent ") else { return nil }
        let id = String(r.dropFirst("started subagent ".count))
        if id.isEmpty || id.contains(" ") || id.contains("\n") { return nil }
        return id
    }

    private func link(_ t: TranscriptEntry, _ agentID: String) {
        if !t.agent.isEmpty { return }
        t.agent = agentID
        t.agentStatus = "running"
        if let p = agents[agentID], p !== t {
            t.agentStatus = p.agentStatus; t.agentSteps = p.agentSteps
            t.agentTool = p.agentTool; t.agentArgs = p.agentArgs; t.agentResult = p.agentResult
            for (k, v) in agents where v === p { agents[k] = t }
        }
        agents[agentID] = t
    }

    private func applySubagent(_ method: String, _ p: JSONValue) -> Bool {
        let parent = field(p, "parentSessionId").string
        let child = field(p, "childSessionId").string
        if child.isEmpty { return false }
        let a = agents[child]
        if method == "subagent.started" {
            if a != nil {
            } else if parent == id {
                let stand = TranscriptEntry(kind: .tool)
                stand.agent = child
                stand.agentStatus = "running"
                agents[child] = stand
            } else if let pa = agents[parent] {
                agents[child] = pa // a subagent's own subagents count toward it
            }
            return false
        }
        guard let a, a.agent == child, a.agentStatus == "running" else { return false }
        finished += 1
        a.agentStatus = field(p, "status").string
        a.agentTool = ""; a.agentArgs = ""
        if a.agentStatus.isEmpty { a.agentStatus = "ok" }
        a.agentResult = textOf(field(p, "lastAssistantMessage"))
        return a.key != 0
    }

    private func applyAgentEvent(_ a: TranscriptEntry, _ session: String, _ e: JSONValue) -> Bool {
        if a.agentStatus != "running" { return false }
        func call(_ cid: String, _ name: String, _ args: String) -> Bool {
            let k = session + "/" + cid
            if cid.isEmpty || agentCalls.contains(k) { return false }
            agentCalls.insert(k)
            if a.agentSteps > 0 { finished += 1 }
            a.agentSteps += 1
            a.agentTool = name
            a.agentArgs = args
            return a.key != 0
        }
        let data = field(e, "data")
        switch field(e, "type").string {
        case "tool/call":
            return call(field(data, "callId").string, field(data, "name").string, field(data, "arguments").string)
        case "assistant/message":
            var changed = false
            for b in field(field(data, "message"), "content").array where field(b, "type").string == "tool-call" {
                if call(field(b, "id").string, field(b, "name").string, field(b, "arguments").string) { changed = true }
            }
            return changed
        default:
            return false
        }
    }

    /// Whether a terminal session's unfinished calls may still be under way:
    /// its program runs and a turn is (running, or waiting on a card). One
    /// idle or exited has none, whatever its saved transcript says.
    public static func callsLive(alive: Bool, status: String?) -> Bool {
        alive && (status == "running" || status == "waiting")
    }

    /// Replaces the entries with a saved transcript. Calls that never
    /// finished show as such unless alive is true (a live terminal session
    /// whose tool call is still in progress or awaiting confirmation, see
    /// callsLive) and no later turn began or ended after them. at is where
    /// the snapshot's entries begin when it has only the newest ones.
    public func restore(_ snap: TranscriptSnapshot, alive: Bool = false, at: Int = 0) {
        var shown = entries[...]
        reset()
        start = at
        title = snap.title ?? ""
        seq = snap.seq
        savedSeq = snap.seq
        context = snap.context ?? 0
        entries = entriesOf(snap, alive: alive, ended: false)
        // An entry's key is at least its place in the conversation, so an
        // earlier page always fits before it. One shown already keeps its
        // key: the view holds its place and what is unfolded by it.
        for (i, e) in entries.enumerated() {
            shown = shown.drop { $0.key < at + i + 1 }
            let same = shown.prefix(40).firstIndex {
                if let a = $0.uid, let b = e.uid { return a == b }
                return $0.kind == e.kind && $0.toolName == e.toolName && ($0.kind == .tool ? $0.args == e.args : $0.text == e.text)
            }
            next = max(next + 1, at + i + 1)
            if let same {
                next = max(next, shown[same].key)
                shown = shown[(same + 1)...]
            }
            e.key = next
        }
    }

    /// Puts what page has before the first entry shown above it, whatever was
    /// folded meanwhile; the rows shown keep their ids. Entries can change
    /// their places on the desktop, so page is asked for up to and with the
    /// first entry shown, which is found by its uid. False when it is not
    /// there: the conversation is no longer the one shown.
    @discardableResult
    public func prepend(_ page: TranscriptSnapshot, at: Int, alive: Bool = false) -> Bool {
        var page = page
        let all = page.entries ?? []
        guard at >= 0, let first = entries.first else { return false }
        if let uid = first.uid, all.contains(where: { $0.uid != nil }) {
            guard let i = all.lastIndex(where: { $0.uid == uid }) else { return false }
            let shown = Set(entries.compactMap(\.uid))
            page.entries = all[..<i].filter { $0.uid.map { !shown.contains($0) } ?? true }
        } else {
            guard at + all.count >= start, at <= start else { return false }
            page.entries = Array(all[..<(start - at)])
        }
        let ended = entries.contains { $0.kind == .user || $0.kind == .notice }
        let older = entriesOf(page, alive: alive, ended: ended)
        for (i, e) in older.enumerated() { e.key = first.key - older.count + i }
        entries.insert(contentsOf: older, at: 0)
        start = at
        return true
    }

    /// The finished entries as a snapshot, the newest limit of them, and
    /// where they begin.
    public func saved(limit: Int) -> (snapshot: TranscriptSnapshot, at: Int) {
        let all = entries.filter { !$0.streaming }
        let ids = Dictionary(restoredCalls.map { (ObjectIdentifier($1), $0) } + tools.map { (ObjectIdentifier($1), $0) }, uniquingKeysWith: { a, _ in a })
        let kept = all.suffix(limit).map { e in
            TranscriptEntryData(uid: e.uid, kind: e.kind.rawValue, text: e.text, callId: ids[ObjectIdentifier(e)], toolName: e.toolName, args: e.args,
                                result: e.result, isError: e.isError, done: e.done, agent: e.agent, agentStatus: e.agentStatus,
                                agentSteps: e.agentSteps, agentResult: e.agentResult)
        }
        return (TranscriptSnapshot(title: title, seq: seq, context: context, entries: kept), start + all.count - kept.count)
    }

    /// ended: a turn began or ended after these entries.
    private func entriesOf(_ snap: TranscriptSnapshot, alive: Bool, ended: Bool) -> [TranscriptEntry] {
        let all = snap.entries ?? []
        // A turn ends at the user's next message or a notice of its end
        // (interrupted, failed): calls before that never finish.
        let lastTurn = ended ? all.count : all.lastIndex { $0.kind == TranscriptEntry.Kind.user.rawValue || $0.kind == TranscriptEntry.Kind.notice.rawValue } ?? -1
        return all.enumerated().map { i, d in
            let e = TranscriptEntry(kind: TranscriptEntry.Kind(rawValue: d.kind) ?? .notice, text: d.text ?? "")
            e.uid = d.uid.flatMap { $0.isEmpty ? nil : $0 }
            e.toolName = d.toolName ?? ""
            e.args = d.args ?? ""
            e.result = d.result ?? ""
            e.isError = d.isError ?? false
            e.done = d.done ?? false
            e.agent = d.agent ?? ""
            e.agentStatus = d.agentStatus ?? ""
            e.agentSteps = d.agentSteps ?? 0
            e.agentResult = d.agentResult ?? ""
            if let id = d.callId, !id.isEmpty, e.kind == .tool {
                if !e.done, let r = early[id] { e.result = r.result; e.isError = r.isError; e.done = true }
                early[id] = nil
                restoredCalls[id] = e
            }
            if !alive || i < lastTurn {
                if e.kind == .tool, !e.done {
                    e.done = true
                    e.isError = true
                    if e.result.isEmpty { e.result = alive ? Self.interrupted : Self.exited }
                }
                if e.agentStatus == "running" { e.agentStatus = "stopped" }
            }
            return e
        }
    }

    // MARK: helpers

    /// Go matches JSON keys to untagged fields case-insensitively.
    private func field(_ v: JSONValue, _ name: String) -> JSONValue {
        guard case .object(let o) = v else { return .null }
        if let x = o[name] { return x }
        let lower = name.lowercased()
        for (k, x) in o where k.lowercased() == lower { return x }
        return .null
    }

    private func textOf(_ blocks: JSONValue) -> String {
        blocks.array.compactMap { b -> String? in
            guard field(b, "type").string == "text" else { return nil }
            let t = field(b, "text").string
            return t.isEmpty ? nil : t
        }.joined(separator: "\n")
    }

    static func tail(_ s: String, max: Int) -> String {
        let u = Array(s.utf8)
        if u.count <= max { return s }
        var i = u.count - max
        while i < u.count, u[i] & 0xC0 == 0x80 { i += 1 }
        return String(decoding: u[i...], as: UTF8.self)
    }

    static func firstMessage(_ v: JSONValue) -> String {
        switch v {
        case .object(let o):
            if case .string(let m)? = o["message"], !m.isEmpty { return m }
            for (_, y) in o { let m = firstMessage(y); if !m.isEmpty { return m } }
        case .array(let a):
            for y in a { let m = firstMessage(y); if !m.isEmpty { return m } }
        case .string(let s):
            return s
        default:
            break
        }
        return ""
    }

    /// What a turn that ended other than completed says (turnEnd.notice).
    static func notice(_ r: JSONValue) -> String {
        let kind = r["kind"].string
        var head = "回合结束：" + kind
        var why = r["message"].string
        switch kind {
        case "error":
            head = "这一轮出错了"
            for w in [r["error"]["message"].string, r["error"]["code"].string] where why.isEmpty { why = w }
        case "aborted":
            let by = r["reason"]
            switch by["kind"].string {
            case "user": head = "你停下了这一轮"
            case "parent": head = "上级任务停下了这一轮"
            case "disposed": head = "会话关闭，这一轮停了"
            case "hook": head = "插件拦下了这一轮"; why = by["reason"].string
            default: head = "这一轮中途停了"
            }
        default:
            break
        }
        why = why.trimmingCharacters(in: .whitespacesAndNewlines)
        return why.isEmpty ? head : head + "（" + why + "）"
    }
}
