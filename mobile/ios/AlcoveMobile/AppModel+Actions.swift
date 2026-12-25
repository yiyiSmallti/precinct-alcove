import AlcoveKit
import Foundation

/// What the phone asks of the computer in front.
extension AppModel {
    // MARK: actions

    func live() throws -> RemoteSession {
        guard let s = session else { throw AlcoveError.notConnected }
        return s
    }

    /// Starts a task (sessionID nil) or sends a follow-up. Returns the
    /// session the message went to.
    @discardableResult
    func send(workspace ws: String, session sid: String?, text: String, runtimeKind: String? = nil, permission: String? = nil, messageID: UUID = UUID()) async throws -> String {
        let r = try await live().send(workspaceID: ws, sessionID: sid, text: text, runtimeKind: runtimeKind, permission: permission, messageID: messageID)
        if transcripts[r.sessionId] == nil {
            _ = transcript(workspace: r.workspaceId, session: r.sessionId)
        }
        scheduleRefresh()
        return r.sessionId
    }

    /// The tier new tasks get on the desktop.
    var defaultPermission: String { settings?.defaultPermission ?? Permission.workspace }

    /// Whether a new conversation of kind ("" the desktop's default) runs on Index.
    func runsOnIndex(_ kind: String) -> Bool {
        let k = kind.isEmpty ? (settings?.defaultRuntime ?? "") : kind
        return k.isEmpty || k == Permission.indexKind
    }

    /// Changes a task's permission tier or Index mode on the desktop; an
    /// Index session running there takes it from its next tool call.
    func setPermission(workspace ws: String, task id: String, to tier: String) async {
        if var snap = snapshot, let i = snap.tasks[ws]?.firstIndex(where: { $0.id == id }) {
            snap.tasks[ws]?[i].permission = tier == Permission.workspace ? nil : tier
            snapshot = snap
        }
        do { try await live().setPermission(workspaceID: ws, taskID: id, permission: tier) } catch { report(error) }
        await refresh()
    }

    func cancel(workspace ws: String, session sid: String) async {
        do { _ = try await live().cancel(workspaceID: ws, sessionID: sid) } catch { report(error) }
    }

    /// Types into a terminal session as its keyboard would. Keys go in the
    /// order typed, one send at a time (see TerminalInputQueue); a send that
    /// fails drops what was queued behind it and says why.
    func typeIntoTerminal(workspace ws: String, session sid: String, _ data: Data) {
        let queue: TerminalInputQueue
        if let q = terminalInputs[sid] {
            queue = q
        } else {
            queue = TerminalInputQueue(send: { [weak self] data in
                guard let self else { return }
                let s = try await self.live()
                try await s.terminalInput(workspaceID: ws, sessionID: sid, data: data)
            }, onError: { [weak self] error in
                Task { @MainActor in self?.report(error) }
            })
            terminalInputs[sid] = queue
        }
        Task { await queue.enqueue(data) }
    }

    /// Opens again a terminal session whose program exited, as the
    /// desktop's 继续 button does.
    func resumeTerminal(workspace ws: String, session sid: String) async {
        do {
            try await live().resumeTerminal(workspaceID: ws, sessionID: sid)
        } catch {
            report(error)
        }
        await refresh()
    }

    func answer(_ a: PendingApproval, allow: Bool) async {
        do {
            try await live().answerApproval(requestID: a.id, outcome: allow ? "allowed-once" : "rejected")
            pending.resolved(a.id)
            noteWaiting()
        } catch {
            report(error)
        }
    }

    /// A task's changes and the comments on them (ADR 0018, 0019).
    func diff(workspace: String, task: String) async throws -> (TaskDiff, [ReviewComment]) {
        let r = try live()
        let d = try await r.diff(workspaceID: workspace, taskID: task)
        let cs = try await r.reviewList(workspaceID: workspace, taskID: task)
        return (d, cs)
    }

    /// Adds comments and sends every unsent one to the task's agent.
    func sendReview(workspace: String, task: String, add: [ReviewComment]) async -> [ReviewComment]? {
        do {
            let cs = try await live().reviewSend(workspaceID: workspace, taskID: task, add: add)
            scheduleRefresh()
            return cs
        } catch {
            report(error)
            return nil
        }
    }

    /// A panel task's button, as the desktop panel presses it.
    func press(_ t: PanelTask, _ a: PanelAction) async {
        do {
            try await live().taskAction(plugin: t.plugin, id: t.id, action: a.id)
            scheduleRefresh()
        } catch {
            report(error)
        }
    }

    func answer(_ q: PendingQuestion, _ answers: [QuestionAnswer]) async -> Bool {
        do {
            try await live().answerQuestion(requestID: q.id, answers: answers)
            pending.resolved(q.id)
            noteWaiting()
            return true
        } catch {
            report(error)
            return false
        }
    }

    func stop(_ r: RuntimeInfo) async {
        do {
            try await live().stopRuntime(r.key)
            scheduleRefresh()
        } catch {
            report(error)
        }
    }

    // MARK: bots (ADR 0012)

    func bot(id: String) -> BotSummary? { bots.first { $0.id == id } }

    func upsertBotMessage(botID: String, message: BotMessage) {
        var list = botMessages[botID] ?? []
        if let i = list.firstIndex(where: { $0.id == message.id }) {
            list[i] = message
        } else {
            list.append(message)
        }
        botMessages[botID] = list
    }

    func loadBotHistory(_ botID: String) async {
        guard let s = session, !botLoading.contains(botID) else { return }
        let desk = activeID
        botLoading.insert(botID)
        defer { botLoading.remove(botID) }
        do {
            let res = try await s.botHistory(botID: botID)
            // The same desktop's answer holds after its session was replaced.
            guard desk == activeID else { return }
            var merged = res.messages
            for existing in botMessages[botID] ?? [] where !merged.contains(where: { $0.id == existing.id }) {
                merged.append(existing)
            }
            botMessages[botID] = merged
        } catch {
            // Older desktop without remote.bot.history: keep any live pushed messages.
        }
    }

    func sendToBot(_ botID: String, text: String) async -> Bool {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return false }
        let desk = activeID
        let id = UUID().uuidString
        let now = Date()
        do {
            try await live().botSend(botID: botID, id: id, text: trimmed, ts: now)
            guard desk == activeID else { return false }
            upsertBotMessage(botID: botID, message: BotMessage(id: id, from: "me", text: trimmed, ts: now, status: "sent"))
            return true
        } catch {
            if desk == activeID { report(error) }
            return false
        }
    }

    func performBotAction(_ botID: String, messageID: String, action: String) async {
        let desk = activeID
        do {
            try await live().botAction(botID: botID, messageID: messageID, action: action)
            guard desk == activeID else { return }
            scheduleRefresh()
            await loadBotHistory(botID)
        } catch {
            if desk == activeID { report(error) }
        }
    }

    // MARK: projects and desktop settings

    var settings: DesktopSettings? { snapshot?.settings }
    var credentials: [CredentialInfo] { snapshot?.credentials ?? [] }
    var models: [ModelChoice] { snapshot?.models ?? [] }
    /// The model tasks run on, as the desktop picks it.
    var currentModel: ModelChoice? { snapshot?.currentModel }

    /// The folders in path on the desktop; nil is its home folder.
    func dirs(_ path: String?) async throws -> DirsListing {
        try await live().dirs(path: path)
    }

    /// Adds a project on dir, or on a new folder in dir; throws so the
    /// sheet can say what went wrong where it was asked.
    func createProject(name: String, dir: String, newFolder: String? = nil) async throws -> Workspace {
        let w = try await live().createWorkspace(name: name, dir: dir, newFolder: newFolder)
        await refresh()
        return w
    }

    func renameProject(_ id: String, to name: String) async {
        let name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty, var snap = snapshot, let i = snap.workspaces.firstIndex(where: { $0.id == id }) else { return }
        snap.workspaces[i].name = name
        snapshot = snap
        do { try await live().renameWorkspace(id: id, name: name) } catch { report(error) }
        await refresh()
    }

    /// Forgets a project on the desktop: its runtimes stop and its
    /// conversations go; the folder stays.
    func removeProject(_ id: String) async {
        do {
            try await live().removeWorkspace(id: id)
            transcripts.remove { $0.workspaceID == id }
        } catch {
            report(error)
        }
        await refresh()
    }

    /// Changes the desktop's settings; the phone shows the change at once.
    func changeSettings(_ change: @escaping (DesktopSettings) -> DesktopSettings) async {
        if var snap = snapshot {
            snap.settings = change(snap.settings)
            snapshot = snap
        }
        do { try await live().updateSettings(change) } catch { report(error) }
        await refresh()
    }

    /// Runs tasks on m (its credential becomes the default one).
    func setModel(_ m: ModelChoice) async {
        if var snap = snapshot {
            snap.settings = snap.settings.setting("defaultCredential", .string(m.credential))
            if let i = snap.credentials.firstIndex(where: { $0.id == m.credential }) { snap.credentials[i].model = m.model }
            for i in snap.models.indices where snap.models[i].credential == m.credential {
                snap.models[i].current = snap.models[i].model == m.model
            }
            snapshot = snap
        }
        do { try await live().setModel(credentialID: m.credential, model: m.model) } catch { report(error) }
        await refresh()
    }

    /// Gives m the context size tokens, one of its sizes; 0 is automatic.
    func setContext(_ m: ModelChoice, tokens: Int) async {
        if var snap = snapshot, let i = snap.models.firstIndex(where: { $0.credential == m.credential && $0.model == m.model }) {
            snap.models[i].context = tokens
            snapshot = snap
        }
        do { try await live().setContext(credentialID: m.credential, model: m.model, tokens: tokens) } catch { report(error) }
        await refresh()
    }
}
