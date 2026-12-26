import AlcoveKit
import SwiftUI
import ThinkingOrbsKit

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
        .environment(\.chatAgent, model.task(conversation.workspace, conversation.session).map { model.contact(for: model.agentKey(conversation.workspace, $0)) })
    }

    /// The runtime / terminal program that runs this conversation: the
    /// built-in executor by its own name, never Index's (hers is her
    /// conversation, not a task of the executor's).
    private var agent: String {
        if model.isTerminal(conversation.workspace, conversation.session) {
            return model.terminalTitle(conversation.workspace, conversation.session)
        }
        let kind = model.task(conversation.workspace, conversation.session)?.runtimeKind ?? "dsh"
        return model.runtimeTitle(kind)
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
    @State private var outline = ConversationOutline()
    @FocusState private var focused: Bool

    var body: some View {
        let running = transcript.running
        let _ = outline.update(transcript.rows, running: running)
        let approvals = model.approvals.filter { $0.workspaceId == transcript.workspaceID && $0.request.sessionId == transcript.sessionID }
        let questions = model.questions.filter { $0.workspaceId == transcript.workspaceID && $0.request.sessionId == transcript.sessionID }
        let termInfo = isTerminal ? model.terminalInfo(transcript.sessionID) : nil
        let taskMeta = model.task(transcript.workspaceID, transcript.sessionID)
        let termAlive = termInfo?.alive ?? (taskMeta?.terminal?.exited != true)
        ScrollViewReader { proxy in
            VStack(spacing: 0) {
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 10) {
                        LinkStatus(onRepair: onRepair)
                        if transcript.loading, transcript.rows.isEmpty {
                            if model.stale {
                                Text("会话内容没有保存在手机上，连上电脑后显示。")
                                    .font(.subheadline).foregroundStyle(Pc.ink3)
                                    .multilineTextAlignment(.center)
                                    .frame(maxWidth: .infinity).padding(.top, 40)
                            } else {
                                Spinner(size: 22).frame(maxWidth: .infinity).padding(.top, 40)
                            }
                        }
                        if let e = transcript.loadError {
                            Banner(tone: .failed, text: String(localized: "读取对话失败：\(e)")) {
                                Button("重试") { Task { await model.load(transcript) } }.buttonStyle(.pc(.secondary))
                            }
                        }
                        if !transcript.loading, transcript.rows.isEmpty, transcript.loadError == nil {
                            Text(running ? "电脑正在处理…" : isTerminal ? "这是你自己的 \(agent) 终端会话，发消息就像在终端里打字一样。" : "这个会话还没有内容")
                                .font(.subheadline).foregroundStyle(Pc.ink3)
                                .multilineTextAlignment(.center)
                                .frame(maxWidth: .infinity).padding(.top, 40)
                        }
                        if transcript.hasEarlier {
                            EarlierMessages(loading: transcript.loadingEarlier) { showEarlier(proxy) }
                        }
                        ForEach(outline.items) { item in
                            ConversationItemView(item: item, actions: {
                                if case .row(let r) = item { return outline.ends.contains(r.id) }
                                return false
                            }())
                            .equatable()
                            .environment(\.visualDraft, model.readOnly || isTerminal ? nil : $draft)
                        }
                        // At the end, where the conversation opens.
                        if let at = transcript.offlineCopyAt, !transcript.rows.isEmpty {
                            Label("这是手机上保存的内容，保存于 \(at.formatted(date: .abbreviated, time: .shortened))。连上电脑后更新。", systemImage: "iphone")
                                .font(.footnote).foregroundStyle(Pc.ink3)
                                .frame(maxWidth: .infinity)
                                .accessibilityElement(children: .combine)
                                .accessibilityIdentifier("offline-copy")
                        }
                        TurnProgress(activity: outline.activity) {
                            DispatchQueue.main.async { proxy.scrollTo("turn-activity") }
                        }
                        .id("turn-activity")
                        if running, approvals.isEmpty, questions.isEmpty {
                            LiveLine(busy: outline.busy, calls: outline.activity.steps.count, last: transcript.rows.last, agent: agent)
                        }
                        if isTerminal, termInfo?.needsTerminal == true {
                            let detail = (termInfo?.why ?? "").isEmpty ? nil : termInfo?.why
                            // The program waits on a key in its terminal ("press
                            // Enter to continue", a dialog to leave): the keys it
                            // most often wants are here, the screen a tap away.
                            let canKey = model.online && !model.readOnly
                            Banner(tone: .waiting, text: canKey ? String(localized: "程序在终端里等你按键") : String(localized: "需要在电脑终端里操作"), detail: detail) {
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
                            let how = canResume ? String(localized: "点「继续」重开。") : String(localized: "可在电脑上点「继续」重开。")
                            let msg = code > 0 ? String(localized: "程序已退出（退出码 \(code)），\(how)") : String(localized: "程序已退出，\(how)")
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
                            QuestionCard(question: q, showPlace: false) { answering = q }
                        }
                        ChatEnd(atBottom: $atBottom).id("bottom")
                    }
                    .padding(.horizontal, 16)
                    .padding(.vertical, 10)
                }
                .modifier(ChatAnchor(follow: atBottom || following))
                .onAppear { reading(atBottom) }
                .onChange(of: atBottom) { _, latest in reading(latest) }
                .onDisappear { reading(false) }
                .scrollDismissesKeyboard(.interactively)
                .accessibilityIdentifier("transcript")
                .onChange(of: tailKey(approvals.count + questions.count)) {
                    guard atBottom || following else { return }
                    // After the new rows are laid out, or the end moves on
                    // without the list.
                    DispatchQueue.main.async { proxy.scrollTo("bottom", anchor: .bottom) }
                }
                .onChange(of: running) { _, now in if !now { following = false } }
                .modifier(StopFollowing(following: $following))
                // Writing a reply: keep the end of the conversation in view
                // above the keyboard.
                .onChange(of: focused) { _, writing in
                    if writing { following = true }
                }
                .modifier(ChatViewport(focused: focused && (following || atBottom), proxy: proxy))
                Composer(mode: .follow(transcript), draft: $draft, focused: $focused) { _, _ in
                    following = true
                    DispatchQueue.main.async { proxy.scrollTo("bottom", anchor: .bottom) }
                }
                .overlay(alignment: .topTrailing) {
                    if !atBottom && !following {
                        JumpToLatest { proxy.scrollTo("bottom", anchor: .bottom) }
                    }
                }
            }
        }
    }

    private func reading(_ latest: Bool) {
        let chat = OpenConversation(workspace: transcript.workspaceID, session: transcript.sessionID)
        if latest {
            model.readingLatest = chat
            if model.visibleInChat(model.taskAlertTarget) { model.taskAlert = nil }
        } else if model.readingLatest == chat {
            model.readingLatest = nil
        }
    }

    /// Changes whenever the end of the conversation grows; not when earlier
    /// messages come in above.
    private func tailKey(_ pending: Int) -> [Int] {
        let last = transcript.rows.last
        return [last?.id ?? 0, last?.text.utf8.count ?? 0, last?.output.utf8.count ?? 0, last?.done == true ? 1 : 0, pending]
    }

    /// Puts the earlier messages above and what was first back at the top,
    /// where it was being read.
    private func showEarlier(_ proxy: ScrollViewProxy) {
        guard let first = transcript.rows.first?.id else { return }
        following = false
        Task {
            await transcript.loadEarlier()
            guard transcript.rows.first?.id != first else { return }
            outline.update(transcript.rows, running: transcript.running)
            guard let item = outline.items.first(where: { $0.holds(first) })?.id else { return }
            DispatchQueue.main.async { proxy.scrollTo(item, anchor: .top) }
        }
    }
}

/// Bot and room conversations share the same keyboard and scroll behaviour.
/// A new message should never pull the reader away from an earlier reply.
struct MessageHistory<Messages: View>: View {
    let latest: String?
    let sentByMe: Bool
    let focused: Bool
    let refresh: () async -> Void
    @ViewBuilder let messages: () -> Messages
    @State private var atBottom = true

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 12) {
                    messages()
                    ChatEnd(atBottom: $atBottom).id("bottom")
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(Pc.paper.ignoresSafeArea())
            .refreshable { await refresh() }
            .modifier(ChatAnchor(follow: atBottom))
            .modifier(ChatViewport(focused: focused && atBottom, proxy: proxy))
            .onChange(of: latest) { old, _ in
                if old == nil || atBottom || sentByMe {
                    DispatchQueue.main.async { proxy.scrollTo("bottom", anchor: .bottom) }
                }
            }
            .safeAreaInset(edge: .bottom, spacing: 0) {
                if !atBottom {
                    Color.clear.frame(height: 0).overlay(alignment: .topTrailing) {
                        JumpToLatest { proxy.scrollTo("bottom", anchor: .bottom) }
                    }
                }
            }
        }
    }
}

/// Above the first message shown, while the computer has older ones.
private struct EarlierMessages: View {
    var loading: Bool
    var load: () -> Void

    var body: some View {
        Button(action: load) {
            HStack(spacing: 6) {
                if loading { Spinner(size: 14).accessibilityHidden(true) }
                Text(loading ? "正在加载更早的消息…" : "加载更早的消息")
            }
            .font(.footnote.weight(.medium)).foregroundStyle(Pc.accent)
            .frame(maxWidth: .infinity, minHeight: 44).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(loading)
        .accessibilityIdentifier("load-earlier")
    }
}

extension OrbState {
    /// While a call runs: reading and searching search, writing composes, a
    /// command solves, a subagent connects, anything else works.
    static func running(_ row: TranscriptRow) -> OrbState {
        if !row.agent.isEmpty { return .connecting }
        switch ToolVerb.of(row.toolName).icon {
        case "doc.text", "folder", "magnifyingglass", "globe": return .searching
        case "doc.badge.plus", "pencil": return .composing
        case "terminal": return .solving
        case "person.2": return .connecting
        default: return .working
        }
    }

    /// While she thinks: each stretch takes the next of the states no tool
    /// has, counted by the turn's calls before it, as the desktop counts.
    static func thinking(after calls: Int) -> OrbState {
        let states: [OrbState] = [.breathing, .weaving, .shaping, .listening]
        return states[calls % states.count]
    }
}

/// While the turn runs: what she is doing right now.
private struct LiveLine: View {
    @Environment(AppModel.self) private var model
    @Environment(\.chatAgent) private var chatAgent
    /// The call that runs, and how many the turn has made.
    var busy: TranscriptRow?
    var calls: Int
    var last: TranscriptRow?
    var agent: String

    var body: some View {
        let streaming = last?.streaming == true && last?.kind == .assistant
        if !streaming {
            HStack(spacing: 8) {
                AgentAvatar(agent: chatAgent ?? model.contact(for: Permission.indexKind), size: 20)
                // The words beside it say what she is doing; the orb only
                // shows it, so VoiceOver reads the words alone.
                ActivityOrb(size: 20, state: busy.map(OrbState.running) ?? .thinking(after: calls))
                    .accessibilityHidden(true)
                Text(line).font(.footnote).foregroundStyle(Pc.ink3).lineLimit(1).truncationMode(.middle)
            }
            .transition(.opacity)
        }
    }

    private var line: String {
        guard let b = busy else {
            return last?.kind == .reasoning ? String(localized: "\(agent) 在想…") : String(localized: "\(agent) 在处理…")
        }
        if !b.agent.isEmpty { return String(localized: "子代理 \(b.agent) 在做事…") }
        let v = ToolVerb.of(b.toolName)
        let what = ToolArgs.summary(b.args, tool: b.toolName)
        return what.isEmpty ? String(localized: "正在\(v.verb)…") : String(localized: "正在\(v.verb)：\(what)")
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
        /// 消息's own composer where the desktop has Index's conversation:
        /// the message goes to her (remote.bot.send), and her page opens.
        case butler
    }

    /// Whether this composer writes to the butler.
    var toButler: Bool { if case .butler = mode { return true }; return false }

    @Environment(AppModel.self) var model
    var mode: Mode
    /// Owned by the page, so ways to start can fill it in.
    @Binding var draft: String
    var focused: FocusState<Bool>.Binding
    /// The workspace and session the message went to.
    var sent: (String, String) -> Void
    @State var sending = false
    @State var attachments: [ChatFile] = []
    @State private var loadedAddress: ChatAddress?
    @State private var showTools = false
    private var text = ChatStyle()

    init(mode: Mode, draft: Binding<String>, focused: FocusState<Bool>.Binding, sent: @escaping (String, String) -> Void) {
        self.mode = mode
        _draft = draft
        self.focused = focused
        self.sent = sent
    }

    var body: some View {
        VStack(spacing: 0) {
            if supportsMail { MailProblem() }
            if supportsMail, canWrite, let address = destination {
                ChatInputs(text: $draft, files: $attachments, address: address, expanded: $showTools)
                    .id(address).disabled(sending)
            }
            HStack(alignment: .bottom, spacing: 8) {
                // A new conversation goes out with the desktop's defaults;
                // where, who, the mode and the model wait behind one button.
                // The butler's conversation takes none of them.
                if case .new(let target) = mode, !model.readOnly { NewOptionsButton(target: target) }
                if canWrite && supportsMail {
                    Button { showTools.toggle() } label: {
                        Image(systemName: showTools ? "xmark" : "plus")
                            .font(.body.weight(.medium)).foregroundStyle(Pc.ink)
                            .frame(width: 44, height: 44).contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(showTools ? "收起工具" : "图片、文件、语音和可视化")
                    .accessibilityIdentifier("composer-tools")
                } else if canWrite {
                    VisualMenu(draft: $draft)
                }
                field.frame(minHeight: 44)
                action
            }
            .padding(.leading, canWrite ? 8 : 16)
            .padding(.trailing, 8)
            .padding(.vertical, 5)
        }
        .modifier(ComposerSurface(focused: focused.wrappedValue && canWrite, sending: sending))
        .contentShape(Rectangle())
        .onChange(of: destination, initial: true) { old, new in
            defer { loadedAddress = new; showTools = false }
            guard supportsMail, let new else {
                if old != nil && old != new { draft = ""; attachments = [] }
                return
            }
            let value = model.mail.store.draft(for: new, switchingFrom: loadedAddress,
                                               current: ChatDraft(draft, files: attachments))
            draft = value.text
            attachments = value.files
            if new != loadedAddress, model.mail.store.drafts[new] == nil, value != ChatDraft() {
                model.mail.save(value, at: new)
            }
        }
        .onChange(of: model.mail.recoveries) {
            guard supportsMail, let address = destination else { return }
            let value = model.mail.store.draft(for: address, adding: ChatDraft(draft, files: attachments))
            draft = value.text
            attachments = value.files
            model.mail.save(value, at: address)
        }
        .onChange(of: ChatDraft(draft, files: attachments)) { _, value in
            if supportsMail, let address = loadedAddress, address == destination,
               value == ChatDraft(draft, files: attachments) {
                model.mail.save(value, at: address)
            }
        }
        .padding(.horizontal, 12)
        .padding(.top, 6)
        .padding(.bottom, 8)
        // The conversation fades out under the card instead of stopping at
        // a hard edge.
        .background {
            LinearGradient(stops: [.init(color: Pc.paper.opacity(0), location: 0), .init(color: Pc.paper, location: 0.45)],
                           startPoint: .top, endPoint: .bottom)
                .ignoresSafeArea(edges: .bottom)
        }
    }

    /// Why the conversation takes no message now, nil when it does.
    private var blockReason: String? {
        guard case .follow(let t) = mode else { return nil }
        if model.task(t.workspaceID, t.sessionID)?.isHandedOff == true {
            return String(localized: "已经切换给别的 Agent 接着做，这里不再接收输入")
        }
        guard model.isTerminal(t.workspaceID, t.sessionID) else { return nil }
        let info = model.terminalInfo(t.sessionID)
        let meta = model.task(t.workspaceID, t.sessionID)?.terminal
        if info?.alive == false || (info == nil && meta?.exited == true) {
            return String(localized: "终端会话已退出")
        }
        if info?.needsTerminal == true {
            return String(localized: "程序在电脑终端里等你操作，处理完再发")
        }
        if let info, !info.ready {
            return String(localized: "\(info.programTitle) 正在启动，准备好就能发")
        }
        return nil
    }

    var canWrite: Bool {
        // Her conversation has no mailbox: a message to the butler goes now
        // or stays as a draft.
        if toButler { return model.synced && model.online && !model.readOnly && model.hasButler }
        return (model.synced || canQueue) && !model.readOnly && blockReason == nil && destination != nil
    }

    private var field: some View {
        TextField(placeholder, text: $draft, axis: .vertical)
            .font(text.body)
            .lineLimit(1...6)
            .padding(.vertical, 9)
            .focused(focused)
            .sendsOnReturn($draft, focused: focused.wrappedValue, send: submit)
            .disabled(!canWrite)
            .accessibilityIdentifier("composer")
    }

    /// 发送, or 停止 while the turn runs and nothing is written.
    @ViewBuilder
    private var action: some View {
        let empty = attachments.isEmpty && draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        if case .follow(let t) = mode, t.running, model.online, empty, !sending, !model.readOnly {
            Button {
                UIImpactFeedbackGenerator(style: .medium).impactOccurred()
                Task { await model.cancel(workspace: t.workspaceID, session: t.sessionID) }
            } label: {
                RoundedRectangle(cornerRadius: 3, style: .continuous)
                    .fill(Pc.paper)
                    .frame(width: 11, height: 11)
                    .frame(width: 35, height: 35)
                    .background(Pc.ink, in: Circle())
                    .frame(width: 44, height: 44).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("停止这一轮")
            .largeSymbol("停止这一轮", "stop.fill")
            .accessibilityIdentifier("composer-stop")
        } else {
            let canSend = canWrite && !sending && !empty
            Button(action: submit) {
                SendLabel(ready: canSend, sending: sending)
            }
            .buttonStyle(.plain)
            .disabled(!canSend)
            .accessibilityLabel("发送")
            .largeSymbol("发送", "arrow.up")
            .accessibilityIdentifier("composer-send")
        }
    }

    private var placeholder: String {
        if model.readOnly { return String(localized: "这部手机只有只读权限") }
        if toButler {
            if !model.online { return String(localized: "连上电脑后才能发送") }
            return model.composerTarget.placeholder
        }
        if !model.online { return canQueue && destination != nil ? String(localized: "离线，发送后等待重连") : String(localized: "连上电脑后才能发送") }
        if let why = blockReason { return why }
        if case .new(let target) = mode {
            let kind = target.wrappedValue.kind
            // A new conversation runs on an executor: the built-in one is
            // named as that, never as the butler (hers is her conversation).
            let who = model.runsOnIndex(kind) ? String(localized: "内置执行者") : model.runtimeTitle(kind)
            return String(localized: "给 \(who) 发消息…")
        }
        if case .follow(let t) = mode, model.isTerminal(t.workspaceID, t.sessionID) {
            return String(localized: "发给 \(model.terminalTitle(t.workspaceID, t.sessionID))…")
        }
        return String(localized: "继续说…")
    }
}

/// Which folder a new conversation works in: 默认文件夹 or a project.
struct WhereChip: View {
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
                Button("新建项目…", systemImage: "folder.badge.plus") { creating = true }.disabled(!model.online)
            }
        } label: {
            ChipLabel(icon: ws == nil ? "house" : "folder", text: ws?.name ?? String(localized: "默认文件夹"))
        }
        .accessibilityIdentifier("task-workspace")
        .sheet(isPresented: $creating) {
            NewProjectSheet { w in target.workspace = w.id }
        }
    }
}

/// Who does a new conversation: the desktop's default or a chosen runtime.
struct WhoChip: View {
    @Environment(AppModel.self) private var model
    @Binding var target: NewTarget

    var body: some View {
        Menu {
            Picker("由谁来做", selection: $target.kind) {
                Text("电脑默认").tag("")
                ForEach(model.providers) { p in
                    Text(p.readOnly == true ? String(localized: "\(p.displayTitle)（只读）") : p.displayTitle).tag(p.kind)
                }
            }
        } label: {
            ChipLabel(icon: "person.crop.circle", text: target.kind.isEmpty ? String(localized: "电脑默认") : model.runtimeTitle(target.kind))
        }
        .accessibilityIdentifier("task-runtime")
    }
}

/// What a new conversation's executor may do without asking: the
/// desktop's default or a tier picked here.
struct ModeChip: View {
    @Environment(AppModel.self) private var model
    @Binding var target: NewTarget

    var body: some View {
        let def = model.defaultPermission
        let cur = target.permission.isEmpty ? def : target.permission
        ModeMenu(current: cur, options: Permission.options(index: model.runsOnIndex(target.kind)), defaultTier: def) { t in
            target.permission = t == def ? "" : t
        } face: {
            ChipLabel(icon: Permission.icon(cur), text: NSLocalizedString(Permission.label(cur), comment: ""), danger: cur == Permission.full)
        }
        .accessibilityLabel("权限：\(NSLocalizedString(Permission.label(cur), comment: ""))")
        .accessibilityIdentifier("task-permission")
    }
}

/// The same for the conversation followed, on its info sheet, naming the
/// tier it is in; an Index session running takes it from its next tool
/// call.
struct ModeButton: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var task: TaskMeta

    var body: some View {
        let cur = Permission.norm(task.permission)
        ModeMenu(current: cur, options: Permission.options(index: task.isIndex), defaultTier: model.defaultPermission) { t in
            UISelectionFeedbackGenerator().selectionChanged()
            Task { await model.setPermission(workspace: workspace, task: task.id, to: t) }
        } face: {
            ChipLabel(icon: Permission.icon(cur), text: NSLocalizedString(Permission.label(cur), comment: ""), danger: cur == Permission.full)
        }
        .disabled(!model.canTune)
        .accessibilityLabel("权限：\(NSLocalizedString(Permission.label(cur), comment: ""))")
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
                    Label(NSLocalizedString(Permission.label(t), comment: "") + (t == defaultTier ? String(localized: "（默认）") : ""), systemImage: Permission.icon(t)).tag(t)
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

struct ChipLabel: View {
    var icon: String
    var text: String
    var danger = false

    var body: some View {
        HStack(spacing: 4) {
            Image(systemName: icon).font(.caption).accessibilityHidden(true)
            Text(text).lineLimit(1)
            Image(systemName: "chevron.down").scaledFont(9, weight: .semibold, relativeTo: .footnote).accessibilityHidden(true)
        }
        .font(.footnote.weight(.medium))
        .foregroundStyle(danger ? Pc.danger : Pc.ink2)
        .padding(.horizontal, 11)
        .frame(minHeight: 32)
        .background(danger ? Pc.danger.opacity(0.12) : Pc.btn, in: Capsule())
    }
}

/// Opens a conversation at its end, but lets a short one start at the top
/// instead of sinking to the composer.
struct ChatAnchor: ViewModifier {
    var follow: Bool
    func body(content: Content) -> some View {
        if #available(iOS 18.0, *) {
            content
                .defaultScrollAnchor(.top, for: .alignment)
                .defaultScrollAnchor(.bottom, for: .initialOffset)
                .defaultScrollAnchor(follow ? .bottom : nil, for: .sizeChanges)
        } else {
            content.defaultScrollAnchor(follow ? .bottom : nil)
        }
    }
}

/// The software keyboard, the attachment tray and multiline text all
/// change the available height. Scroll after layout so the last request
/// and both of its actions stay above the input field.
struct ChatViewport: ViewModifier {
    let focused: Bool
    let proxy: ScrollViewProxy
    func body(content: Content) -> some View {
        content.onGeometryChange(for: CGFloat.self) { $0.size.height } action: { _ in
            if focused { DispatchQueue.main.async { proxy.scrollTo("bottom", anchor: .bottom) } }
        }
        .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardDidShowNotification)) { _ in
            if focused { DispatchQueue.main.async { proxy.scrollTo("bottom", anchor: .bottom) } }
        }
    }
}

/// Scroll target, also the fallback end detector on iOS 17.
struct ChatEnd: View {
    @Binding var atBottom: Bool

    var body: some View {
        if #available(iOS 18.0, *) {
            // Observe the last tap target of the content, including when
            // the keyboard or an inset leaves only some of the view visible.
            Color.clear.frame(height: 50)
                .onScrollVisibilityChange(threshold: 0.1) { atBottom = $0 }
                .padding(.top, -44)
                .allowsHitTesting(false).accessibilityHidden(true)
        } else {
            Color.clear.frame(height: 6).accessibilityHidden(true)
                .onAppear { atBottom = true }.onDisappear { atBottom = false }
        }
    }
}

struct JumpToLatest: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let action: () -> Void

    var body: some View {
        Button { withAnimation(reduceMotion ? nil : .snappy, action) } label: {
            Image(systemName: "arrow.down").font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
                .frame(width: 36, height: 36).background(Pc.raised, in: Circle())
                .overlay(Circle().strokeBorder(Pc.line))
                .shadow(color: .black.opacity(0.08), radius: 5, y: 2)
                .frame(width: 44, height: 44).contentShape(Circle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("回到最新")
        .accessibilityIdentifier("jump-latest")
        .padding(.trailing, 12)
        .offset(y: -46)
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
            content.simultaneousGesture(DragGesture(minimumDistance: 10).onChanged { _ in following = false })
        }
    }
}
