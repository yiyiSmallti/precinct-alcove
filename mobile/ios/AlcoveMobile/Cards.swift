import AlcoveKit
import SwiftUI

/// Where the phone navigates besides the agent: settings and pairing.
enum Route: Hashable {
    case settings
    case settingsPage(SettingsPage)
    case pair
    case conversation(OpenConversation)
    /// A project's page, by its workspace id.
    case project(String)
    /// An agent's conversations, by its runtime kind.
    case agent(String)
    /// A synced desktop bot's conversation, by its bot id.
    case bot(String)
    /// Index's own conversation on the desktop (the butler's).
    case butler
    /// A group chat's page, by its room id.
    case room(String)
    /// A new conversation with an agent (its runtime kind, "" the
    /// desktop's default), in a project (nil: the default folder).
    case newChat(kind: String, workspace: String?)
    /// A conversation's changes, to read and comment on.
    case review(OpenConversation)
}

/// Connection trouble with the desktop being looked at, and how to fix it.
/// Nothing while connected: the agent's header says so.
struct LinkStatus: View {
    @Environment(AppModel.self) private var model
    var onRepair: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            switch model.link {
            case .online:
                EmptyView()
            case .connecting:
                Banner(tone: .running, text: String(localized: "正在连接「\(model.active?.deviceName ?? String(localized: "this.computer", defaultValue: "电脑"))」…")) {}
            case .offline(let why, let rejected):
                Banner(tone: .failed, text: rejected ? String(localized: "「\(model.active?.deviceName ?? String(localized: "this.computer", defaultValue: "电脑"))」不再信任这部手机") : String(localized: "连不上「\(model.active?.deviceName ?? String(localized: "this.computer", defaultValue: "电脑"))」"), detail: rejected ? nil : why) {
                    HStack(spacing: 8) {
                        if rejected {
                            Button("重新配对", action: onRepair).buttonStyle(.pc(.secondary))
                        } else {
                            Button("重试") { model.connect() }.buttonStyle(.pc(.secondary))
                        }
                    }
                }
            case .idle:
                if model.active != nil {
                    Banner(tone: .quiet, text: String(localized: "还没有连接「\(model.active?.deviceName ?? String(localized: "this.computer", defaultValue: "电脑"))」")) {
                        Button("连接") { model.connect() }.buttonStyle(.pc(.secondary))
                    }
                }
            }
            if model.readOnly {
                Banner(tone: .quiet, text: String(localized: "只读 · 电脑：设置 › 设备")) {}
            }
        }
    }
}

/// The chevron of a row that opens a page.
struct Disclosure: View {
    var body: some View {
        Image(systemName: "chevron.right")
            .font(.footnote.weight(.semibold))
            .foregroundStyle(Pc.lineStrong)
            .accessibilityHidden(true)
    }
}

/// Workspaces are rounded squares with their first character.
struct WorkspaceAvatar: View {
    var name: String
    var size: CGFloat = 32
    var surface: Color = Pc.well

    var body: some View {
        Text(String(name.first ?? "·"))
            .font(.system(size: size * 0.45, weight: .semibold))
            .foregroundStyle(Pc.ink2)
            .frame(width: size, height: size)
            .background(surface, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
            .accessibilityHidden(true)
    }
}

struct RuntimeRow: View {
    @Environment(AppModel.self) private var model
    var runtime: RuntimeInfo
    @State private var confirming = false

    var body: some View {
        FlexRow {
            AgentAvatar(agent: model.executorContact(for: runtime.key.Kind), size: 32)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Text(model.runtimeTitle(runtime.key.Kind)).font(.body.weight(.medium)).foregroundStyle(Pc.ink)
                    if runtime.pinned { Image(systemName: "pin.fill").font(.caption2).foregroundStyle(Pc.ink3).accessibilityLabel("已固定") }
                }
                Text([model.workspace(of: runtime)?.name ?? runtime.key.Cwd, runtime.busy ? String(localized: "运行中") : String(localized: "空闲")].joined(separator: " · "))
                    .font(.footnote).foregroundStyle(Pc.ink3).lineLimit(1).truncationMode(.middle)
            }
            Spacer(minLength: 4)
            if runtime.busy { StatusMark(tone: .running) }
            if !model.readOnly {
                Button("停止") { confirming = true }
                    .buttonStyle(.pc(.quiet, tint: Pc.danger))
                    .disabled(!model.online)
            }
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .padding(.vertical, 9)
        .confirmationDialog("停止 \(model.runtimeTitle(runtime.key.Kind))？", isPresented: $confirming, titleVisibility: .visible) {
            Button("停止", role: .destructive) { Task { await model.stop(runtime) } }
        }
    }
}

/// The verb and icon of a tool, as the desktop names its steps.
enum ToolVerb {
    static func of(_ name: String) -> (verb: String, icon: String) {
        switch name.lowercased() {
        case "bash", "shell", "exec", "exec_command", "run", "terminal", "command":
            return (String(localized: "运行命令"), "terminal")
        case "read", "read_file", "view", "cat":
            return (String(localized: "读取文件"), "doc.text")
        case "write", "write_file", "create", "create_file":
            return (String(localized: "写入文件"), "doc.badge.plus")
        case "edit", "multiedit", "apply_patch", "patch", "str_replace", "edit_file":
            return (String(localized: "修改文件"), "pencil")
        case "ls", "list", "list_dir", "list_directory", "glob":
            return (String(localized: "查看目录"), "folder")
        case "grep", "search", "find", "rg", "search_files":
            return (String(localized: "搜索"), "magnifyingglass")
        case "task", "agent", "subagent", "spawn_agent":
            return (String(localized: "子代理"), "person.2")
        case "fetch", "web_fetch", "webfetch", "web_search", "websearch", "browse", "navigate", "open_url":
            return (String(localized: "访问网页"), "globe")
        case "click", "type", "press", "key", "scroll", "hover":
            return (String(localized: "操作网页"), "cursorarrow")
        case "exit_plan_mode":
            return (String(localized: "提交计划"), "list.bullet.clipboard")
        default:
            return (name, "wrench.and.screwdriver")
        }
    }
}

/// An approval: the one coloured block in a conversation. 允许一次 is its
/// filled action; 拒绝 is text.
struct ApprovalCard: View {
    @Environment(AppModel.self) private var model
    var approval: PendingApproval
    var showTask = true
    var openTask: () -> Void = {}
    @State private var busy = false

    var body: some View {
        let (what, detail) = split(approval.request.shownReason)
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Diamond().fill(Pc.wait).frame(width: 8, height: 8).alignmentGuide(.firstTextBaseline) { $0[.bottom] + 1 }
                Text("等你确认 · \(agent) 想\(ToolVerb.of(approval.request.toolName).verb)")
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Pc.ink)
                Spacer(minLength: 4)
                if showTask {
                    Button(action: openTask) {
                        HStack(spacing: 2) {
                            Text(model.workspace(approval.workspaceId)?.name ?? String(localized: "任务")).lineLimit(1)
                            Image(systemName: "chevron.right").accessibilityHidden(true)
                        }
                        .font(.caption)
                        .foregroundStyle(Pc.ink3)
                    }
                    .buttonStyle(.plain)
                }
            }
            if !what.isEmpty {
                Text(what).font(.footnote).foregroundStyle(Pc.ink2).textSelection(.enabled)
            }
            if !detail.isEmpty {
                Text(detail)
                    .font(.pcMono)
                    .foregroundStyle(Pc.ink)
                    .textSelection(.enabled)
                    .lineLimit(10)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
            }
            // As in a system alert: the way out on the left, the action on
            // the right where the thumb rests.
            HStack(spacing: 8) {
                Button("拒绝") { answer(false) }
                    .buttonStyle(.pc(.secondary, .medium))
                    .accessibilityIdentifier("approval-reject")
                Button { answer(true) } label: {
                    if busy { Spinner(size: 16, color: Pc.onAccent) } else { Text("允许一次") }
                }
                .buttonStyle(.pc(.primary, .medium))
                .accessibilityIdentifier("approval-allow")
            }
            .padding(.top, 2)
            .disabled(busy || !model.online || model.readOnly)
        }
        .padding(16)
        .background {
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.paper)
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.tint(Pc.wait))
        }
    }

    private var agent: String {
        if model.isTerminal(approval.workspaceId, approval.request.sessionId) {
            return model.terminalTitle(approval.workspaceId, approval.request.sessionId)
        }
        let kind = model.runtimes.first { $0.id == approval.runtimeId }?.key.Kind ?? "dsh"
        return model.runtimeTitle(kind)
    }

    /// "在工作区沙盒外运行命令（…）：echo hi" → the why, and the command.
    private func split(_ reason: String) -> (String, String) {
        guard let r = reason.range(of: "：") ?? reason.range(of: ": ") else { return (reason, "") }
        let head = reason[..<r.lowerBound].trimmingCharacters(in: .whitespaces)
        let tail = reason[r.upperBound...].trimmingCharacters(in: .whitespacesAndNewlines)
        return tail.isEmpty ? (reason, "") : (head, tail)
    }

    private func answer(_ allow: Bool) {
        busy = true
        UIImpactFeedbackGenerator(style: .medium).impactOccurred()
        Task {
            await model.answer(approval, allow: allow)
            busy = false
        }
    }
}

struct QuestionCard: View {
    @Environment(AppModel.self) private var model
    var question: PendingQuestion
    /// Its project, for lists that gather questions from everywhere.
    var showPlace = true
    var open: () -> Void
    @State private var busy: String?

    var body: some View {
        let first = question.request.questions.first
        let quick = quickOptions
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Diamond().fill(Pc.wait).frame(width: 8, height: 8).alignmentGuide(.firstTextBaseline) { $0[.bottom] + 1 }
                Text("等你回答").font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
                if showPlace {
                    Text(model.workspace(question.workspaceId)?.name ?? "").font(.caption).foregroundStyle(Pc.ink3).lineLimit(1)
                }
                Spacer()
            }
            Text(first?.question ?? "")
                .font(.subheadline).foregroundStyle(Pc.ink).lineLimit(4)
            if question.request.questions.count > 1 {
                Text("共 \(question.request.questions.count) 个问题").font(.footnote).foregroundStyle(Pc.ink3)
            }
            if let quick, let q = first {
                // One question, one pick: each option answers it with a
                // tap; anything else is written on the form.
                VStack(spacing: 6) {
                    ForEach(quick, id: \.label) { opt in
                        Button { pick(q, opt.label) } label: {
                            HStack(alignment: .firstTextBaseline, spacing: 8) {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(opt.label).font(.callout.weight(.medium)).foregroundStyle(Pc.ink)
                                    if let d = opt.description, !d.isEmpty {
                                        Text(d).font(.caption).foregroundStyle(Pc.ink3).lineLimit(2)
                                    }
                                }
                                Spacer(minLength: 4)
                                if busy == opt.label { Spinner(size: 14) }
                            }
                            .multilineTextAlignment(.leading)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 10)
                            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                            .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                            .contentShape(RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                        }
                        .buttonStyle(CardPress())
                        .accessibilityIdentifier("question-option")
                    }
                    Button("其他回答…", action: open)
                        .buttonStyle(.pc(.quiet))
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .disabled(busy != nil || !model.online || model.readOnly)
            } else {
                Button("回答", action: open)
                    .buttonStyle(.pc(.primary, .medium))
                    .disabled(!model.online || model.readOnly)
            }
        }
        .padding(16)
        .background {
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.paper)
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.tint(Pc.wait))
        }
    }

    /// The options to tap when the question is one plain pick: not several
    /// questions, not a multiple choice, no plan or detail to read first.
    private var quickOptions: [QuestionOption]? {
        guard question.request.questions.count == 1, let q = question.request.questions.first,
              q.multiSelect != true, (q.detail ?? "").isEmpty,
              let opts = q.options, !opts.isEmpty, opts.count <= 4 else { return nil }
        return opts
    }

    private func pick(_ q: Question, _ label: String) {
        busy = label
        UIImpactFeedbackGenerator(style: .medium).impactOccurred()
        Task {
            _ = await model.answer(question, [QuestionAnswer(id: q.id, selected: [label], custom: nil)])
            busy = nil
        }
    }
}

/// The question form, as on the desktop: pick options or write your own.
struct QuestionSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    var question: PendingQuestion
    @State private var picked: [String: [String]] = [:]
    @State private var custom: [String: String] = [:]
    @State private var busy = false

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 10) {
                    ForEach(question.request.questions) { q in
                        if let h = q.header, !h.isEmpty { SectionTitle(h) }
                        PaperGroup {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(q.question).font(.body).foregroundStyle(Pc.ink)
                                // A plan handed over from plan mode is Markdown,
                                // drawn as replies are.
                                if let d = q.detail, !d.isEmpty { AssistantText(text: d, streaming: false).accessibilityIdentifier("question-detail") }
                            }
                            .padding(.horizontal, 16).padding(.vertical, 12)
                            ForEach(q.options ?? [], id: \.self) { opt in
                                GroupDivider()
                                Button { toggle(q, opt.label) } label: { option(q, opt) }
                                    .buttonStyle(RowButtonStyle())
                            }
                            GroupDivider()
                            TextField("其他：自己写", text: Binding(get: { custom[q.id] ?? "" }, set: { custom[q.id] = $0 }), axis: .vertical)
                                .padding(.horizontal, 16).padding(.vertical, 12)
                        }
                    }
                }
                .padding(16)
            }
            .pcGround()
            .navigationTitle("回答问题")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } }
            }
            .safeAreaInset(edge: .bottom) {
                Button("提交") { submit() }
                    .buttonStyle(.pcPrimary)
                    .disabled(busy || !complete)
                    .padding(.horizontal, 16)
                    .padding(.bottom, 8)
            }
            .onChange(of: model.questions) { _, now in
                // Answered elsewhere (the desktop or another phone).
                if !now.contains(where: { $0.id == question.id }) { dismiss() }
            }
        }
    }

    private func option(_ q: Question, _ opt: QuestionOption) -> some View {
        let on = picked[q.id]?.contains(opt.label) ?? false
        let multi = q.multiSelect ?? false
        return HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: on ? (multi ? "checkmark.square.fill" : "largecircle.fill.circle") : (multi ? "square" : "circle"))
                .foregroundStyle(on ? Pc.accent : Pc.ink3)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(opt.label).foregroundStyle(Pc.ink)
                if let d = opt.description, !d.isEmpty { Text(d).font(.footnote).foregroundStyle(Pc.ink3) }
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 11)
    }

    private func toggle(_ q: Question, _ label: String) {
        var cur = picked[q.id] ?? []
        if q.multiSelect ?? false {
            if let i = cur.firstIndex(of: label) { cur.remove(at: i) } else { cur.append(label) }
        } else {
            cur = cur == [label] ? [] : [label]
        }
        picked[q.id] = cur
    }

    private var complete: Bool {
        question.request.questions.allSatisfy { q in
            !(picked[q.id] ?? []).isEmpty || !(custom[q.id] ?? "").trimmingCharacters(in: .whitespaces).isEmpty
        }
    }

    private func submit() {
        busy = true
        let answers = question.request.questions.map { q in
            let c = (custom[q.id] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            return QuestionAnswer(id: q.id, selected: picked[q.id] ?? [], custom: c.isEmpty ? nil : c)
        }
        Task {
            if await model.answer(question, answers) { dismiss() }
            busy = false
        }
    }
}

/// A failed action's notice: it stays until dismissed, as error notices do
/// on the desktop.
private struct NoticeBanner: ViewModifier {
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        content.overlay(alignment: .top) {
            if let n = model.notice {
                HStack(alignment: .top, spacing: 10) {
                    Image(systemName: "exclamationmark.triangle").foregroundStyle(Pc.danger).accessibilityHidden(true)
                    Text(n).font(.subheadline).foregroundStyle(Pc.ink).frame(maxWidth: .infinity, alignment: .leading)
                    Button {
                        withAnimation(.easeIn(duration: 0.1)) { model.notice = nil }
                    } label: {
                        Image(systemName: "xmark").font(.footnote.weight(.semibold)).foregroundStyle(Pc.ink3)
                    }
                    .accessibilityLabel("关闭")
                }
                .padding(14)
                .background(Pc.raised, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
                .shadow(color: .black.opacity(0.16), radius: 20, y: 10)
                .padding(.horizontal, 16)
                .transition(.move(edge: .top).combined(with: .opacity))
            }
        }
        .animation(.easeOut(duration: 0.24), value: model.notice)
    }
}

extension View {
    func noticeBanner() -> some View { modifier(NoticeBanner()) }
}

/// A task-panel row of the desktop that waits on the user: Index's plan to
/// start, or a question one of its runs asked (ADR 0016, 0019). Its buttons
/// are the panel's; the first answer from any device counts.
struct PanelTaskCard: View {
    @Environment(AppModel.self) private var model
    var task: PanelTask
    @State private var busy = false

    var body: some View {
        let gate = task.gates?.first { $0.state == "open" }
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Diamond().fill(Pc.wait).frame(width: 8, height: 8)
                Text(gate == nil ? "等你开工 · \(task.title)" : "等你决定 · \(task.title)")
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Pc.ink)
                    .lineLimit(2)
            }
            if let g = gate {
                Text(g.question).font(.footnote).foregroundStyle(Pc.ink2).textSelection(.enabled)
            }
            HStack(spacing: 8) {
                ForEach(task.actions ?? []) { a in
                    Button(a.label) { press(a) }
                        .buttonStyle(.pc(a.style == "primary" ? .primary : .secondary, .medium))
                        .accessibilityIdentifier("panel-\(a.id)")
                }
            }
            .disabled(busy || !model.online || model.readOnly)
        }
        .padding(16)
        .background {
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.paper)
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.tint(Pc.wait))
        }
    }

    private func press(_ a: PanelAction) {
        busy = true
        Task {
            await model.press(task, a)
            busy = false
        }
    }
}

/// A task's changes on the desktop, line by line, as a page of the
/// conversation's stack: tap a line, tap another in the same file to take
/// the range, write what to change; the comments gather and the button in
/// the top bar sends them to the agent as one message (ADR 0018, 0019).
struct ReviewPage: View {
    @Environment(AppModel.self) private var model
    var workspace: String
    var task: String
    @State private var diff: TaskDiff?
    @State private var comments: [ReviewComment] = []
    @State private var drafts: [ReviewComment] = []
    @State private var error: String?
    @State private var pick: (file: String, from: Int, to: Int)?
    @State private var text = ""
    @State private var sending = false
    @FocusState private var writing: Bool

    struct Row: Identifiable { var id: Int; var text: String; var number: Int }

    private var files: [DiffFile] { diff?.files ?? [] }
    /// Written here, or on the desktop and not sent yet.
    private var unsent: Int { drafts.count + comments.filter { $0.sentAt == nil }.count }

    private var agent: String {
        model.task(workspace, task).map { model.agentTitle(workspace, $0) } ?? model.runtimeTitle(Permission.indexKind)
    }

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                if let error {
                    Banner(tone: .failed, text: String(localized: "读取改动失败"), detail: error) {}
                } else if diff == nil {
                    Spinner(size: 22).frame(maxWidth: .infinity).padding(.top, 60)
                } else if files.isEmpty {
                    EmptyHint(icon: "checkmark.circle", text: String(localized: "这个会话还没有改动文件"))
                } else {
                    Text(model.readOnly ? "这部手机只读，只能看改动" : "点一行写评论；再点同一文件的另一行，选中一段")
                        .font(.footnote).foregroundStyle(Pc.ink3)
                    if !comments.isEmpty || !drafts.isEmpty {
                        VStack(alignment: .leading, spacing: 8) {
                            ForEach(comments) { commentRow($0, removable: false) }
                            ForEach(drafts) { commentRow($0, removable: true) }
                        }
                    }
                    ForEach(files, id: \.path) { fileCard($0) }
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 12)
        }
        .scrollDismissesKeyboard(.interactively)
        .background(Pc.paper.ignoresSafeArea())
        .navigationTitle("改动")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar(.hidden, for: .tabBar)
        .toolbar {
            if unsent > 0, !model.readOnly {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(sending ? "发送中…" : "发给 \(agent)（\(unsent)）") { send() }
                        .disabled(sending || !model.online)
                        .accessibilityIdentifier("review-send")
                }
            }
        }
        .safeAreaInset(edge: .bottom) {
            if let p = pick { commentBar(p) }
        }
        .animation(.snappy(duration: 0.2), value: pick?.from)
        .task {
            do { (diff, comments) = try await model.diff(workspace: workspace, task: task) } catch { self.error = "\(error)" }
        }
    }

    private func fileCard(_ f: DiffFile) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Image(systemName: "doc.text").font(.caption).foregroundStyle(Pc.ink3).accessibilityHidden(true)
                Text(f.path).font(.pcMonoSmall.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1).truncationMode(.head)
                Spacer(minLength: 4)
                if f.added > 0 { Text("+\(f.added)").font(.caption.monospacedDigit()).foregroundStyle(Pc.done) }
                if f.removed > 0 { Text("−\(f.removed)").font(.caption.monospacedDigit()).foregroundStyle(Pc.danger) }
            }
            .padding(.horizontal, 12)
            .frame(minHeight: 38)
            Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale)
            if f.binary == true || f.tooBig == true {
                Text(f.binary == true ? "二进制文件，不显示内容" : "改动太大，请在电脑上查看")
                    .font(.footnote).foregroundStyle(Pc.ink3).padding(12)
            } else {
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(Self.rows(f.text ?? "")) { r in lineView(f.path, r) }
                }
                .padding(.vertical, 4)
            }
        }
        .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
        .clipShape(RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
    }

    @ViewBuilder
    private func lineView(_ path: String, _ r: Row) -> some View {
        let t = r.text
        let hunk = t.hasPrefix("@@")
        let meta = t.hasPrefix("+++") || t.hasPrefix("---") || t.hasPrefix("diff ") || t.hasPrefix("index ")
        if meta {
            EmptyView()
        } else {
            let add = t.hasPrefix("+"), del = t.hasPrefix("-")
            let on = picked(path, r.number)
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(r.number > 0 ? "\(r.number)" : "")
                    .scaledFont(11, design: .monospaced, relativeTo: .caption)
                    .foregroundStyle(Pc.ink3)
                    .frame(minWidth: 30, alignment: .trailing)
                Text(hunk ? t : (add ? "+" : del ? "−" : " "))
                    .font(.pcMonoSmall)
                    .foregroundStyle(add ? Pc.done : del ? Pc.danger : Pc.ink3)
                    .frame(minWidth: hunk ? nil : 10, alignment: .leading)
                    .lineLimit(hunk ? 1 : nil)
                if !hunk {
                    Text(t.isEmpty ? " " : String(t.dropFirst()))
                        .font(.pcMonoSmall)
                        .foregroundStyle(del ? Pc.ink2 : Pc.ink)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(.trailing, 10)
            .padding(.vertical, hunk ? 5 : 1.5)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Rectangle().fill(on ? Pc.wait.opacity(0.18) : add ? Pc.done.opacity(0.10) : del ? Pc.danger.opacity(0.08) : hunk ? Pc.btn : Color.clear))
            .contentShape(Rectangle())
            .onTapGesture {
                guard r.number > 0, !model.readOnly else { return }
                UISelectionFeedbackGenerator().selectionChanged()
                tap(path, r.number)
            }
        }
    }

    private func commentRow(_ c: ReviewComment, removable: Bool) -> some View {
        let draft = c.sentAt == nil
        return HStack(alignment: .top, spacing: 10) {
            Image(systemName: draft ? "text.bubble" : "checkmark.bubble")
                .scaledFont(14, relativeTo: .subheadline).foregroundStyle(draft ? Pc.accent : Pc.ink3)
                .frame(minWidth: 18)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(location(c)).font(.pcMonoSmall).foregroundStyle(Pc.ink3).lineLimit(1).truncationMode(.head)
                    Text(draft ? "待发送" : "已发出").font(.caption2).foregroundStyle(draft ? Pc.accent : Pc.ink3)
                }
                Text(c.text).font(.subheadline).foregroundStyle(Pc.ink).fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 0)
            if removable {
                Button {
                    drafts.removeAll { $0.id == c.id }
                } label: {
                    Image(systemName: "xmark").font(.caption.weight(.semibold)).foregroundStyle(Pc.ink3)
                        .frame(width: 28, height: 28).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("删掉这条评论")
            }
        }
        .padding(12)
        .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
    }

    /// Writing on the lines picked: where, the text, add or let go.
    private func commentBar(_ p: (file: String, from: Int, to: Int)) -> some View {
        let empty = text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Text(p.from == p.to ? "评论第 \(p.from) 行" : "评论第 \(p.from)–\(p.to) 行")
                    .font(.caption.weight(.medium)).foregroundStyle(Pc.ink2)
                Text((p.file as NSString).lastPathComponent).font(.caption.monospaced()).foregroundStyle(Pc.ink3).lineLimit(1)
                Spacer(minLength: 4)
                Button {
                    pick = nil
                    text = ""
                    writing = false
                } label: {
                    Image(systemName: "xmark").font(.caption.weight(.semibold)).foregroundStyle(Pc.ink3)
                        .frame(width: 26, height: 26).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("取消评论")
            }
            HStack(alignment: .bottom, spacing: 8) {
                TextField("要怎么改…", text: $text, axis: .vertical)
                    .lineLimit(1...5)
                    .focused($writing)
                    .padding(.vertical, 7)
                    .accessibilityIdentifier("review-comment")
                Button { add() } label: {
                    Image(systemName: "plus").font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(empty ? Pc.ink3 : Pc.onAccent)
                        .frame(width: 34, height: 34)
                        .background(empty ? Pc.btn : Pc.accent, in: Circle())
                }
                .buttonStyle(.plain)
                .disabled(empty)
                .accessibilityLabel("添加评论")
                .largeSymbol("添加评论", "plus")
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .background {
            RoundedRectangle(cornerRadius: 22, style: .continuous)
                .fill(Pc.raised)
                .shadow(color: .black.opacity(0.08), radius: 16, y: 6)
        }
        .overlay {
            RoundedRectangle(cornerRadius: 22, style: .continuous).strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale)
        }
        .padding(.horizontal, 12)
        .padding(.bottom, 8)
        .transition(.move(edge: .bottom).combined(with: .opacity))
        .onAppear { writing = true }
    }

    private func location(_ c: ReviewComment) -> String {
        c.to == c.from ? "\(c.file):\(c.from)" : "\(c.file):\(c.from)-\(c.to)"
    }

    /// The diff's lines with their numbers: the new file's, a removed line the old one's, 0 for headers.
    static func rows(_ text: String) -> [Row] {
        var out: [Row] = []
        var old = 0, new = 0
        var lines = text.split(separator: "\n", omittingEmptySubsequences: false)
        // The newline that ends the diff is not a line of it.
        if lines.count > 1, lines.last?.isEmpty == true { lines.removeLast() }
        for (i, l) in lines.enumerated() {
            let s = String(l)
            if s.hasPrefix("@@") {
                let f = s.split(separator: " ")
                if f.count >= 3 {
                    old = Int(f[1].dropFirst().split(separator: ",")[0]) ?? 0
                    new = Int(f[2].dropFirst().split(separator: ",")[0]) ?? 0
                }
                out.append(Row(id: i, text: s, number: 0))
            } else if s.hasPrefix("+++") || s.hasPrefix("---") || (old == 0 && new == 0) {
                out.append(Row(id: i, text: s, number: 0))
            } else if s.hasPrefix("+") {
                out.append(Row(id: i, text: s, number: new)); new += 1
            } else if s.hasPrefix("-") {
                out.append(Row(id: i, text: s, number: old)); old += 1
            } else {
                out.append(Row(id: i, text: s, number: new)); new += 1; old += 1
            }
        }
        return out
    }

    private func picked(_ file: String, _ n: Int) -> Bool {
        guard let p = pick, p.file == file, n > 0 else { return false }
        return n >= p.from && n <= p.to
    }

    private func tap(_ file: String, _ n: Int) {
        if let p = pick, p.file == file, p.from == p.to, p.from != n {
            pick = (file, min(p.from, n), max(p.from, n))
        } else {
            pick = (file, n, n)
        }
    }

    private func add() {
        guard let p = pick, let f = diff?.files?.first(where: { $0.path == p.file }) else { return }
        let lines = Self.rows(f.text ?? "").filter { $0.number >= p.from && $0.number <= p.to }.map(\.text)
        drafts.append(ReviewComment(id: UUID().uuidString, file: p.file, from: p.from, to: p.to, lines: lines,
                                    text: text.trimmingCharacters(in: .whitespacesAndNewlines)))
        pick = nil
        text = ""
        writing = false
    }

    private func send() {
        sending = true
        Task {
            if let cs = await model.sendReview(workspace: workspace, task: task, add: drafts) {
                comments = cs
                drafts = []
            }
            sending = false
        }
    }
}

/// A quiet line in the middle of an empty page.
private struct EmptyHint: View {
    var icon: String
    var text: String

    var body: some View {
        VStack(spacing: 8) {
            Image(systemName: icon).scaledFont(24, relativeTo: .title2).foregroundStyle(Pc.ink3).accessibilityHidden(true)
            Text(text).font(.footnote).foregroundStyle(Pc.ink3)
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 60)
    }
}
