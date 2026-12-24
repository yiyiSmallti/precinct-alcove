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
