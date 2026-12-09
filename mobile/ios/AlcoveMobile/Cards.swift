import AlcoveKit
import SwiftUI

/// Where the phone navigates besides the agent: settings and pairing.
enum Route: Hashable {
    case settings
    case pair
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
                Banner(tone: .running, text: "正在连接「\(model.active?.deviceName ?? "电脑")」…") {}
            case .offline(let why, let rejected):
                Banner(tone: .failed, text: rejected ? "「\(model.active?.deviceName ?? "电脑")」不再信任这部手机" : "连不上「\(model.active?.deviceName ?? "电脑")」", detail: rejected ? nil : why) {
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
                    Banner(tone: .quiet, text: "还没有连接「\(model.active?.deviceName ?? "电脑")」") {
                        Button("连接") { model.connect() }.buttonStyle(.pc(.secondary))
                    }
                }
            }
            if model.readOnly {
                Banner(tone: .quiet, text: "只读 · 电脑：设置 › 设备") {}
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
    }
}

struct RuntimeRow: View {
    @Environment(AppModel.self) private var model
    var runtime: RuntimeInfo
    @State private var confirming = false

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: "cpu")
                .font(.subheadline)
                .foregroundStyle(Pc.ink2)
                .frame(width: 32, height: 32)
                .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Text(model.runtimeTitle(runtime.key.Kind)).font(.body.weight(.medium)).foregroundStyle(Pc.ink)
                    if runtime.pinned { Image(systemName: "pin.fill").font(.caption2).foregroundStyle(Pc.ink3) }
                }
                Text([model.workspace(of: runtime)?.name ?? runtime.key.Cwd, runtime.busy ? "运行中" : "空闲"].joined(separator: " · "))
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
            return ("运行命令", "terminal")
        case "read", "read_file", "view", "cat":
            return ("读取文件", "doc.text")
        case "write", "write_file", "create", "create_file":
            return ("写入文件", "doc.badge.plus")
        case "edit", "multiedit", "apply_patch", "patch", "str_replace", "edit_file":
            return ("修改文件", "pencil")
        case "ls", "list", "list_dir", "list_directory", "glob":
            return ("查看目录", "folder")
        case "grep", "search", "find", "rg", "search_files":
            return ("搜索", "magnifyingglass")
        case "task", "agent", "subagent", "spawn_agent":
            return ("子代理", "person.2")
        case "fetch", "web_fetch", "webfetch", "web_search", "websearch", "browse", "navigate", "open_url":
            return ("访问网页", "globe")
        case "click", "type", "press", "key", "scroll", "hover":
            return ("操作网页", "cursorarrow")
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
                            Text(model.workspace(approval.workspaceId)?.name ?? "任务").lineLimit(1)
                            Image(systemName: "chevron.right")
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
        return kind == "dsh" ? model.agentName : model.runtimeTitle(kind)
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
    var open: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Diamond().fill(Pc.wait).frame(width: 8, height: 8).alignmentGuide(.firstTextBaseline) { $0[.bottom] + 1 }
                Text("等你回答").font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
                Text(model.workspace(question.workspaceId)?.name ?? "").font(.caption).foregroundStyle(Pc.ink3).lineLimit(1)
                Spacer()
            }
            Text(question.request.questions.first?.question ?? "")
                .font(.subheadline).foregroundStyle(Pc.ink).lineLimit(4)
            if question.request.questions.count > 1 {
                Text("共 \(question.request.questions.count) 个问题").font(.footnote).foregroundStyle(Pc.ink3)
            }
            Button("回答", action: open)
                .buttonStyle(.pc(.primary, .medium))
                .disabled(!model.online || model.readOnly)
        }
        .padding(16)
        .background {
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.paper)
            RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).fill(Pc.tint(Pc.wait))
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
                                if let d = q.detail, !d.isEmpty { Text(d).font(.footnote).foregroundStyle(Pc.ink2) }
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
                    Image(systemName: "exclamationmark.triangle").foregroundStyle(Pc.danger)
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
