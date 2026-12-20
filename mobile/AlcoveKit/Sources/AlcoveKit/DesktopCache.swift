import CryptoKit
import Foundation

/// What the phone keeps of a computer to show its projects, and start
/// conversations in them, while it cannot be reached. No keys, settings,
/// approvals or words of any conversation: names, folders and titles.
public struct SavedDesktop: Codable, Sendable, Equatable {
    struct Session: Codable, Sendable, Equatable {
        var id, title: String
        var runtime, permission, handedTo, branch, program: String?
        var exited: Bool?
        var updatedAt: Date?
    }

    struct Project: Codable, Sendable, Equatable {
        var id, name, dir: String
        var owner: String?
        var sessions: [Session]
    }

    struct Runtime: Codable, Sendable, Equatable {
        var kind, title: String
        var readOnly: Bool?
    }

    /// The computer it is of. One with another key is another computer.
    public let publicKey: Data
    public let savedAt: Date
    var role, agent, defaultRuntime, defaultPermission: String
    var scratch: String?
    var projects: [Project]
    var runtimes: [Runtime]

    public init(_ s: RemoteSnapshot, publicKey: Data, at now: Date) {
        self.publicKey = publicKey
        savedAt = now
        role = s.role
        agent = s.soul?.name ?? ""
        defaultRuntime = s.settings.defaultRuntime
        defaultPermission = s.settings.defaultPermission
        scratch = s.scratchId
        projects = s.workspaces.map { w in
            Project(id: w.id, name: w.name, dir: w.dir, owner: w.owner, sessions: (s.tasks[w.id] ?? []).map { t in
                Session(id: t.id, title: t.title, runtime: t.runtime, permission: t.permission, handedTo: t.handedTo,
                        branch: t.worktree?.branch, program: t.terminal?.program, exited: t.terminal?.exited, updatedAt: t.updatedAt)
            })
        }
        runtimes = (s.availableRuntimes ?? []).filter(\.ready).map { Runtime(kind: $0.kind, title: $0.title, readOnly: $0.readOnly) }
    }

    public func sameContent(as other: SavedDesktop) -> Bool {
        publicKey == other.publicKey && role == other.role && agent == other.agent && defaultRuntime == other.defaultRuntime
            && defaultPermission == other.defaultPermission && scratch == other.scratch && projects == other.projects
            && runtimes == other.runtimes
    }

    /// The computer as it was, for the pages that read a snapshot. What was
    /// not kept is empty.
    public func snapshot(of desktop: TrustedDesktop) -> RemoteSnapshot {
        RemoteSnapshot(
            device: DeviceInfo(deviceId: desktop.deviceID, deviceName: desktop.deviceName), role: role, scratchId: scratch,
            workspaces: projects.map { Workspace(id: $0.id, name: $0.name, dir: $0.dir, owner: $0.owner) },
            tasks: Dictionary(projects.map { p in (p.id, p.sessions.map { s in
                TaskMeta(id: s.id, title: s.title, runtime: s.runtime,
                         worktree: s.branch.map { WorktreeInfo(name: "", branch: $0) },
                         terminal: s.program.map { TerminalMeta(program: $0, exited: s.exited) },
                         updatedAt: s.updatedAt, permission: s.permission, handedTo: s.handedTo)
            }) }, uniquingKeysWith: { a, _ in a }),
            availableRuntimes: runtimes.map { RuntimeProvider(kind: $0.kind, title: $0.title, ready: true, readOnly: $0.readOnly) },
            soul: agent.isEmpty ? nil : AgentSoul(name: agent),
            settings: DesktopSettings(raw: .object(["defaultRuntime": .string(defaultRuntime), "defaultPermission": .string(defaultPermission)])),
            capturedAt: savedAt)
    }
}

/// One SavedDesktop per paired computer, in a folder of its own that is
/// protected while the phone is locked and left out of backups. Calls take
/// effect in the order made.
public final class DesktopCache: @unchecked Sendable {
    private let folder: URL
    private let q = DispatchQueue(label: "alcove.desktop-cache", qos: .utility)
    private var last: [String: SavedDesktop] = [:]

    public init(folder: URL) { self.folder = folder }

    private func file(_ id: String) -> URL {
        let name = SHA256.hash(data: Data(id.utf8)).map { String(format: "%02x", $0) }.joined()
        return folder.appendingPathComponent(name + ".desktop")
    }

    /// What was saved of desktop, nil when there is none, when it cannot be
    /// read now (the phone is locked), or when it is of another key: that
    /// is deleted.
    public func load(_ desktop: TrustedDesktop) -> SavedDesktop? {
        q.sync {
            let file = file(desktop.id)
            guard !desktop.publicKey.isEmpty, let data = try? Data(contentsOf: file) else { return nil }
            guard let saved = try? PropertyListDecoder().decode(SavedDesktop.self, from: data),
                  saved.publicKey == desktop.publicKey else {
                try? FileManager.default.removeItem(at: file)
                last[desktop.id] = nil
                return nil
            }
            last[desktop.id] = saved
            return saved
        }
    }

    /// Saves desktop as snapshot shows it. The same content is written again
    /// only to keep its date within five minutes.
    public func save(_ snapshot: RemoteSnapshot, of desktop: TrustedDesktop, at now: Date = Date()) {
        guard !desktop.isDemo, !desktop.publicKey.isEmpty else { return }
        q.async { [self] in
            let saved = SavedDesktop(snapshot, publicKey: desktop.publicKey, at: now)
            if let old = last[desktop.id], old.sameContent(as: saved), now.timeIntervalSince(old.savedAt) < 300 { return }
            do {
                var dir = folder
                try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
                #if os(iOS)
                var flags = URLResourceValues()
                flags.isExcludedFromBackup = true
                try dir.setResourceValues(flags)
                #endif
                try PropertyListEncoder().encode(saved).write(to: file(desktop.id), options: [.atomic, .completeFileProtection])
                last[desktop.id] = saved
            } catch {} // Missing it only means no projects while offline.
        }
    }

    public func forget(_ id: String) {
        q.sync {
            last[id] = nil
            try? FileManager.default.removeItem(at: file(id))
        }
    }

    /// Deletes what is left of computers no longer paired.
    public func keep(only ids: [String]) {
        q.async { [self] in
            let known = Set(ids.map { file($0).lastPathComponent })
            for f in (try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)) ?? []
            where !known.contains(f.lastPathComponent) { try? FileManager.default.removeItem(at: f) }
        }
    }
}
