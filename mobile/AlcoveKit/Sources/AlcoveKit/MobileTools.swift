import Foundation

public struct ProjectFile: Decodable, Identifiable, Sendable {
    public var path: String
    public var directory: Bool
    public var size: Int
    public var line: Int?
    public var id: String { path }
}

public struct ProjectFolder: Decodable, Sendable {
    public var entries: [ProjectFile]
    public var truncated: Bool
}

public struct FilePreview: Decodable, Sendable {
    public var revision: String
    public var text: String?
    public var mime: String?
    public var data: Data?
}

public struct GitChange: Decodable, Identifiable, Sendable {
    public var path: String
    public var status: String
    public var id: String { path }
    public var staged: Bool { status.first != " " && status.first != "?" }
    public var unstaged: Bool { status.last != " " }
}

public struct GitStatus: Decodable, Sendable {
    public var branch: String
    public var revision: String?
    public var files: [GitChange]
}

public struct PullRequest: Decodable, Identifiable, Sendable {
    public var number: Int
    public var title, body, url, headRefName, baseRefName, headRefOid: String
    public var isDraft: Bool
    public internal(set) var checksBase: Bool?
    public var mergeable, reviewDecision: String?
    public var id: Int { number }
}

public struct MobileAutomation: Decodable, Identifiable, Sendable {
    public var bot, botName, name, prompt, cron: String
    public var workspaceName, tz: String?
    public var paused: Bool?
    public var next, last: Date?
    public var id: String
}

public struct BotSkill: Decodable, Identifiable, Sendable {
    public var name, description, scope, plugin: String
    public var selected, available: Bool
    public var id: String { name }
}

public struct BotSettings: Codable, Identifiable, Sendable {
    public var id = ""
    public var name = ""
    public var signature = ""
    public var soul = ""
    public var revision = ""
    public var canManageSkills: Bool?
    public var skillChanges: [String: Bool]?
    public init() {}
}

public struct TokenUsage: Decodable, Sendable {
    public struct Counts: Decodable, Sendable {
        public var Total, Replies, Input, Output, CacheRead, CacheWrite: Int
        public var Name, ID, Day: String?
    }
    public var Total, Month: Counts
    public var Days, Workspaces: [Counts]?
}

public extension RemoteSession {
    func projectFiles(_ workspace: String, path: String, query: String) async throws -> ProjectFolder {
        try await rpc.call(query.isEmpty ? "remote.files.list" : "remote.files.search",
                           ["workspaceId": workspace, "path": path, "query": query], as: ProjectFolder.self)
    }

    func preview(_ workspace: String, path: String) async throws -> FilePreview {
        try await rpc.call("remote.files.read", ["workspaceId": workspace, "path": path], as: FilePreview.self)
    }

    func saveFile(_ workspace: String, path: String, revision: String, text: String) async throws -> String {
        struct Reply: Decodable { let revision: String }
        return try await rpc.call("remote.files.write", ["workspaceId": workspace, "path": path,
                                  "revision": revision, "text": text], as: Reply.self).revision
    }

    func gitStatus(_ workspace: String) async throws -> GitStatus {
        try await rpc.call("remote.git.status", ["workspaceId": workspace], as: GitStatus.self)
    }

    func stage(_ workspace: String, paths: [String]) async throws {
        struct Params: Encodable { let workspaceId: String; let paths: [String] }
        _ = try await rpc.call("remote.git.stage", Params(workspaceId: workspace, paths: paths), as: RPCConnection.Empty.self)
    }

    func commit(_ workspace: String, message: String, reviewed: GitStatus) async throws {
        guard let revision = reviewed.revision, !revision.isEmpty else {
            throw AlcoveError.refused(String(localized: "请先更新电脑端以校验提交内容"))
        }
        _ = try await rpc.call("remote.git.commit", ["workspaceId": workspace, "message": message,
                               "branch": reviewed.branch, "revision": revision],
                               as: RPCConnection.Empty.self, timeout: 100)
    }

    func push(_ workspace: String, confirmedBranch: String) async throws {
        struct Params: Encodable { let workspaceId, head: String; let confirmed = true }
        _ = try await rpc.call("remote.git.push", Params(workspaceId: workspace, head: confirmedBranch),
                               as: RPCConnection.Empty.self, timeout: 100)
    }

    func pullRequests(_ workspace: String) async throws -> [PullRequest] {
        struct Reply: Decodable { let prs: [PullRequest]; let checksBase: Bool? }
        let reply = try await rpc.call("remote.pr.list", ["workspaceId": workspace], as: Reply.self, timeout: 130)
        return reply.prs.map { pr in
            var checked = pr
            checked.checksBase = reply.checksBase
            return checked
        }
    }

    func merge(_ workspace: String, confirmedPR: PullRequest, strategy: String) async throws {
        struct Params: Encodable {
            let workspaceId, head, base, strategy: String
            let number: Int
            let confirmed = true
        }
        guard confirmedPR.checksBase == true else {
            throw AlcoveError.refused(String(localized: "请先更新电脑端以校验合并目标"))
        }
        let p = Params(workspaceId: workspace, head: confirmedPR.headRefOid, base: confirmedPR.baseRefName,
                       strategy: strategy, number: confirmedPR.number)
        _ = try await rpc.call("remote.pr.merge", p, as: RPCConnection.Empty.self, timeout: 130)
    }

    func startShell(_ workspace: String) async throws -> String {
        struct Reply: Decodable { let sessionId: String }
        return try await rpc.call("remote.terminal.start", ["workspaceId": workspace, "program": "shell"], as: Reply.self).sessionId
    }

    func automations() async throws -> [MobileAutomation] {
        struct Reply: Decodable { let automations: [MobileAutomation]? }
        return try await rpc.call("remote.automation.list", RPCConnection.Empty(), as: Reply.self).automations ?? []
    }

    func pause(_ item: MobileAutomation, paused: Bool) async throws {
        struct Params: Encodable { let id, bot: String; let paused: Bool }
        _ = try await rpc.call("remote.automation.setPaused", Params(id: item.id, bot: item.bot, paused: paused), as: RPCConnection.Empty.self)
    }

    func personalBots() async throws -> [BotSettings] {
        struct Reply: Decodable { let bots: [BotSettings] }
        return try await rpc.call("remote.bot.list", RPCConnection.Empty(), as: Reply.self).bots
    }

    func botSkills(_ id: String) async throws -> [BotSkill] {
        struct Reply: Decodable { let skills: [BotSkill] }
        return try await rpc.call("remote.bot.skills", ["id": id], as: Reply.self).skills
    }

    func saveBot(_ bot: BotSettings) async throws -> BotSettings {
        try await rpc.call("remote.bot.save", bot, as: BotSettings.self)
    }

    func tokenUsage() async throws -> TokenUsage {
        try await rpc.call("remote.usage", RPCConnection.Empty(), as: TokenUsage.self, timeout: 90)
    }
}

/// The @ picker of a group's composer: which members match the @ being
/// typed, and the text after one is chosen. Pure, so the phone's tests
/// cover it without a desktop.
public enum RoomMention {
    /// Everyone, as the desktop's own picker offers it.
    public static let everyone = RoomMember(id: "", name: "所有人", avatar: nil)

    /// The members to offer for an @ at the caret: the query is what follows
    /// the @ up to the caret. nil when the caret is not in an @ mention.
    public static func query(in text: String, caret: Int) -> (start: Int, word: String)? {
        guard caret >= 0, caret <= text.count else { return nil }
        let chars = Array(text)
        var i = caret - 1
        // Walk back over the name characters allowed in a mention.
        while i >= 0, !isBoundary(chars[i]) { i -= 1 }
        guard i >= 0, chars[i] == "@" else { return nil }
        // An @ inside a word (an email, a @@) is not a mention.
        if i > 0, !isBoundary(chars[i - 1]) { return nil }
        let word = String(chars[(i + 1)..<caret])
        guard !word.contains(" ") else { return nil }
        return (i, word.lowercased())
    }

    /// The members whose name has word in it, by the desktop's rules: an
    /// empty word offers everyone; 所有人 is offered when it matches too.
    public static func matches(_ word: String, in members: [RoomMember]) -> [RoomMember] {
        var out = members.filter { word.isEmpty || $0.name.lowercased().hasPrefix(word) || $0.name.lowercased().contains(word) }
        if word.isEmpty || "所有人".hasPrefix(word) || "everyone".hasPrefix(word) { out.append(everyone) }
        return out
    }

    /// text with the mention at (start, caret) replaced by @name and a
    /// space, the caret after it.
    public static func insert(_ text: String, start: Int, caret: Int, member: RoomMember) -> (text: String, caret: Int) {
        let chars = Array(text)
        let head = String(chars[..<start])
        let tail = String(chars[caret...])
        let mention = member.mention + " "
        return (head + mention + tail, head.count + mention.count)
    }

    /// The @ the desktop refuses: a name that is no member's.
    public static func unknownMentions(in text: String, members: [RoomMember]) -> [String] {
        let chars = Array(text)
        var found: [String] = []
        var i = 0
        while i < chars.count {
            guard chars[i] == "@", i == 0 || isBoundary(chars[i - 1]) else { i += 1; continue }
            var j = i + 1
            while j < chars.count, !isBoundary(chars[j]) { j += 1 }
            let name = String(chars[(i + 1)..<j])
            if !name.isEmpty, name != "所有人", name != "everyone", !members.contains(where: { $0.name.caseInsensitiveCompare(name) == .orderedSame }) {
                found.append(name)
            }
            i = j
        }
        return found
    }

    /// A character that ends a name: whitespace, punctuation the desktop
    /// treats as a boundary, or an @.
    static func isBoundary(_ c: Character) -> Bool {
        c.isWhitespace || c == "@" || c == "/" || c == "\\" || ".,:;!?()[]{}<>\"'“”".contains(c)
    }
}

/// What a group's page decides about its header and composer, kept apart
/// from the views so the phone's tests cover it.
public enum RoomRules {
    /// What the header shows the group waiting for, and which buttons clear
    /// it: a key point reached (看过了，继续), the owner's pause (继续), or
    /// both when the point's wait and a pause are both on.
    public static func waiting(_ room: RoomSummary) -> (title: String, confirm: Bool, resume: Bool)? {
        guard room.isWaiting || room.isPaused else { return nil }
        if room.isWaiting {
            return (String(localized: "关键节点「\(room.waitingPoint ?? "")」等你看过"), true, room.isPaused)
        }
        return (String(localized: "群已暂停"), false, true)
    }

    /// The id to confirm with: the one the desktop listed for the waiting
    /// point. The desktop refuses one that is not waiting any more, so a
    /// page that is out of date confirms nothing.
    public static func pointToConfirm(in room: RoomSummary) -> String? {
        room.isWaiting ? room.waitingPointId : nil
    }

    /// Where the words go after a send failed. The desktop turning them down
    /// for good (a bad @, too long) leaves them in the composer to be fixed;
    /// a failure on the way (no connection, no answer) moves them to a
    /// bubble that retries with the same id, so the composer is free and the
    /// message goes in once however many times it is tried.
    public static func afterFailure(refused: Bool) -> (composerKeeps: Bool, bubbleHolds: Bool) {
        (refused, !refused)
    }

    /// The members an @ may offer, as the desktop's own picker does: the
    /// room's, and 所有人.
    public static func mentionChoices(_ word: String, in room: RoomSummary) -> [RoomMember] {
        RoomMention.matches(word, in: room.roster)
    }
}
