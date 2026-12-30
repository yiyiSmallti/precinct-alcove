import AlcoveKit
import SwiftUI

@MainActor @Observable
final class MobileMail {
    private(set) var store = MessageOutbox()
    private(set) var sending: UUID?
    private var timer: Task<Void, Never>?
    private var again: Task<Void, Never>?
    private let archive = MailArchive(url: URL.applicationSupportDirectory.appending(path: "MobileMail/messages.plist"))
    private(set) var storageError: String?
    private(set) var ready = false
    /// The saved messages cannot be read now. Sending online goes on
    /// without them; nothing is queued or saved until they can be.
    private(set) var loadFailed = false
    private(set) var damaged = false
    /// Counts loads that succeeded after a failed one.
    private(set) var recoveries = 0
    private var loading = false
    private var revision = 0
    private var forgottenWhileLoading = Set<String>()

    init() { load() }

    func load() {
        guard !ready, !loading else { return }
        loading = true
        Task {
            defer { loading = false }
            do {
                store = try await archive.load()
                damaged = await archive.damaged
                ready = true
                storageError = nil
                if loadFailed { loadFailed = false; recoveries += 1 }
                if !forgottenWhileLoading.isEmpty {
                    if damaged { discardDamaged() }
                    for id in forgottenWhileLoading { store.forget(id) }
                    forgottenWhileLoading.removeAll()
                    flush()
                }
            } catch {
                loadFailed = true
                storageError = String(localized: "暂时读不出保存的草稿和待发送消息，连上电脑时仍可发送：\(error.localizedDescription)")
            }
        }
    }

    var problem: String? {
        storageError ?? (damaged ? String(localized: "部分草稿或待发送消息已损坏，无法读取，其余不受影响") : nil)
    }

    func discardDamaged() {
        Task {
            do { try await archive.discardDamaged(); damaged = false } catch { storageError = error.localizedDescription }
        }
    }

    func save(_ draft: ChatDraft, at target: ChatAddress) {
        guard ready else { return }
        store.save(draft, at: target)
        timer?.cancel()
        timer = Task {
            do { try await Task.sleep(for: .milliseconds(300)) } catch { return }
            flush()
        }
    }

    func flush() { Task { await persist() } }

    /// Returns once the messages are saved, or could not be.
    func persist() async {
        guard ready else { return }
        timer?.cancel()
        revision += 1
        let version = revision
        let snapshot = store
        let background = UIApplication.shared.beginBackgroundTask(withName: "Save messages")
        defer { if background != .invalid { UIApplication.shared.endBackgroundTask(background) } }
        do {
            try await archive.write(snapshot, revision: version)
            if revision == version { storageError = nil }
        } catch {
            if revision == version { storageError = error.localizedDescription }
        }
    }

    /// Waits a moment for the saved messages to be read.
    func becomeReady() async -> Bool {
        load()
        for _ in 0..<30 where !ready { try? await Task.sleep(for: .milliseconds(100)) }
        return ready
    }

    func forget(_ id: String) {
        // Damaged records cannot say whose they are, and forgetting a
        // computer promises to delete everything kept for it.
        if damaged { discardDamaged() }
        guard ready else { forgottenWhileLoading.insert(id); load(); return }
        store.forget(id)
        flush()
    }

    /// failure: the message was tried under id already, attempt says where,
    /// and got that error.
    func enqueue(_ draft: ChatDraft, at address: ChatAddress, defaultPermission: String, id: UUID = UUID(),
                 attempt: SendAttempt = .waiting, failure: Error? = nil) {
        guard ready else { return }
        store.enqueue(draft, at: address, defaultPermission: defaultPermission, id: id, attempt: attempt)
        if let failure, attempt != .waiting { store.failed(id, refused: MessageOutbox.refused(failure)) }
        flush()
    }

    /// Tries again shortly, for a send cut off while still connected.
    private func drainSoon(_ model: AppModel) {
        again?.cancel()
        again = Task {
            try? await Task.sleep(for: .seconds(3))
            if !Task.isCancelled { drain(model) }
        }
    }

    func resolve(_ item: OutgoingMessage, retry: Bool, model: AppModel) {
        guard item.id != sending else { return }
        if retry {
            guard item.destination != nil, model.active?.publicKey == item.address.publicKey,
                  model.activeID == item.address.desktop else { return }
            store.pause(item.id, false)
        } else { store.remove(item.id) }
        flush()
        drain(model)
    }

    func drain(_ model: AppModel) {
        guard sending == nil, let host = model.active, !model.pairingReview.holds(host.id), model.synced, !model.readOnly,
              let item = store.next(for: host.id, publicKey: host.publicKey, sendOnce: model.snapshot?.sendOnce == true),
              let address = item.destination else { return }
        let id = host.id
        sending = item.id
        Task {
            var cutOff = false
            defer {
                sending = nil
                if cutOff { drainSoon(model) } else { drain(model) }
            }
            guard model.activeID == id, model.active?.publicKey == address.publicKey,
                  model.synced, !model.readOnly, store.queue.contains(where: { $0.id == item.id }) else { return }
            do {
                if let sid = address.session {
                    guard let task = model.task(address.workspace, sid), !task.isHandedOff, task.terminal == nil
                    else { throw AlcoveError.refused(String(localized: "会话已不可用")) }
                }
                let session = try model.live()
                // Known on disk before it leaves, should the app end meanwhile.
                store.sending(item.id, once: model.snapshot?.sendOnce == true)
                await persist()
                _ = try await session.deliver(item.draft, to: address, queued: true, messageID: item.id)
                store.remove(item.id)
                flush()
                if model.activeID == id { await model.refresh() }
            } catch {
                store.failed(item.id, refused: MessageOutbox.refused(error))
                flush()
                cutOff = store.queue.contains { $0.id == item.id && !$0.paused }
                if !cutOff { model.report(error) }
            }
        }
    }
}

struct OutboxPanel: View {
    @Environment(AppModel.self) private var model
    @State private var removing: OutgoingMessage?
    @State private var retry: OutgoingMessage?
    @State private var clearing = false

    var body: some View {
        List {
            if let problem = model.mail.problem {
                Section {
                    Text(problem).foregroundStyle(.red)
                    if model.mail.loadFailed { Button("重试") { model.mail.load() } }
                    if model.mail.damaged { Button("清除损坏的记录", role: .destructive) { clearing = true } }
                }
            }
            let legacy = model.mail.store.drafts.filter { $0.key.publicKey == nil }
            if !legacy.isEmpty {
                Section("旧版草稿") {
                    ForEach(Array(legacy.keys), id: \.self) { address in
                        if let draft = legacy[address] {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(address.desktop + " · " + address.workspace).font(.caption)
                                Text(draft.text).textSelection(.enabled)
                                ForEach(draft.files.indices, id: \.self) { i in Text(draft.files[i].name) }
                            }
                        }
                    }
                }
            }
            if model.mail.ready, model.mail.store.queue.isEmpty { Text("没有待发送消息") }
            ForEach(model.mail.store.queue) { item in
                let a = item.address
                VStack(alignment: .leading, spacing: 8) {
                    Text(model.desktops.first { $0.id == a.desktop }?.deviceName ?? a.desktop).font(.headline)
                    if a.desktop == model.activeID {
                        Text(model.place(a.workspace))
                        if a.session == nil, let tier = item.destination?.permission {
                            Text("权限：\(NSLocalizedString(Permission.label(tier), comment: ""))").font(.caption).foregroundStyle(Pc.ink3)
                        }
                        if let sid = a.session { Text(model.task(a.workspace, sid)?.title ?? sid).font(.caption) }
                    }
                    Text(item.draft.text).textSelection(.enabled)
                    ForEach(item.draft.files.indices, id: \.self) { index in Text(item.draft.files[index].name).font(.caption) }
                    if model.mail.sending == item.id { ProgressView() }
                    else {
                        HStack {
                            if item.destination == nil || model.desktops.first(where: { $0.id == a.desktop })?.publicKey != a.publicKey {
                                Text("无法核实收件电脑或任务权限，请重新撰写消息")
                            } else if item.paused {
                                Button("重新发送") { retry = item }
                                    .disabled(a.desktop != model.activeID || !model.online || model.readOnly)
                            } else { Text("等待发送").foregroundStyle(Pc.ink3) }
                            Spacer()
                            Button("移除", role: .destructive) { removing = item }
                        }.buttonStyle(.borderless)
                    }
                }
            }
        }
        .navigationTitle("待发送消息")
        .alert("清除损坏的记录？", isPresented: $clearing) {
            Button("清除", role: .destructive) { model.mail.discardDamaged() }
            Button("取消", role: .cancel) {}
        } message: { Text("这些草稿和消息已经读不出来，清除后无法恢复。") }
        .alert("移除待发送消息？", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), presenting: removing) { item in
            Button("移除", role: .destructive) { model.mail.resolve(item, retry: false, model: model) }
            Button("取消", role: .cancel) {}
        }
        .alert("电脑可能已经收到消息，仍要重发？", isPresented: Binding(get: { retry != nil }, set: { if !$0 { retry = nil } }), presenting: retry) { item in
            Button("重新发送") { model.mail.resolve(item, retry: true, model: model) }
            Button("取消", role: .cancel) {}
        }
    }
}

/// Why saved messages are missing, above the composer even while it takes
/// no text.
struct MailProblem: View {
    @Environment(AppModel.self) private var model
    @State private var details = false

    var body: some View {
        if let problem = model.mail.problem {
            HStack(alignment: .firstTextBaseline, spacing: 12) {
                Text(problem).foregroundStyle(Pc.danger).frame(maxWidth: .infinity, alignment: .leading)
                if model.mail.loadFailed { Button("重试") { model.mail.load() } }
                Button("查看") { details = true }
            }
            .font(.footnote)
            .tint(Pc.accent)
            .padding(.horizontal, 16)
            .padding(.top, 10)
            .sheet(isPresented: $details) { NavigationStack { OutboxPanel() } }
        }
    }
}

extension Composer {
    var destination: ChatAddress? {
        if toButler { return nil }
        guard let host = model.active, host.isDemo || model.mail.ready || model.mail.loadFailed else { return nil }
        switch mode {
        case .new(let target):
            let choice = target.wrappedValue
            guard let ws = choice.workspace ?? model.scratchID ?? model.workspaces.first?.id else { return nil }
            return ChatAddress(desktop: host.id, publicKey: host.publicKey, workspace: ws, session: nil,
                               runtime: choice.kind.isEmpty ? nil : choice.kind,
                               permission: choice.permission.isEmpty ? nil : choice.permission)
        case .follow(let t):
            return ChatAddress(desktop: host.id, publicKey: host.publicKey, workspace: t.workspaceID, session: t.sessionID)
        case .butler:
            return nil
        }
    }

    var supportsMail: Bool {
        if toButler { return false }
        if case .follow(let t) = mode, model.isTerminal(t.workspaceID, t.sessionID) { return false }
        return model.active?.isDemo == false
    }

    /// A message can wait for the computer to come back.
    var canQueue: Bool { supportsMail && model.mail.ready }

    func submit() {
        if toButler { submitToButler(); return }
        guard let address = destination, !sending else { return }
        let submitted = draft
        let message = ChatDraft(submitted.trimmingCharacters(in: .whitespacesAndNewlines), files: attachments)
        guard !message.text.isEmpty || !message.files.isEmpty else { return }
        let waiting = model.mail.store.queue.contains { $0.address == address }
        if !model.synced || waiting {
            guard canQueue else { return }
            model.mail.enqueue(message, at: address, defaultPermission: model.defaultPermission)
            draft = ""
            attachments = []
            model.mail.drain(model)
            return
        }
        sending = true
        let id = UUID()
        Task {
            defer { sending = false }
            guard model.activeID == address.desktop, model.active?.publicKey == address.publicKey else { return }
            do {
                let sid: String
                if message.files.isEmpty {
                    sid = try await model.send(workspace: address.workspace, session: address.session, text: message.text,
                                               runtimeKind: address.runtime, permission: address.permission, messageID: id)
                } else {
                    sid = try await model.live().deliver(message, to: address, queued: false, messageID: id).sessionId
                    await model.refresh()
                }
                guard destination == address else { return }
                if draft.hasPrefix(submitted) {
                    draft = String(draft.dropFirst(submitted.count).drop { $0.isWhitespace })
                }
                attachments = []
                if supportsMail { model.mail.save(ChatDraft(draft), at: address) }
                if address.session == nil && draft.isEmpty { focused.wrappedValue = false }
                sent(address.workspace, sid)
            } catch {
                // Cut off: whether it arrived is unknown. A computer that
                // drops repeats gets it again by itself, under the same id.
                if !MessageOutbox.refused(error), canQueue, model.sendsOnce(address.desktop) {
                    model.mail.enqueue(message, at: address, defaultPermission: model.defaultPermission, id: id, attempt: .once, failure: error)
                    if destination == address {
                        if draft.hasPrefix(submitted) { draft = String(draft.dropFirst(submitted.count).drop { $0.isWhitespace }) }
                        attachments = []
                    }
                    model.notice = String(localized: "发送中断，已放进待发送，连上后会自动重试，不会重复。")
                    model.mail.drain(model)
                } else { model.report(error) }
            }
        }
    }

    /// A message to the butler: remote.bot.send to her conversation, and her
    /// page opens over this one. What was written stays until it went.
    private func submitToButler() {
        guard canWrite, !sending else { return }
        let submitted = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !submitted.isEmpty else { return }
        sending = true
        Task {
            defer { sending = false }
            let start = model.botSequence
            guard await model.sendToBot(butlerBotID, text: submitted) else { return }
            model.butlerStart = start
            if draft.trimmingCharacters(in: .whitespacesAndNewlines) == submitted { draft = "" }
            attachments = []
            focused.wrappedValue = false
            sent("", butlerBotID)
        }
    }
}
