import AlcoveKit
import SwiftUI

/// The conversation open on the agent page.
struct OpenConversation: Hashable, Identifiable {
    var workspace: String
    var session: String
    var id: String { workspace + "/" + session }
}

/// Where a new conversation goes and who does it.
struct NewTarget: Equatable {
    /// nil: 默认文件夹 (最近会话, the conversations outside a project).
    var workspace: String?
    /// Empty: the desktop's default runtime.
    var kind = ""
    /// Empty: the desktop's default tier (Permission.tiers).
    var permission = ""
}

/// One conversation on paper, live, with the composer to continue it.
struct ConversationScreen: View {
    @Environment(AppModel.self) private var model
    var conversation: OpenConversation
    @Binding var showTerminal: Bool
    @Binding var answering: PendingQuestion?
    /// Opens pairing, for when the desktop no longer trusts this phone.
    var onRepair: () -> Void
    @State private var transcript: TaskTranscript?
    /// Kept here so switching between conversation and raw terminal views does
    /// not discard an unsent message.
    @State private var draft = ""

    var body: some View {
        let isTerm = model.isTerminal(conversation.workspace, conversation.session)
        let termInfo = model.terminalInfo(conversation.session)
        let program = termInfo?.program ?? model.task(conversation.workspace, conversation.session)?.terminal?.program ?? ""
        let unreadable = termInfo?.unreadable ?? ""
        let forceTerminal = isTerm && (program == "shell" || !unreadable.isEmpty)

        Group {
            if isTerm && (showTerminal || forceTerminal) {
                TerminalMirrorView(workspace: conversation.workspace, session: conversation.session, program: program, unreadable: unreadable.isEmpty ? nil : unreadable)
            } else if let transcript {
                Conversation(transcript: transcript, agent: agent, isTerminal: isTerm, showTerminal: $showTerminal, draft: $draft, answering: $answering, onRepair: onRepair)
            } else {
                Spinner(size: 22).frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .task {
            if transcript == nil { transcript = model.transcript(workspace: conversation.workspace, session: conversation.session) }
        }
    }

    /// Index, or the runtime / terminal program that runs this conversation.
    private var agent: String {
        if model.isTerminal(conversation.workspace, conversation.session) {
            return model.terminalTitle(conversation.workspace, conversation.session)
        }
        let kind = model.task(conversation.workspace, conversation.session)?.runtimeKind ?? "dsh"
        return kind == "dsh" ? model.agentName : model.runtimeTitle(kind)
    }
}

private struct Conversation: View {
    @Environment(AppModel.self) private var model
    var transcript: TaskTranscript
    var agent: String
    var isTerminal: Bool
    @Binding var showTerminal: Bool
    @Binding var draft: String
    @Binding var answering: PendingQuestion?
    var onRepair: () -> Void
    @State private var atBottom = true
    /// Set by sending: the list keeps up with the reply until you scroll.
    @State private var following = false
    @State private var resuming = false
    @FocusState private var focused: Bool

    var body: some View {
        let approvals = model.approvals.filter { $0.request.sessionId == transcript.sessionID }
        let questions = model.questions.filter { $0.request.sessionId == transcript.sessionID }
        let termInfo = isTerminal ? model.terminalInfo(transcript.sessionID) : nil
        let taskMeta = model.task(transcript.workspaceID, transcript.sessionID)
        let termAlive = termInfo?.alive ?? (taskMeta?.terminal?.exited != true)
        let items = ConversationItem.build(transcript.rows)
        let lastHeader = items.last { if case .header = $0 { return true } else { return false } }?.id
        let ends = ConversationItem.turnEnds(transcript.rows, running: transcript.running)
        let phase: IndexMark.Phase = !approvals.isEmpty || !questions.isEmpty || termInfo?.needsTerminal == true ? .waiting : transcript.running ? .working : .done
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 16) {
                    LinkStatus(onRepair: onRepair)
                    ConversationIntro(workspace: transcript.workspaceID, session: transcript.sessionID, agent: agent, isTerminal: isTerminal)
                        .padding(.bottom, 6)
                    if transcript.loading, transcript.rows.isEmpty {
                        Spinner(size: 22).frame(maxWidth: .infinity).padding(.top, 40)
                    }
                    if let e = transcript.loadError {
                        Banner(tone: .failed, text: "读取对话失败：\(e)") {
                            Button("重试") { Task { await model.load(transcript) } }.buttonStyle(.pc(.secondary))
                        }
                    }
                    if !transcript.loading, transcript.rows.isEmpty, transcript.loadError == nil {
                        Text(transcript.running ? "电脑正在处理…" : isTerminal ? "这是你自己的 \(agent) 终端会话，发消息就像在终端里打字一样。" : "这个会话还没有内容")
                            .font(.subheadline).foregroundStyle(Pc.ink3)
                            .multilineTextAlignment(.center)
                            .frame(maxWidth: .infinity).padding(.top, 40)
                    }
                    ForEach(items) { item in
                        ConversationItemView(item: item, agent: agent, phase: item.id == lastHeader ? phase : .done, actions: {
                            if case .row(let r) = item { return ends.contains(r.id) }
                            return false
                        }())
                    }
                    if transcript.running, approvals.isEmpty, questions.isEmpty {
                        LiveLine(rows: transcript.rows, agent: agent)
                    }
                    if isTerminal, termInfo?.needsTerminal == true {
                        let detail = (termInfo?.why ?? "").isEmpty ? nil : termInfo?.why
                        // The program waits on a key in its terminal ("press
                        // Enter to continue", a dialog to leave): the keys it
                        // most often wants are here, the screen a tap away.
                        let canKey = model.online && !model.readOnly
                        Banner(tone: .waiting, text: canKey ? "程序在终端里等你按键" : "需要在电脑终端里操作", detail: detail) {
                            HStack(spacing: 8) {
                                if canKey {
                                    Button("回车") {
                                        model.typeIntoTerminal(workspace: transcript.workspaceID, session: transcript.sessionID, TerminalKey.enter.bytes)
                                    }
                                    .buttonStyle(.pc(.primary))
                                    Button("Esc") {
                                        model.typeIntoTerminal(workspace: transcript.workspaceID, session: transcript.sessionID, TerminalKey.escape.bytes)
                                    }
                                    .buttonStyle(.pc(.secondary))
                                }
                                Button("看终端画面") { showTerminal = true }.buttonStyle(.pc(.secondary))
                            }
                        }
                    }
                    if isTerminal, !termAlive {
                        let code = taskMeta?.terminal?.exitCode ?? 0
                        let canResume = model.online && !model.readOnly
                        let how = canResume ? "点「继续」重开。" : "可在电脑上点「继续」重开。"
                        let msg = code > 0 ? "程序已退出（退出码 \(code)），\(how)" : "程序已退出，\(how)"
                        Banner(tone: .quiet, text: msg) {
                            HStack(spacing: 8) {
                                if canResume {
                                    Button(resuming ? "正在重开…" : "继续") {
                                        resuming = true
                                        Task {
                                            await model.resumeTerminal(workspace: transcript.workspaceID, session: transcript.sessionID)
                                            resuming = false
                                        }
                                    }
                                    .buttonStyle(.pc(.primary))
                                    .disabled(resuming)
                                }
                                if termInfo?.hasHistory == true {
                                    Button("看最后画面") { showTerminal = true }.buttonStyle(.pc(.secondary))
                                }
                            }
                        }
                    }
                    ForEach(approvals) { a in
                        ApprovalCard(approval: a, showTask: false)
                    }
                    ForEach(questions) { q in
                        QuestionCard(question: q) { answering = q }
                    }
                    Color.clear.frame(height: 1).id("bottom")
                        .onAppear { atBottom = true }
                        .onDisappear { atBottom = false }
                }
                .padding(.horizontal, 18)
                .padding(.vertical, 16)
            }
            .modifier(ChatAnchor())
            .scrollDismissesKeyboard(.interactively)
            .accessibilityIdentifier("transcript")
            .onChange(of: tailKey(approvals.count + questions.count)) {
                guard atBottom || following else { return }
                // After the new rows are laid out, or the end moves on
                // without the list.
                DispatchQueue.main.async { proxy.scrollTo("bottom", anchor: .bottom) }
            }
            .onChange(of: transcript.running) { _, now in if !now { following = false } }
            .modifier(StopFollowing(following: $following))
            // Writing a reply: keep the end of the conversation in view
            // above the keyboard.
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardDidShowNotification)) { _ in
                withAnimation(.snappy) { proxy.scrollTo("bottom", anchor: .bottom) }
            }
            .safeAreaInset(edge: .bottom) {
                Composer(mode: .follow(transcript), draft: $draft, focused: $focused) { _, _ in
                    following = true
                    DispatchQueue.main.async { proxy.scrollTo("bottom", anchor: .bottom) }
                }
                    .overlay(alignment: .top) {
                        if !atBottom {
                            Button {
                                withAnimation(.snappy) { proxy.scrollTo("bottom", anchor: .bottom) }
                            } label: {
                                Image(systemName: "arrow.down")
                                    .font(.system(size: 14, weight: .semibold))
                                    .foregroundStyle(Pc.ink)
                                    .frame(width: 36, height: 36)
                                    .background(Pc.raised, in: Circle())
                                    .overlay(Circle().strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale))
                                    .shadow(color: .black.opacity(0.10), radius: 8, y: 3)
                            }
                            .buttonStyle(CardPress())
                            .accessibilityLabel("回到最新")
                            .offset(y: -34)
                            .transition(.opacity.combined(with: .scale(scale: 0.8)))
                        }
                    }
                    .animation(.snappy(duration: 0.2), value: atBottom)
            }
        }
    }

    /// Changes whenever the end of the conversation grows.
    private func tailKey(_ pending: Int) -> [Int] {
        let last = transcript.rows.last
        return [transcript.rows.count, last?.text.count ?? 0, last?.output.count ?? 0, last?.done == true ? 1 : 0, pending]
    }
}

/// The head of a conversation: where it runs, its title, and when it began.
private struct ConversationIntro: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var session: String
    var agent: String
    var isTerminal = false

    var body: some View {
        let t = model.task(workspace, session)
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 7) {
                if workspace == model.scratchID {
                    Image(systemName: "house").font(.system(size: 11, weight: .semibold)).foregroundStyle(Pc.ink2)
                        .frame(width: 22, height: 22)
                        .background(Pc.well, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                } else {
                    WorkspaceAvatar(name: model.place(workspace), size: 22)
                }
                Text(model.place(workspace)).font(.footnote.weight(.medium)).foregroundStyle(Pc.ink2)
                if isTerminal {
                    HStack(spacing: 3) {
                        Image(systemName: "terminal").font(.system(size: 10, weight: .semibold))
                        Text("终端会话")
                    }
                    .font(.caption)
                    .foregroundStyle(Pc.ink3)
                    .padding(.horizontal, 7)
                    .frame(height: 20)
                    .background(Pc.btn, in: Capsule())
                }
                // The task's mode when it is not the usual one, as the
                // desktop's top bar says it.
                if let t, !isTerminal, Permission.norm(t.permission) != Permission.workspace {
                    let cur = Permission.norm(t.permission)
                    HStack(spacing: 3) {
                        Image(systemName: Permission.icon(cur)).font(.system(size: 10, weight: .semibold))
                        Text(Permission.label(cur))
                    }
                    .font(.caption)
                    .foregroundStyle(cur == Permission.full ? Pc.danger : Pc.ink3)
                    .padding(.horizontal, 7)
                    .frame(height: 20)
                    .background(Pc.btn, in: Capsule())
                    .accessibilityElement(children: .combine)
                    .accessibilityIdentifier("task-mode")
                }
                if let b = t?.worktree?.branch, !b.isEmpty {
                    HStack(spacing: 3) {
                        Image(systemName: "arrow.triangle.branch").font(.system(size: 10, weight: .semibold))
                        Text(b).lineLimit(1)
                    }
                    .font(.caption.monospaced())
                    .foregroundStyle(Pc.ink3)
                    .padding(.horizontal, 7)
                    .frame(height: 20)
                    .background(Pc.btn, in: Capsule())
                }
            }
            Text(t.map { $0.title.isEmpty ? "新会话" : $0.title } ?? "新会话")
                .font(.system(size: 22, weight: .semibold, design: .serif))
                .foregroundStyle(Pc.ink)
                .fixedSize(horizontal: false, vertical: true)
            Text([agent, t?.createdAt.map { When.day($0) + " 开始" } ?? ""].filter { !$0.isEmpty }.joined(separator: " · "))
                .font(.caption)
                .foregroundStyle(Pc.ink3)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.bottom, 14)
        .overlay(alignment: .bottom) {
            Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale)
        }
        .accessibilityElement(children: .combine)
    }
}

/// While the turn runs: what she is doing right now.
private struct LiveLine: View {
    var rows: [TranscriptRow]
    var agent: String

    var body: some View {
        let busy = rows.last { $0.busy }
        let streaming = rows.last?.streaming == true && rows.last?.kind == .assistant
        if !streaming {
            HStack(spacing: 8) {
                IndexMark(phase: .working, size: 22).padding(.leading, -3)
                Text(line(busy)).font(.footnote).foregroundStyle(Pc.ink3).lineLimit(1).truncationMode(.middle)
            }
            .transition(.opacity)
        }
    }

    private func line(_ busy: TranscriptRow?) -> String {
        guard let b = busy else {
            return rows.last?.kind == .reasoning ? "\(agent) 在想…" : "\(agent) 在处理…"
        }
        if !b.agent.isEmpty { return "子代理 \(b.agent) 在做事…" }
        let v = ToolVerb.of(b.toolName)
        let what = ToolArgs.summary(b.args, tool: b.toolName)
        return what.isEmpty ? "正在\(v.verb)…" : "正在\(v.verb)：\(what)"
    }
}

/// The one place to write to the agent: a raised card floating over the
/// foot of the page. A new conversation carries where it goes and who does
/// it under the text; in a conversation it is one line, and its round
/// button sends, or stops the running turn while nothing is written.
struct Composer: View {
    enum Mode {
        case new(Binding<NewTarget>)
        case follow(TaskTranscript)
    }

    @Environment(AppModel.self) private var model
    var mode: Mode
    /// Owned by the page, so ways to start can fill it in.
    @Binding var draft: String
    var focused: FocusState<Bool>.Binding
    /// The workspace and session the message went to.
    var sent: (String, String) -> Void
    @State private var sending = false

    var body: some View {
        Group {
            if case .new(let target) = mode {
                VStack(alignment: .leading, spacing: 12) {
                    field.padding(.horizontal, 6).padding(.top, 6)
                    HStack(spacing: 6) {
                        // More chips than a narrow phone has room for
                        // scroll rather than squeeze.
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 6) {
                                WhereChip(target: target)
                                if model.providers.count > 1 { WhoChip(target: target) }
                                if !model.readOnly { ModeChip(target: target) }
                                if !model.credentials.isEmpty { RunChip() }
                            }
                        }
                        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
                        action
                    }
                }
                .padding(10)
            } else {
                HStack(alignment: .bottom, spacing: 8) {
                    if let m = modeTask { ModeButton(workspace: m.0, task: m.1) }
                    if !isTerminalFollow, !model.credentials.isEmpty { RunButton() }
                    field.padding(.vertical, 7)
                    action
                }
                .padding(.leading, (modeTask != nil || (!isTerminalFollow && !model.credentials.isEmpty)) ? 8 : 16)
                .padding(.trailing, 8)
                .padding(.vertical, 8)
            }
        }
        .background {
            RoundedRectangle(cornerRadius: 26, style: .continuous)
                .fill(Pc.raised)
                .shadow(color: .black.opacity(0.05), radius: 1, y: 1)
                .shadow(color: .black.opacity(0.08), radius: 16, y: 6)
        }
        .overlay {
            RoundedRectangle(cornerRadius: 26, style: .continuous).strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale)
        }
        .contentShape(Rectangle())
        .onTapGesture { focused.wrappedValue = true }
        .padding(.horizontal, 12)
        .padding(.top, 14)
        .padding(.bottom, 8)
        // The conversation fades out under the card instead of stopping at
        // a hard edge.
        .background {
            LinearGradient(stops: [.init(color: Pc.paper.opacity(0), location: 0), .init(color: Pc.paper, location: 0.45)],
                           startPoint: .top, endPoint: .bottom)
                .ignoresSafeArea(edges: .bottom)
        }
    }

    /// The task followed, when the phone may change its mode: not a
    /// terminal session (the user's own program has no tiers).
    private var modeTask: (String, TaskMeta)? {
        guard case .follow(let t) = mode, !model.readOnly, !isTerminalFollow,
              let tk = model.task(t.workspaceID, t.sessionID) else { return nil }
        return (t.workspaceID, tk)
    }

    private var isTerminalFollow: Bool {
        if case .follow(let t) = mode {
            return model.isTerminal(t.workspaceID, t.sessionID)
        }
        return false
    }

    /// Why the conversation takes no message now, nil when it does.
    private var blockReason: String? {
        guard case .follow(let t) = mode else { return nil }
        if model.task(t.workspaceID, t.sessionID)?.isHandedOff == true {
            return "已经切换给别的 Agent 接着做，这里不再接收输入"
        }
        guard model.isTerminal(t.workspaceID, t.sessionID) else { return nil }
        let info = model.terminalInfo(t.sessionID)
        let meta = model.task(t.workspaceID, t.sessionID)?.terminal
        if info?.alive == false || (info == nil && meta?.exited == true) {
            return "终端会话已退出"
        }
        if info?.needsTerminal == true {
            return "程序在电脑终端里等你操作，处理完再发"
        }
        if let info, !info.ready {
            return "\(info.programTitle) 正在启动，准备好就能发"
        }
        return nil
    }

    private var canWrite: Bool { model.online && !model.readOnly && blockReason == nil }

    private var isNew: Bool { if case .new = mode { return true } else { return false } }

    private var field: some View {
        TextField(placeholder, text: $draft, axis: .vertical)
            .font(.body)
            .lineLimit(isNew ? 2...6 : 1...6)
            .focused(focused)
            .disabled(!canWrite)
            .accessibilityIdentifier("composer")
    }

    /// 发送, or 停止 while the turn runs and nothing is written.
    @ViewBuilder
    private var action: some View {
        let empty = draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        if case .follow(let t) = mode, t.running, empty, !sending, !model.readOnly {
            Button {
                UIImpactFeedbackGenerator(style: .medium).impactOccurred()
                Task { await model.cancel(workspace: t.workspaceID, session: t.sessionID) }
            } label: {
                RoundedRectangle(cornerRadius: 3, style: .continuous)
                    .fill(Pc.paper)
                    .frame(width: 11, height: 11)
                    .frame(width: 34, height: 34)
                    .background(Pc.ink, in: Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("停止这一轮")
            .accessibilityIdentifier("composer-stop")
        } else {
            let canSend = canWrite && !sending && !empty
            Button(action: send) {
                Group {
                    if sending {
                        Spinner(size: 15, color: Pc.onAccent)
                    } else {
                        Image(systemName: "arrow.up").font(.system(size: 16, weight: .semibold))
                    }
                }
                .foregroundStyle(canSend ? Pc.onAccent : Pc.ink3)
                .frame(width: 34, height: 34)
                .background(canSend || sending ? Pc.accent : Pc.btn, in: Circle())
                .animation(.easeOut(duration: 0.12), value: canSend)
            }
            .buttonStyle(.plain)
            .disabled(!canSend)
            .accessibilityLabel("发送")
            .accessibilityIdentifier("composer-send")
        }
    }

    private var placeholder: String {
        if model.readOnly { return "这部手机只有只读权限" }
        if !model.online { return "连上电脑后才能发送" }
        if let why = blockReason { return why }
        if case .new = mode { return "描述要做的事…" }
        if case .follow(let t) = mode, model.isTerminal(t.workspaceID, t.sessionID) {
            return "发给 \(model.terminalTitle(t.workspaceID, t.sessionID))…"
        }
        return "继续说…"
    }

    private func send() {
        let submitted = draft
        let text = submitted.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        sending = true
        // Clears what was sent; anything typed while it went stays.
        func clearSent() {
            if draft.hasPrefix(submitted) {
                draft = String(draft.dropFirst(submitted.count).drop { $0.isWhitespace })
            }
        }
        Task {
            do {
                switch mode {
                case .new(let target):
                    guard let ws = target.wrappedValue.workspace ?? model.scratchID ?? model.workspaces.first?.id else { break }
                    let kind = target.wrappedValue.kind
                    let perm = target.wrappedValue.permission
                    let sid = try await model.send(workspace: ws, session: nil, text: text, runtimeKind: kind.isEmpty ? nil : kind,
                                                   permission: perm.isEmpty ? nil : perm)
                    clearSent()
                    if draft.isEmpty { focused.wrappedValue = false }
                    sent(ws, sid)
                case .follow(let t):
                    try await model.send(workspace: t.workspaceID, session: t.sessionID, text: text)
                    clearSent()
                    sent(t.workspaceID, t.sessionID)
                }
            } catch {
                model.report(error)
            }
            sending = false
        }
    }
}

/// Which folder a new conversation works in: 默认文件夹 or a project.
private struct WhereChip: View {
    @Environment(AppModel.self) private var model
    @Binding var target: NewTarget
    @State private var creating = false

    var body: some View {
        // Without a default folder a new conversation goes to the first
        // project, as sending does.
        let fallback = model.scratchID == nil ? model.workspaces.first : nil
        let ws = target.workspace.flatMap { model.workspace($0) } ?? fallback
        Menu {
            Picker("在哪里", selection: Binding(get: { target.workspace ?? fallback?.id ?? "" }, set: { target.workspace = $0.isEmpty ? nil : $0 })) {
                if model.scratchID != nil {
                    Label("默认文件夹", systemImage: "house").tag("")
                }
                ForEach(model.projects) { w in
                    Label(w.name, systemImage: "folder").tag(w.id)
                }
            }
            if !model.readOnly {
                Button("新建项目…", systemImage: "folder.badge.plus") { creating = true }
            }
        } label: {
            ChipLabel(icon: ws == nil ? "house" : "folder", text: ws?.name ?? "默认文件夹")
        }
        .accessibilityIdentifier("task-workspace")
        .sheet(isPresented: $creating) {
            NewProjectSheet { w in target.workspace = w.id }
        }
    }
}

/// Who does a new conversation: the desktop's default or a chosen runtime.
private struct WhoChip: View {
    @Environment(AppModel.self) private var model
    @Binding var target: NewTarget

    var body: some View {
        Menu {
            Picker("由谁来做", selection: $target.kind) {
                Text("电脑默认").tag("")
                ForEach(model.providers) { p in
                    Text(p.readOnly == true ? "\(p.title)（只读）" : p.title).tag(p.kind)
                }
            }
        } label: {
            ChipLabel(icon: "person.crop.circle", text: target.kind.isEmpty ? "电脑默认" : model.runtimeTitle(target.kind))
        }
        .accessibilityIdentifier("task-runtime")
    }
}

/// What a new conversation's executor may do without asking: the
/// desktop's default or a tier picked here.
private struct ModeChip: View {
    @Environment(AppModel.self) private var model
    @Binding var target: NewTarget

    var body: some View {
        let def = model.defaultPermission
        let cur = target.permission.isEmpty ? def : target.permission
        ModeMenu(current: cur, options: Permission.options(index: model.runsOnIndex(target.kind)), defaultTier: def) { t in
            target.permission = t == def ? "" : t
        } face: {
            ChipLabel(icon: Permission.icon(cur), text: Permission.label(cur), danger: cur == Permission.full)
        }
        .accessibilityLabel("权限：\(Permission.label(cur))")
        .accessibilityIdentifier("task-permission")
    }
}

/// The same for the conversation followed, as a round button beside its
/// one-line composer; an Index session running takes it from its next
/// tool call.
private struct ModeButton: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var task: TaskMeta

    var body: some View {
        let cur = Permission.norm(task.permission)
        let full = cur == Permission.full
        ModeMenu(current: cur, options: Permission.options(index: task.isIndex), defaultTier: model.defaultPermission) { t in
            UISelectionFeedbackGenerator().selectionChanged()
            Task { await model.setPermission(workspace: workspace, task: task.id, to: t) }
        } face: {
            Image(systemName: Permission.icon(cur))
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(full ? Pc.danger : Pc.ink2)
                .frame(width: 34, height: 34)
                .background(full ? Pc.danger.opacity(0.12) : Pc.btn, in: Circle())
        }
        .disabled(!model.canTune)
        .accessibilityLabel("权限：\(Permission.label(cur))")
        .accessibilityIdentifier("mode-button")
    }
}

/// The tiers to pick from (ADR 0018), Index's modes for her tasks;
/// 完全放行 asks once more, as on the desktop.
struct ModeMenu<Face: View>: View {
    var current: String
    var options: [String]
    var defaultTier: String
    var pick: (String) -> Void
    @ViewBuilder var face: Face
    @State private var confirmingFull = false

    var body: some View {
        Menu {
            Picker("权限", selection: Binding(get: { current }, set: { t in
                guard t != current else { return }
                if t == Permission.full { confirmingFull = true } else { pick(t) }
            })) {
                ForEach(options, id: \.self) { t in
                    Label(Permission.label(t) + (t == defaultTier ? "（默认）" : ""), systemImage: Permission.icon(t)).tag(t)
                }
            }
        } label: {
            face
        }
        .confirmationDialog("完全放行？", isPresented: $confirmingFull, titleVisibility: .visible) {
            Button("完全放行", role: .destructive) { pick(Permission.full) }
                .accessibilityIdentifier("mode-full-confirm")
        } message: {
            Text("执行者做什么都不再问你，直到你调回来。")
        }
    }
}

extension Permission {
    /// The symbol a tier shows by.
    static func icon(_ tier: String) -> String {
        switch norm(tier) {
        case readOnly: return "eye"
        case plan: return "list.bullet.clipboard"
        case ask: return "hand.raised"
        case acceptEdits: return "pencil.line"
        case full: return "exclamationmark.shield"
        default: return "checkmark.shield"
        }
    }
}

private struct ChipLabel: View {
    var icon: String
    var text: String
    var danger = false

    var body: some View {
        HStack(spacing: 4) {
            Image(systemName: icon).font(.caption)
            Text(text).lineLimit(1)
            Image(systemName: "chevron.down").font(.system(size: 9, weight: .semibold))
        }
        .font(.footnote.weight(.medium))
        .foregroundStyle(danger ? Pc.danger : Pc.ink2)
        .padding(.horizontal, 11)
        .frame(height: 32)
        .background(danger ? Pc.danger.opacity(0.12) : Pc.btn, in: Capsule())
    }
}

/// Opens a conversation at its end, but lets a short one start at the top
/// instead of sinking to the composer.
private struct ChatAnchor: ViewModifier {
    func body(content: Content) -> some View {
        if #available(iOS 18.0, *) {
            content
                .defaultScrollAnchor(.top, for: .alignment)
                .defaultScrollAnchor(.bottom, for: .initialOffset)
                .defaultScrollAnchor(.bottom, for: .sizeChanges)
        } else {
            content.defaultScrollAnchor(.bottom)
        }
    }
}

/// Scrolling by hand lets go of the end of the conversation.
private struct StopFollowing: ViewModifier {
    @Binding var following: Bool

    func body(content: Content) -> some View {
        if #available(iOS 18.0, *) {
            content.onScrollPhaseChange { _, phase in
                if phase == .interacting { following = false }
            }
        } else {
            content
        }
    }
}
