import AlcoveKit
import SwiftUI

@MainActor @Observable
final class MobileMail {
    private(set) var store = MessageOutbox()
    private(set) var sending: UUID?
    private var timer: Task<Void, Never>?
    private let url = URL.applicationSupportDirectory.appending(path: "MobileMail/messages.plist")
    private(set) var storageError: String?
    private var loadFailure: Error?

    init() {
        if FileManager.default.fileExists(atPath: url.path) {
            do { store = try MessageOutbox.restore(from: Data(contentsOf: url)) }
            catch { loadFailure = error; storageError = error.localizedDescription }
        }
    }

    private func persist(_ updated: MessageOutbox) throws {
        if let loadFailure { throw loadFailure }
        timer?.cancel()
        var folder = url.deletingLastPathComponent()
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        var flags = URLResourceValues()
        flags.isExcludedFromBackup = true
        try folder.setResourceValues(flags)
        try PropertyListEncoder().encode(updated).write(to: url, options: [.atomic, .completeFileProtection])
        store = updated
        storageError = nil
    }

    func save(_ draft: ChatDraft, at target: ChatAddress) {
        store.save(draft, at: target)
        timer?.cancel()
        timer = Task {
            do { try await Task.sleep(for: .milliseconds(300)) } catch { return }
            flush()
        }
    }

    func flush() {
        do { try persist(store) }
        catch { storageError = error.localizedDescription }
    }

    func forget(_ id: String) {
        store.forget(id)
        flush()
    }

    func enqueue(_ draft: ChatDraft, at address: ChatAddress) throws {
        var updated = store
        updated.enqueue(draft, at: address)
        try persist(updated)
    }

    func resolve(_ item: OutgoingMessage, retry: Bool, model: AppModel) {
        guard item.id != sending else { return }
        var updated = store
        if retry { updated.pause(item.id, false) }
        else { updated.remove(item.id) }
        do {
            try persist(updated)
            drain(model)
        } catch { model.report(error) }
    }

    func drain(_ model: AppModel) {
        guard sending == nil, let id = model.activeID, model.online, !model.readOnly,
              let item = store.next(for: id) else { return }
        sending = item.id
        Task {
            defer { sending = nil; drain(model) }
            guard model.activeID == id, model.online, !model.readOnly else { return }
            let address = item.address
            do {
                if let sid = address.session {
                    guard let task = model.task(address.workspace, sid), !task.isHandedOff, task.terminal == nil
                    else { throw AlcoveError.refused(String(localized: "会话已不可用")) }
                }
                _ = try await model.live().deliver(item.draft, to: address, queued: true)
                store.remove(item.id)
                flush()
                if model.activeID == id { await model.refresh() }
            } catch {
                store.pause(item.id, true)
                flush()
                model.report(error)
            }
        }
    }
}

struct OutboxPanel: View {
    @Environment(AppModel.self) private var model
    @State private var removing: OutgoingMessage?
    @State private var retry: OutgoingMessage?

    var body: some View {
        List {
            if model.mail.store.queue.isEmpty { Text("没有待发送消息") }
            ForEach(model.mail.store.queue) { item in
                let a = item.address
                VStack(alignment: .leading, spacing: 8) {
                    Text(model.desktops.first { $0.id == a.desktop }?.deviceName ?? a.desktop).font(.headline)
                    if a.desktop == model.activeID {
                        Text(model.place(a.workspace))
                        if let sid = a.session { Text(model.task(a.workspace, sid)?.title ?? sid).font(.caption) }
                    }
                    Text(item.draft.text).textSelection(.enabled)
                    ForEach(item.draft.files.indices, id: \.self) { index in Text(item.draft.files[index].name).font(.caption) }
                    if model.mail.sending == item.id { ProgressView() }
                    else {
                        HStack {
                            if item.paused {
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

extension Composer {
    var destination: ChatAddress? {
        guard let host = model.activeID else { return nil }
        switch mode {
        case .new(let target):
            let choice = target.wrappedValue
            guard let ws = choice.workspace ?? model.scratchID ?? model.workspaces.first?.id else { return nil }
            return ChatAddress(desktop: host, workspace: ws, session: nil,
                               runtime: choice.kind.isEmpty ? nil : choice.kind,
                               permission: choice.permission.isEmpty ? nil : choice.permission)
        case .follow(let t):
            return ChatAddress(desktop: host, workspace: t.workspaceID, session: t.sessionID)
        }
    }

    var supportsMail: Bool {
        if case .follow(let t) = mode, model.isTerminal(t.workspaceID, t.sessionID) { return false }
        return model.active?.isDemo == false
    }

    func submit() {
        guard let address = destination, !sending else { return }
        let submitted = draft
        let message = ChatDraft(submitted.trimmingCharacters(in: .whitespacesAndNewlines), files: attachments)
        guard !message.text.isEmpty || !message.files.isEmpty else { return }
        let waiting = model.mail.store.queue.contains { $0.address == address }
        if !model.online || waiting {
            guard supportsMail else { return }
            do {
                try model.mail.enqueue(message, at: address)
                draft = ""
                attachments = []
                model.mail.drain(model)
            } catch { model.report(error) }
            return
        }
        sending = true
        Task {
            defer { sending = false }
            guard model.activeID == address.desktop else { return }
            do {
                let sid: String
                if message.files.isEmpty {
                    sid = try await model.send(workspace: address.workspace, session: address.session, text: message.text,
                                               runtimeKind: address.runtime, permission: address.permission)
                } else {
                    sid = try await model.live().deliver(message, to: address, queued: false).sessionId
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
            } catch { model.report(error) }
        }
    }
}
