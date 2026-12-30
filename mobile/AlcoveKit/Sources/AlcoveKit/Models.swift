import Foundation

/// alcove-remote/1 method and notification names (internal/mesh/protocol.go).
public enum RemoteMethod {
    public static let snapshot = "remote.snapshot"
    public static let transcriptGet = "remote.transcript.get"
    public static let taskSend = "remote.task.send"
    public static let taskCancel = "remote.task.cancel"
    public static let approvalAnswer = "remote.approval.answer"
    public static let questionAnswer = "remote.question.answer"
    public static let runtimeStop = "remote.runtime.stop"
    public static let workspaceCreate = "remote.workspace.create"
    public static let workspaceRename = "remote.workspace.rename"
    public static let workspaceRemove = "remote.workspace.remove"
    public static let dirs = "remote.fs.dirs"
    public static let settingsSave = "remote.settings.save"
    public static let credentialSetModel = "remote.credential.setModel"
    public static let credentialSetContext = "remote.credential.setContext"
    // ADR 0019 第 1 期.
    public static let taskAction = "remote.task.action"
    public static let diffGet = "remote.diff.get"
    public static let reviewList = "remote.review.list"
    public static let reviewSend = "remote.review.send"
    public static let taskPermissionSet = "remote.task.permission.set"
    public static let terminalWatch = "remote.terminal.watch"
    public static let terminalInput = "remote.terminal.input"
    public static let terminalResume = "remote.terminal.resume"
    public static let botSend = "remote.bot.send"
    public static let botHistory = "remote.bot.history"
    public static let botAction = "remote.bot.action"
    // Group chats (mesh.RoomSummary): a desktop before them answers -32601,
    // and the phone shows no rooms and says nothing.
    public static let roomList = "remote.room.list"
    public static let roomHistory = "remote.room.history"
    public static let roomSend = "remote.room.send"
    public static let roomStop = "remote.room.stop"
    public static let roomSetPaused = "remote.room.setPaused"
    public static let roomConfirmPoint = "remote.room.confirmPoint"
    public static let screenList = "remote.screen.list"
    public static let screenStart = "remote.screen.start"
    public static let screenStop = "remote.screen.stop"
    public static let screenKeyframe = "remote.screen.keyframe"
    public static let screenInput = "remote.screen.input"
    public static let screenWindows = "remote.screen.windows"
    public static let screenFocus = "remote.screen.focus"

    public static let notifyEvent = "remote.event"
    public static let notifyRuntimeExit = "remote.runtimeExit"
    public static let notifyApprovalNew = "remote.approval.new"
    public static let notifyApprovalResolved = "remote.approval.resolved"
    public static let notifyQuestionNew = "remote.question.new"
    public static let notifyQuestionResolved = "remote.question.resolved"
    public static let notifyTaskAlert = "remote.taskAlert"
    public static let notifyStateChanged = "remote.stateChanged"
    public static let notifyTerminalUpdate = "remote.terminal.update"
    public static let notifyTerminalFrame = "remote.terminal.frame"
    public static let notifyScreenVideo = "remote.screen.video"
    public static let notifyScreenAudio = "remote.screen.audio"
    public static let notifyScreenState = "remote.screen.state"
    public static let notifyScreenPulse = "remote.screen.pulse"
}

public struct DeviceInfo: Codable, Sendable, Equatable {
    public var deviceId: String
    public var deviceName: String
    public var alcoveVersion: String?
    public var goos: String?
    public var goarch: String?
    public var fingerprint: String?
}

public struct Workspace: Codable, Sendable, Identifiable, Equatable {
    public var id: String
    public var name: String
    public var dir: String
    public var profile: String?
    public var owner: String?
    public var createdAt: Date?
}

public struct WorktreeInfo: Codable, Sendable, Equatable {
    public var name: String
    public var path: String?
    public var branch: String?
    public var base: String?
}

/// Metadata of a terminal session task (tasks.Terminal, ADR 0014).
public struct TerminalMeta: Codable, Sendable, Equatable {
    public var program: String
    public var agentSession: String?
    public var repoSession: String?
    public var view: String?
    public var task: String?
    public var exited: Bool?
    public var exitCode: Int?
    public var endedAt: Date?

    public var programTitle: String {
        switch program {
        case "claude": return "Claude Code"
        case "codex": return "Codex"
        default: return String(localized: "终端")
        }
    }
}

public struct TaskMeta: Codable, Sendable, Identifiable, Equatable {
    public var id: String
    public var title: String
    public var botId: String?
    public var source: String?
    public var runtime: String?
    public var worktree: WorktreeInfo?
    public var terminal: TerminalMeta?
    public var createdAt: Date?
    public var updatedAt: Date?
    /// The task's permission tier, or Index mode (Permission.tiers); nil
    /// and "" are 工作区内放行.
    public var permission: String?
    /// The task that took this one over (切换 Agent 继续 on the desktop):
    /// set, it takes no more input; "-" while the handover is under way.
    public var handedTo: String?

    public var isHandedOff: Bool { !(handedTo ?? "").isEmpty }
    public var runtimeKind: String { (runtime ?? "").isEmpty ? "dsh" : runtime! }
    public var isTerminal: Bool { terminal != nil || runtime == "terminal" }
    /// Whether Index carries the task out, so it takes Index's modes.
    public var isIndex: Bool { runtime == Permission.indexKind }
}

/// Executors' permission tiers and Index's modes (internal/core/permission,
/// ADR 0018): what a task's executor may do without asking.
public enum Permission {
    public static let readOnly = "read-only"
    public static let plan = "plan"
    public static let ask = "ask"
    public static let acceptEdits = "accept-edits"
    public static let workspace = "workspace"
    public static let full = "full"
    /// The runtime kind of Index tasks (runtime.KindIndex).
    public static let indexKind = "index"

    /// A runtime kind or bot id as the desktop keys executors: the built-in
    /// executor is "index" ("" and legacy "dsh" included), "-native" is
    /// dropped and claude-code is claude.
    public static func executorKey(_ kind: String) -> String {
        var k = kind.lowercased()
        if k.hasSuffix("-native") { k.removeLast("-native".count) }
        if k.isEmpty || k == "dsh" || k == indexKind { return indexKind }
        return k == "claude-code" ? "claude" : k
    }

    /// Whether kind names the built-in executor, the runtime kind "index"
    /// (and legacy "dsh"), not Index the butler contact.
    public static func isBuiltinExecutor(_ kind: String) -> Bool {
        executorKey(kind) == indexKind
    }

    /// Strictest first.
    public static let tiers = [readOnly, plan, ask, acceptEdits, workspace, full]
    /// Offered for tasks of executors other than Index.
    public static let executorTiers = [readOnly, ask, workspace, full]
    /// Offered for Index tasks, in the picker's order.
    public static let indexModes = [ask, acceptEdits, plan, workspace, full]

    public static let labels = [readOnly: "只读", plan: "计划模式", ask: "确认每一步", acceptEdits: "自动接受编辑", workspace: "工作区内放行", full: "完全放行"]

    /// tier as stored: nil, "" and unknown tiers are workspace.
    public static func norm(_ tier: String?) -> String {
        guard let t = tier, tiers.contains(t) else { return workspace }
        return t
    }

    public static func label(_ tier: String?) -> String { labels[norm(tier)] ?? "" }

    /// The tiers offered for a task Index does or not.
    public static func options(index: Bool) -> [String] { index ? indexModes : executorTiers }
}

/// Live state of a terminal session on the host (mesh.TerminalSessionInfo, ADR 0014 phase 3).
public struct TerminalSessionInfo: Codable, Sendable, Equatable {
    public var workspaceId: String
    public var sessionId: String
    public var program: String
    public var status: String
    public var alive: Bool
    public var ready: Bool
    public var needsTerminal: Bool?
    public var why: String?
    public var unreadable: String?
    public var cols: Int?
    public var rows: Int?
    public var hasHistory: Bool?

    public var programTitle: String {
        switch program {
        case "claude": return "Claude Code"
        case "codex": return "Codex"
        default: return String(localized: "终端")
        }
    }
}

/// Initial raw terminal state returned by remote.terminal.watch (ADR 0014 phase 3).
public struct TerminalWatchResponse: Codable, Sendable, Equatable {
    public var workspaceId: String
    public var sessionId: String
    public var alive: Bool
    public var cols: Int
    public var rows: Int
    public var data: Data?
    public var seq: UInt64
    /// The watch's number; its frames carry it (nil from a desktop that
    /// does not number watches).
    public var watch: UInt64?
}

/// Pushed when a terminal session's state or conversation entries change (remote.terminal.update).
public struct TerminalUpdatePush: Codable, Sendable, Equatable {
    public var workspaceId: String
    public var sessionId: String
    public var info: TerminalSessionInfo
    public var snapshot: TranscriptSnapshot?
}

/// Pushed incremental VT frame from Mirror (remote.terminal.frame).
public struct TerminalFramePush: Codable, Sendable, Equatable {
    public var workspaceId: String
    public var sessionId: String
    public var cols: Int
    public var rows: Int
    public var data: Data?
    public var seq: UInt64
    public var exited: Bool?
    /// The number of the watch the frame belongs to.
    public var watch: UInt64?
}

/// dsh localized text: a plain string or a map of language tag to text.
public struct LocalText: Codable, Sendable, Equatable {
    public var values: [String: String]

    public init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if let s = try? c.decode(String.self) { values = ["": s] } else { values = try c.decode([String: String].self) }
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        try c.encode(values)
    }

    public func text(_ lang: String = "zh") -> String {
        for k in [lang, "en", ""] { if let v = values[k] { return v } }
        return values.values.first ?? ""
    }
}

public struct ApprovalRequest: Codable, Sendable, Equatable {
    public var requestId: String
    public var sessionId: String
    public var toolName: String
    public var callId: String?
    public var reason: String
    public var displayReason: LocalText?

    public var shownReason: String {
        let d = displayReason?.text() ?? ""
        return d.isEmpty ? reason : d
    }
}

public struct PendingApproval: Codable, Sendable, Identifiable, Equatable {
    public var workspaceId: String
    public var runtimeId: String
    public var request: ApprovalRequest
    public var id: String { request.requestId }
}

public struct QuestionOption: Codable, Sendable, Equatable, Hashable {
    public var label: String
    public var description: String?
}

public struct Question: Codable, Sendable, Identifiable, Equatable {
    public var id: String
    public var question: String
    public var header: String?
    public var detail: String?
    public var options: [QuestionOption]?
    public var multiSelect: Bool?
}

public struct QuestionRequest: Codable, Sendable, Equatable {
    public var requestId: String
    public var sessionId: String
    public var callId: String?
    public var questions: [Question]
}

public struct PendingQuestion: Codable, Sendable, Identifiable, Equatable {
    public var workspaceId: String
    public var runtimeId: String
    public var request: QuestionRequest
    public var id: String { request.requestId }
}

public struct QuestionAnswer: Codable, Sendable, Equatable {
    public var id: String
    public var selected: [String]
    public var custom: String?

    public init(id: String, selected: [String], custom: String? = nil) {
        self.id = id
        self.selected = selected
        self.custom = custom
    }
}

/// A runtime's key (Go struct without JSON tags: capitalized names).
public struct RuntimeKey: Codable, Sendable, Equatable, Hashable {
    public var Profile: String
    public var Cwd: String
    public var Kind: String
    public var Worktree: String

    public init(profile: String, cwd: String, kind: String, worktree: String) {
        Profile = profile
        Cwd = cwd
        Kind = kind
        Worktree = worktree
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        Profile = try c.decodeIfPresent(String.self, forKey: .Profile) ?? ""
        Cwd = try c.decodeIfPresent(String.self, forKey: .Cwd) ?? ""
        Kind = try c.decodeIfPresent(String.self, forKey: .Kind) ?? ""
        Worktree = try c.decodeIfPresent(String.self, forKey: .Worktree) ?? ""
    }
}

/// A running runtime (alrt.Info, Key embedded).
public struct RuntimeInfo: Codable, Sendable, Identifiable, Equatable {
    public var key: RuntimeKey
    public var id: String
    public var started: Date?
    public var pinned: Bool
    public var busy: Bool
    /// Its sessions (subagents' included) that are running.
    public var running: [String]

    enum CodingKeys: String, CodingKey { case ID, Started, Pinned, Busy, Running }

    public init(from decoder: Decoder) throws {
        key = try RuntimeKey(from: decoder)
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .ID)
        started = try c.decodeIfPresent(Date.self, forKey: .Started)
        pinned = try c.decodeIfPresent(Bool.self, forKey: .Pinned) ?? false
        busy = try c.decodeIfPresent(Bool.self, forKey: .Busy) ?? false
        running = try c.decodeIfPresent([String].self, forKey: .Running) ?? []
    }

    public func encode(to encoder: Encoder) throws {
        try key.encode(to: encoder)
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(id, forKey: .ID)
        try c.encode(pinned, forKey: .Pinned)
        try c.encode(busy, forKey: .Busy)
        try c.encode(running, forKey: .Running)
    }
}

public struct RuntimeProvider: Codable, Sendable, Identifiable, Equatable {
    public var kind: String
    public var title: String
    public var builtin: Bool?
    public var plugin: String?
    public var ready: Bool
    public var readOnly: Bool?
    public var id: String { kind }

    /// The built-in executor is named by kind, not by a title an older
    /// desktop may still send ("Index").
    public var isBuiltinExecutor: Bool { Permission.isBuiltinExecutor(kind) }

    /// The name the phone shows for this runtime.
    public var displayTitle: String {
        isBuiltinExecutor ? String(localized: "内置执行者") : title
    }
}

/// The agent's persona from SOUL.md (personal.Soul); the phone only shows
/// her name.
public struct AgentSoul: Codable, Sendable, Equatable {
    public var name: String
}

/// A model service on the desktop (credentials.Credential, never its key).
public struct CredentialInfo: Codable, Sendable, Identifiable, Equatable {
    public var id: String
    public var label: String
    public var provider: String
    /// The model it runs; nil or "" is the provider's default.
    public var model: String?
}

/// A model a credential can run tasks on, the reasoning efforts it takes
/// and its context sizes (mesh.ModelChoice).
public struct ModelChoice: Codable, Sendable, Equatable {
    public var credential: String
    public var model: String
    public var efforts: [String]?
    /// The context the runtime gives the model, in tokens (size 0).
    public var window: Int?
    /// The widest context a catalog states.
    public var max: Int?
    /// The size chosen; nil or 0 follows window.
    public var context: Int?
    /// The sizes offered, smallest first, 0 among them (app.ContextSizes).
    public var sizes: [Int]?
    /// The model its credential runs, as the desktop resolves it (the
    /// provider's default when the credential names none).
    public var current: Bool?

    /// The context a conversation gets: the size chosen while the model
    /// takes it, else the runtime's window (the desktop's runModel).
    public var limit: Int {
        let w = window ?? 0
        if let n = context, n > 0, n <= (max ?? 0) { return n }
        return w
    }

    /// How the desktop names size n of this model in its menu (sizeName).
    public func sizeName(_ n: Int) -> String {
        let m = max ?? 0
        switch true {
        case n == 0: return String(localized: "自动（\(Self.tokens(window ?? 0))）")
        case n > m: return String(localized: "\(Self.tokens(n))（大于窗口）")
        case n == m: return String(localized: "\(Self.tokens(n))（最大）")
        default: return Self.tokens(n)
        }
    }

    /// A token count the way services state windows: 272K, 1M (also 2^20,
    /// as DeepSeek's 1,048,576), 1.05M (the desktop's tokens).
    public static func tokens(_ n: Int) -> String {
        if n >= 1_000_000 && (n % 1_000_000 == 0 || n % (1 << 20) == 0) {
            return "\(Swift.max(n / 1_000_000, n >> 20))M"
        }
        if n >= 1_000_000 {
            var s = String(format: "%.2f", Double(n) / 1_000_000)
            while s.hasSuffix("0") { s.removeLast() }
            if s.hasSuffix(".") { s.removeLast() }
            return s + "M"
        }
        if n >= 1000 { return "\((n + 500) / 1000)K" }
        return "\(n)"
    }
}

/// The folders in one desktop folder (mesh.DirsResponse).
public struct DirsListing: Codable, Sendable, Equatable {
    public var path: String
    public var parent: String?
    public var home: String
    public var dirs: [DirEntry]
    public var truncated: Bool?
    /// The folders from the top down to path ("~" for home), built by the
    /// desktop in its own path format.
    public var crumbs: [DirEntry]
    /// Folders that hold projects, most first (not home or the root).
    public var places: [DirEntry]

    enum CodingKeys: String, CodingKey { case path, parent, home, dirs, truncated, crumbs, places }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        path = try c.decode(String.self, forKey: .path)
        parent = try c.decodeIfPresent(String.self, forKey: .parent)
        home = try c.decodeIfPresent(String.self, forKey: .home) ?? ""
        dirs = try c.decodeIfPresent([DirEntry].self, forKey: .dirs) ?? []
        truncated = try c.decodeIfPresent(Bool.self, forKey: .truncated)
        crumbs = try c.decodeIfPresent([DirEntry].self, forKey: .crumbs) ?? []
        places = try c.decodeIfPresent([DirEntry].self, forKey: .places) ?? []
    }
}

public struct DirEntry: Codable, Sendable, Identifiable, Equatable {
    public var name: String
    public var path: String
    /// The name of the workspace already on this folder, if any.
    public var workspace: String?
    public var id: String { path }
}

/// The desktop's settings.json as it arrives (app.Settings, secrets
/// redacted). The phone changes a few keys and saves the whole object
/// back, so keys it does not know survive.
public struct DesktopSettings: Sendable, Equatable {
    public var raw: JSONValue

    public init(raw: JSONValue) { self.raw = raw.isObject ? raw : .object([:]) }

    public var defaultCredential: String { raw["defaultCredential"].string }
    /// One of catalog.Efforts; "" is the service's default.
    public var reasoningEffort: String { raw["reasoningEffort"].string }
    /// The runtime kind of new conversations; "" is Index.
    public var defaultRuntime: String { raw["defaultRuntime"].string }
    /// The tier new tasks get: its saved default (app.DefaultPermission).
    public var defaultPermission: String { Permission.norm(raw["defaultPermission"].string) }
    public var compactionOff: Bool { raw["compaction"]["off"].bool }
    /// Percent of the window; 0 is the desktop's default (80).
    public var compactionThreshold: Int { raw["compaction"]["threshold"].int }
    /// 「通过 Alcove 服务从外网连接」 on the desktop (app.RemoteSettings.Punch).
    public var punch: Bool { raw["remote"]["punch"].bool }
    /// The signaling service it uses; "" is the default.
    public var signalURL: String { raw["remote"]["signalUrl"].string }

    /// The settings with key set to value.
    public func setting(_ key: String, _ value: JSONValue) -> DesktopSettings {
        guard case .object(var o) = raw else { return self }
        o[key] = value
        return DesktopSettings(raw: .object(o))
    }

    public func withEffort(_ effort: String) -> DesktopSettings { setting("reasoningEffort", .string(effort)) }

    public func withDefaultRuntime(_ kind: String) -> DesktopSettings { setting("defaultRuntime", .string(kind)) }

    /// Compaction on or off at threshold percent; the default threshold
    /// is saved as 0, as the desktop does.
    public func withCompaction(off: Bool, threshold: Int) -> DesktopSettings {
        var c: [String: JSONValue] = [:]
        if case .object(let o) = raw["compaction"] { c = o }
        c["off"] = .bool(off)
        c["threshold"] = .number(Double(threshold == Self.defaultThreshold ? 0 : threshold))
        return setting("compaction", .object(c))
    }

    /// The desktop's compaction threshold when none is set (app.DefaultThreshold).
    public static let defaultThreshold = 80
    /// The thresholds the desktop offers.
    public static let thresholds = [50, 60, 70, 80, 90]
    /// The desktop's words for catalog.Efforts; "" is the service's default.
    public static func effortName(_ effort: String) -> String {
        ["": String(localized: "默认"), "off": String(localized: "关闭"), "minimal": String(localized: "最少"), "low": String(localized: "低"), "medium": String(localized: "中"), "high": String(localized: "高"), "xhigh": String(localized: "超高"), "max": String(localized: "极限")][effort] ?? effort
    }
}

public struct TaskAlert: Codable, Sendable, Equatable, Identifiable {
    public let id: String
    public let at: Int64
    public let message: String
    /// What happened (mesh.Alert*); nil from an older desktop.
    public var kind: String?
    /// It waits on the user although it has no kind.
    public var needsUser: Bool?
    /// Where it happened, and the approval or question it asks for.
    public var workspace, session, request, bot: String?
}

/// Mirrored state of the desktop (mesh.Snapshot).
public struct RemoteSnapshot: Codable, Sendable, Equatable {
    public var device: DeviceInfo
    public var role: String
    public var scratchId: String?
    public var workspaces: [Workspace]
    public var tasks: [String: [TaskMeta]]
    public var pendingApprovals: [PendingApproval]?
    public var pendingQuestions: [PendingQuestion]?
    public var runningRuntimes: [RuntimeInfo]?
    public var availableRuntimes: [RuntimeProvider]?
    public var soul: AgentSoul?
    public var credentials: [CredentialInfo]
    public var models: [ModelChoice]
    public var settings: DesktopSettings
    /// The task panel's plugin rows: Index's tickets, their runs and
    /// questions, the start confirmation (ADR 0019).
    public var panelTasks: [PanelTask]
    /// The bots whose home is this desktop (mesh.BotSummary, ADR 0012).
    public var bots: [BotSummary]
    /// The desktop has Index's own conversation (the daily assistant
    /// plugin) and answers remote.bot.history/send/action for botId "index".
    /// Older desktops omit it: the phone then shows only the built-in
    /// executor and never points a message at a butler who is not there.
    public var assistant = false
    /// The sessions the assistant runs herself, so her approvals and
    /// questions show in her conversation.
    public var assistantSessions: [String] = []
    public var terminalSessions: [TerminalSessionInfo]?
    public var pushAvailable: Bool = false
    public var taskAlerts: [TaskAlert] = []
    /// The desktop sends a message it is given twice (the same messageId)
    /// only once, so one whose send was cut off can go again by itself.
    public var sendOnce = false
    public var capturedAt: Date?

    public var readOnly: Bool { role == "readonly" }

    /// The credential tasks run on: the default one, else the first, as
    /// the desktop picks it.
    public var currentCredential: CredentialInfo? {
        credentials.first { $0.id == settings.defaultCredential } ?? credentials.first
    }

    /// The model tasks run on: the one the desktop marks current for the
    /// current credential (it resolves a provider's default; the first
    /// picked model need not be it).
    public var currentModel: ModelChoice? {
        guard let cr = currentCredential else { return nil }
        let mine = models.filter { $0.credential == cr.id }
        return mine.first { $0.current == true } ?? mine.first { $0.model == (cr.model ?? "") } ?? mine.first
    }

    init(device: DeviceInfo, role: String, scratchId: String?, workspaces: [Workspace], tasks: [String: [TaskMeta]],
         availableRuntimes: [RuntimeProvider], soul: AgentSoul?, settings: DesktopSettings, capturedAt: Date) {
        self.device = device
        self.role = role
        self.scratchId = scratchId
        self.workspaces = workspaces
        self.tasks = tasks
        self.availableRuntimes = availableRuntimes
        self.soul = soul
        self.settings = settings
        self.capturedAt = capturedAt
        credentials = []
        models = []
        panelTasks = []
        bots = []
    }

    enum CodingKeys: String, CodingKey {
        case device, role, scratchId, workspaces, tasks, pendingApprovals, pendingQuestions
        case runningRuntimes, availableRuntimes, soul, credentials, models, settings, panelTasks, bots, terminalSessions, pushAvailable, taskAlerts, sendOnce, capturedAt
        case assistant, assistantSessions
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(device, forKey: .device)
        try c.encode(role, forKey: .role)
        try c.encodeIfPresent(scratchId, forKey: .scratchId)
        try c.encode(workspaces, forKey: .workspaces)
        try c.encode(tasks, forKey: .tasks)
        try c.encodeIfPresent(pendingApprovals, forKey: .pendingApprovals)
        try c.encodeIfPresent(pendingQuestions, forKey: .pendingQuestions)
        try c.encodeIfPresent(runningRuntimes, forKey: .runningRuntimes)
        try c.encodeIfPresent(availableRuntimes, forKey: .availableRuntimes)
        try c.encodeIfPresent(soul, forKey: .soul)
        try c.encode(credentials, forKey: .credentials)
        try c.encode(models, forKey: .models)
        try c.encode(settings.raw, forKey: .settings)
        try c.encode(panelTasks, forKey: .panelTasks)
        try c.encode(bots, forKey: .bots)
        // As the desktop omits them: nothing of an older desktop's changes.
        if assistant { try c.encode(assistant, forKey: .assistant) }
        if !assistantSessions.isEmpty { try c.encode(assistantSessions, forKey: .assistantSessions) }
        try c.encodeIfPresent(terminalSessions, forKey: .terminalSessions)
        try c.encode(pushAvailable, forKey: .pushAvailable)
        try c.encode(taskAlerts, forKey: .taskAlerts)
        try c.encode(sendOnce, forKey: .sendOnce)
        try c.encodeIfPresent(capturedAt, forKey: .capturedAt)
    }

    // Go writes nil slices as null (a workspace without tasks), so every
    // list may be null.
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        device = try c.decode(DeviceInfo.self, forKey: .device)
        role = try c.decodeIfPresent(String.self, forKey: .role) ?? ""
        scratchId = try c.decodeIfPresent(String.self, forKey: .scratchId)
        workspaces = try c.decodeIfPresent([Workspace].self, forKey: .workspaces) ?? []
        let raw = try c.decodeIfPresent([String: [TaskMeta]?].self, forKey: .tasks) ?? [:]
        tasks = raw.mapValues { $0 ?? [] }
        pendingApprovals = try c.decodeIfPresent([PendingApproval].self, forKey: .pendingApprovals)
        pendingQuestions = try c.decodeIfPresent([PendingQuestion].self, forKey: .pendingQuestions)
        runningRuntimes = try c.decodeIfPresent([RuntimeInfo].self, forKey: .runningRuntimes)
        availableRuntimes = try c.decodeIfPresent([RuntimeProvider].self, forKey: .availableRuntimes)
        soul = try? c.decodeIfPresent(AgentSoul.self, forKey: .soul)
        credentials = (try? c.decodeIfPresent([CredentialInfo].self, forKey: .credentials)) ?? []
        models = (try? c.decodeIfPresent([ModelChoice].self, forKey: .models)) ?? []
        settings = DesktopSettings(raw: (try? c.decodeIfPresent(JSONValue.self, forKey: .settings)) ?? .null)
        panelTasks = (try? c.decodeIfPresent([PanelTask].self, forKey: .panelTasks)) ?? []
        bots = (try? c.decodeIfPresent([BotSummary].self, forKey: .bots)) ?? []
        assistant = (try? c.decodeIfPresent(Bool.self, forKey: .assistant)) ?? false
        assistantSessions = (try? c.decodeIfPresent([String].self, forKey: .assistantSessions)) ?? []
        terminalSessions = try? c.decodeIfPresent([TerminalSessionInfo].self, forKey: .terminalSessions)
        pushAvailable = try c.decodeIfPresent(Bool.self, forKey: .pushAvailable) ?? false
        taskAlerts = try c.decodeIfPresent([TaskAlert].self, forKey: .taskAlerts) ?? []
        sendOnce = try c.decodeIfPresent(Bool.self, forKey: .sendOnce) ?? false
        capturedAt = try c.decodeIfPresent(Date.self, forKey: .capturedAt)
    }
}

/// One entry of a saved transcript (events.Entry).
public struct TranscriptEntryData: Codable, Sendable, Equatable {
    /// Stays with the entry when its place in the conversation changes.
    public var uid: String?
    public var kind: String
    public var text: String?
    public var callId: String?
    public var toolName: String?
    public var args: String?
    public var result: String?
    public var isError: Bool?
    public var done: Bool?
    public var agent: String?
    public var agentStatus: String?
    public var agentSteps: Int?
    public var agentResult: String?
}

public struct TranscriptUsage: Codable, Sendable, Equatable {
    public var inputTokens: Int?
    public var outputTokens: Int?
    public var cacheReadTokens: Int?
    public var cacheWriteTokens: Int?
}

public struct TranscriptSnapshot: Codable, Sendable, Equatable {
    public var title: String?
    public var seq: Int
    public var context: Int?
    public var usage: TranscriptUsage?
    public var entries: [TranscriptEntryData]?
}

public struct TranscriptResponse: Codable, Sendable {
    public var snapshot: TranscriptSnapshot
    public var found: Bool
    /// The desktop knows pages: start is where the entries sent begin among
    /// the total. Without it everything was sent.
    public var paged: Bool?
    public var start, total: Int?
    public var etag: String?
    /// The entries of the etag asked with still hold; snapshot is empty.
    public var unchanged: Bool?

    /// The entries asked for by default, and how many come at a time.
    public static let page = 60

    /// The place of the first entry sent; 0 from a desktop without pages.
    public var first: Int { paged == true ? max(0, start ?? 0) : 0 }
}

public struct TaskSendResponse: Codable, Sendable, Equatable {
    public var workspaceId: String
    public var sessionId: String
    public var runtimeId: String
}

/// A runtime notification pushed by the desktop (remote.event).
public struct RuntimeEventPush: Sendable {
    public var workspaceID: String
    public var runtimeID: String
    public var method: String
    public var params: JSONValue
}

public struct RuntimeExitPush: Codable, Sendable {
    public var key: RuntimeKey
    public var runtimeId: String
    public var error: String?
}

public struct ResolvedPush: Codable, Sendable {
    public var requestId: String
}

public struct StateChangedPush: Codable, Sendable {
    public var reason: String
}

/// What the desktop pushed, decoded.
public enum RemoteNotification: Sendable {
    case event(RuntimeEventPush)
    case botMessage(BotMessagePush)
    case runtimeExit(RuntimeExitPush)
    case approvalNew(PendingApproval)
    case approvalResolved(String)
    case questionNew(PendingQuestion)
    case questionResolved(String)
    case taskAlert(TaskAlert)
    case stateChanged(String)
    case terminalUpdate(TerminalUpdatePush)
    case terminalFrame(TerminalFramePush)
    case screenVideo(ScreenVideoPush)
    case screenAudio(ScreenAudioPush)
    case screenState(ScreenStatePush)
    case screenPulse(ScreenPulse)

    /// Decodes one JSON-RPC notification line from the desktop.
    static func decode(method: String, line: Data) -> RemoteNotification? {
        struct P<T: Decodable>: Decodable { var params: T }
        func params<T: Decodable>(_: T.Type) -> T? { try? GoJSON.decoder.decode(P<T>.self, from: line).params }
        switch method {
        case RemoteMethod.notifyEvent:
            if let bp = params(BotEventEnvelope.self), let botId = bp.botId, !botId.isEmpty, let msg = bp.botMessage {
                return .botMessage(BotMessagePush(botID: botId, home: bp.home ?? "", message: msg))
            }
            guard let root = JSONValue.parse(line) else { return nil }
            let p = root["params"]
            let ev = p["event"]
            return .event(RuntimeEventPush(
                workspaceID: p["workspaceId"].string, runtimeID: p["runtimeId"].string,
                method: ev["Method"].string, params: ev["Params"]))
        case RemoteMethod.notifyRuntimeExit:
            return params(RuntimeExitPush.self).map { .runtimeExit($0) }
        case RemoteMethod.notifyApprovalNew:
            return params(PendingApproval.self).map { .approvalNew($0) }
        case RemoteMethod.notifyApprovalResolved:
            return params(ResolvedPush.self).map { .approvalResolved($0.requestId) }
        case RemoteMethod.notifyQuestionNew:
            return params(PendingQuestion.self).map { .questionNew($0) }
        case RemoteMethod.notifyQuestionResolved:
            return params(ResolvedPush.self).map { .questionResolved($0.requestId) }
        case RemoteMethod.notifyTaskAlert:
            guard let alert = params(TaskAlert.self), !alert.message.isEmpty, !alert.id.isEmpty else { return nil }
            return .taskAlert(alert)
        case RemoteMethod.notifyStateChanged:
            return params(StateChangedPush.self).map { .stateChanged($0.reason) }
        case RemoteMethod.notifyTerminalUpdate:
            return params(TerminalUpdatePush.self).map { .terminalUpdate($0) }
        case RemoteMethod.notifyTerminalFrame:
            return params(TerminalFramePush.self).map { .terminalFrame($0) }
        case RemoteMethod.notifyScreenVideo:
            return params(ScreenVideoPush.self).map { .screenVideo($0) }
        case RemoteMethod.notifyScreenAudio:
            return params(ScreenAudioPush.self).map { .screenAudio($0) }
        case RemoteMethod.notifyScreenState:
            return params(ScreenStatePush.self).map { .screenState($0) }
        case RemoteMethod.notifyScreenPulse:
            return params(ScreenPulse.self).map { .screenPulse($0) }
        default:
            return nil
        }
    }
}

/// A button of a panel task.
public struct PanelAction: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var label: String
    public var style: String?
}

/// One run of a panel task (ADR 0016).
public struct PanelAttempt: Codable, Sendable, Equatable {
    public var id: String
    public var attempt: Int
    public var state: String
    public var executor: String?
    public var endedReason: String?
    public var summary: String?
}

/// A question that holds a panel task until the user answers it (ADR 0016).
public struct PanelGate: Codable, Sendable, Equatable {
    public var id: String
    public var question: String
    public var options: [String]?
    public var state: String
    public var answer: String?
    public var answeredBy: String?
}

/// A row of the desktop's task panel that a plugin pushed.
public struct PanelTask: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var plugin: String
    public var parentId: String?
    public var title: String
    /// proposed | planning | awaiting_start | queued | running | waiting | done | failed | cancelled
    public var state: String
    public var workspaceId: String?
    public var executor: String?
    public var detail: String?
    public var offline: Bool?
    public var actions: [PanelAction]?
    public var attempts: [PanelAttempt]?
    public var gates: [PanelGate]?

    /// Whether it waits on the user: a start to confirm, or a question.
    public var waitsOnUser: Bool { !(actions ?? []).isEmpty && offline != true }
}

/// A comment on lines of a task's diff (ADR 0018).
public struct ReviewComment: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var file: String
    public var from: Int
    public var to: Int
    public var lines: [String]
    public var text: String
    public var sentAt: Date?
    public init(id: String = "", file: String, from: Int, to: Int, lines: [String], text: String) {
        self.id = id; self.file = file; self.from = from; self.to = to; self.lines = lines; self.text = text
    }
}

/// One file of a task's diff.
public struct DiffFile: Codable, Sendable, Equatable {
    public var path: String
    public var status: String
    public var added: Int
    public var removed: Int
    public var binary: Bool?
    public var tooBig: Bool?
    public var text: String?
}

/// A task's changes, as the desktop's diff viewer shows them.
public struct TaskDiff: Codable, Sendable, Equatable {
    public var files: [DiffFile]?
    public var baseShort: String?
    public var uncommitted: Bool?
}

/// The botId the desktop answers Index's own conversation under
/// (bots.IndexID), when RemoteSnapshot.assistant says it has one.
public let butlerBotID = "index"

/// A bot whose home is the desktop (mesh.BotSummary, ADR 0012).
public struct BotSummary: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var name: String
    public var signature: String?
    public var avatar: String?
    /// Kept in memory with this desktop's snapshot.
    public var avatarTag: String?
    public var avatarPNG: String?
    public var source: String
    public var home: String
    public var homeName: String?
    /// online | busy | disabled | offline
    public var status: String
    public var busy: Int?
    public var busyOn: [String]?
    public var assign: [String]?

    /// A bot as the phone draws one from a group member's facts; the
    /// countable fields stay empty.
    public init(id: String, name: String, signature: String? = nil, avatar: String? = nil, source: String,
                home: String, homeName: String? = nil, status: String, busy: Int? = nil, busyOn: [String]? = nil, assign: [String]? = nil) {
        self.id = id
        self.name = name
        self.signature = signature
        self.avatar = avatar
        self.source = source
        self.home = home
        self.homeName = homeName
        self.status = status
        self.busy = busy
        self.busyOn = busyOn
        self.assign = assign
    }

    /// A coding CLI installed on this computer is synced as a bot too; when
    /// the desktop already offers it as an executor for new conversations the
    /// contact list leaves that bot out (one CLI, one entry; its sessions
    /// stay in the task lists). Without that executor it stays as the entry.
    public func hiddenInContactList(providers: [RuntimeProvider]) -> Bool {
        guard source == "local-agent" else { return false }
        let key = Permission.executorKey(id)
        return providers.contains { $0.ready && Permission.executorKey($0.kind) == key }
    }
}

public struct BotMessageCard: Codable, Sendable, Equatable {
    public struct Action: Codable, Sendable, Equatable, Identifiable {
        public var id: String
        public var label: String
        public var style: String?
    }
    public var kind: String?
    public var title: String?
    public var body: String?
    public var question: String?
    public var options: [String]?
    public var actions: [Action]?
}

/// One message in a bot's conversation (bots.Message).
public struct BotMessage: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    /// "me" (the owner) or "bot".
    public var from: String
    public var kind: String?
    public var text: String?
    public var ts: Date?
    public var status: String?
    /// The names of the files sent with one of the owner's messages, for a
    /// phone that cannot open them; nil without attachments.
    public var files: [String]?

    public var card: BotMessageCard?

    // Card payloads belong to the plugin. An unfamiliar one must not
    // prevent the rest of the conversation from loading.
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        from = try c.decode(String.self, forKey: .from)
        kind = try c.decodeIfPresent(String.self, forKey: .kind)
        text = try c.decodeIfPresent(String.self, forKey: .text)
        ts = try c.decodeIfPresent(Date.self, forKey: .ts)
        status = try c.decodeIfPresent(String.self, forKey: .status)
        files = try? c.decodeIfPresent([String].self, forKey: .files)
        card = try? c.decode(BotMessageCard.self, forKey: .card)
    }

    public init(id: String, from: String, kind: String? = "message", text: String? = nil, ts: Date? = Date(), status: String? = nil, files: [String]? = nil) {
        self.id = id
        self.from = from
        self.kind = kind
        self.text = text
        self.ts = ts
        self.status = status
        self.files = files
    }

    /// What a bubble shows when the text is empty or short: a message sent
    /// with files but no text names them ("图片：a.png"), and one with text
    /// has them appended.
    public var shownText: String {
        let t = (text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let names = (files ?? []).filter { !$0.isEmpty }
        guard !names.isEmpty else { return t }
        if names.count == 1, let ext = names[0].split(separator: ".").last.map(String.init)?.lowercased(),
           ["png", "jpg", "jpeg", "gif", "webp", "heic"].contains(ext) {
            let line = String(localized: "图片：\(names[0])")
            return t.isEmpty ? line : "\(t) · \(line)"
        }
        let line = names.map { String(localized: "文件：\($0)") }.joined(separator: "、")
        return t.isEmpty ? line : "\(t) · \(line)"
    }
}

public struct BotHistoryResponse: Codable, Sendable, Equatable {
    public var hasMore: Bool? = nil
    public var botId: String
    public var messages: [BotMessage]
}

/// A live bot message pushed over remote.event (mesh.EventPush.BotMessage).
public struct BotMessagePush: Sendable, Equatable {
    public var botID: String
    public var home: String
    public var message: BotMessage
}

/// Who is in a group chat (mesh.RoomMember). Avatar is what the desktop
/// draws the member by: "index", a stone face, "agent:<kind>" for a local
/// coding CLI, or nil (the phone draws its own face).
public struct RoomMember: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var name: String
    public var avatar: String?
    /// Mentioned as @name; "所有人" reaches everyone when the room says so.
    public var mention: String { "@" + name }

    public init(id: String, name: String, avatar: String? = nil) {
        self.id = id
        self.name = name
        self.avatar = avatar
    }
}

/// One message of a group chat (mesh.RoomPost). Sender is "我" for the
/// owner or a member's name.
public struct RoomPost: Codable, Sendable, Equatable, Identifiable {
    public var sender: String
    public var text: String
    public var at: Date?
    public var failed: Bool?
    /// Posts carry no id from the desktop; the page keys rows by position
    /// in time and text.
    public var id: String { "\(at?.timeIntervalSince1970 ?? 0)-\(sender)-\(text.hashValue)" }
    public var isMine: Bool { sender == "我" }

    public init(sender: String, text: String, at: Date? = nil, failed: Bool? = nil) {
        self.sender = sender
        self.text = text
        self.at = at
        self.failed = failed
    }
}

/// A group chat as the list and the page header show it (mesh.RoomSummary).
/// Every field but id and name is optional: an older desktop leaves the
/// empty ones out.
public struct RoomSummary: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var name: String
    public var members: [RoomMember]?
    /// The goal the group works toward ("目标").
    public var goal: String?
    public var last: RoomPost?
    public var replying: Bool?
    public var paused: Bool?
    public var pauseReason: String?
    /// The key point that waits for the owner to look at it, and its id:
    /// confirmed as the one the phone showed, so a page that is out of date
    /// confirms nothing.
    public var waitingPoint: String?
    public var waitingPointId: String?
    public var activeCards: Int?
    public var queuedCards: Int?
    public var doneCards: Int?
    public var totalCards: Int?

    public var isPaused: Bool { paused == true }
    public var isReplying: Bool { replying == true }
    public var isWaiting: Bool { !(waitingPoint ?? "").isEmpty }

    public init(id: String, name: String, members: [RoomMember]? = nil, goal: String? = nil, last: RoomPost? = nil,
                replying: Bool? = nil, paused: Bool? = nil, pauseReason: String? = nil, waitingPoint: String? = nil,
                waitingPointId: String? = nil,
                activeCards: Int? = nil, queuedCards: Int? = nil, doneCards: Int? = nil, totalCards: Int? = nil) {
        self.id = id
        self.name = name
        self.members = members
        self.goal = goal
        self.last = last
        self.replying = replying
        self.paused = paused
        self.pauseReason = pauseReason
        self.waitingPoint = waitingPoint
        self.waitingPointId = waitingPointId
        self.activeCards = activeCards
        self.queuedCards = queuedCards
        self.doneCards = doneCards
        self.totalCards = totalCards
    }

    /// The members as the page shows them; never nil.
    public var roster: [RoomMember] { members ?? [] }

    /// One line for the list: who said what last, or that a member is
    /// replying, or that the group has not spoken yet.
    public func preview(_ empty: String) -> String {
        if isReplying { return String(localized: "成员正在回复") }
        guard let last else { return empty }
        let text = last.text.split(separator: "\n").first.map(String.init) ?? ""
        return "\(last.sender)：\(text)"
    }
}

/// remote.room.list's answer; rooms is never nil.
public struct RoomListResponse: Codable, Sendable, Equatable {
    public var rooms: [RoomSummary]
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        rooms = (try? c.decodeIfPresent([RoomSummary].self, forKey: .rooms)) ?? []
    }
    public init(rooms: [RoomSummary]) { self.rooms = rooms }
}

/// remote.room.history's answer: the newest posts, oldest first, the room
/// as it was read, and how many older ones the desktop still keeps.
public struct RoomHistoryResponse: Codable, Sendable, Equatable {
    public var roomId: String
    public var room: RoomSummary
    public var posts: [RoomPost]
    public var before: Int?
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        roomId = try c.decode(String.self, forKey: .roomId)
        room = (try? c.decode(RoomSummary.self, forKey: .room)) ?? RoomSummary(id: "", name: "")
        posts = (try? c.decodeIfPresent([RoomPost].self, forKey: .posts)) ?? []
        before = try? c.decodeIfPresent(Int.self, forKey: .before)
    }
}

private struct BotEventEnvelope: Decodable {
    var botId: String?
    var home: String?
    var botMessage: BotMessage?
}

/// Where 消息's own composer sends, decided once for every page that
/// draws it: to Index's own conversation when the desktop has it (she is
/// named as the desktop's SOUL.md names her), else a new task on the
/// built-in executor. A message never goes to a butler the desktop does
/// not have.
public enum ComposerTarget: Equatable, Sendable {
    /// Index's conversation: remote.bot.send to butlerBotID.
    case butler(String)
    /// A new task on the built-in executor in the default folder.
    case task(String)

    /// The placeholder of the composer.
    public var placeholder: String {
        switch self {
        case .butler(let name): return String(localized: "给 \(name) 发消息…")
        case .task(let name): return String(localized: "给 \(name) 发消息…")
        }
    }

    /// Whether this sends to Index's conversation.
    public var isButler: Bool {
        if case .butler = self { return true }
        return false
    }

    /// The options button beside the composer: only a task takes where it
    /// runs, by whom, its mode and model; the butler's conversation takes
    /// none, so none is shown.
    public var showsTaskOptions: Bool {
        if case .task = self { return true }
        return false
    }

    /// What the snapshot says. executorName is what the phone calls the
    /// built-in executor ("内置执行者"); butlerName the desktop's name for
    /// Index ("Index" unless renamed).
    public static func of(assistant: Bool, butlerName: String, executorName: String) -> ComposerTarget {
        assistant ? .butler(butlerName) : .task(executorName)
    }
}
