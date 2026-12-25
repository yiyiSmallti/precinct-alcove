import AlcoveKit
import SwiftUI

/// The round button left of a new conversation's composer: where it goes,
/// who does it, its mode and the model, kept out of sight until wanted. A
/// dot marks a choice other than the desktop's defaults.
struct NewOptionsButton: View {
    @Environment(AppModel.self) private var model
    @Binding var target: NewTarget
    @State private var open = false

    var body: some View {
        Button { open = true } label: {
            Image(systemName: "slider.horizontal.3")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(Pc.ink2)
                .frame(width: 34, height: 34)
                .background(Pc.btn, in: Circle())
                .overlay(alignment: .topTrailing) {
                    if customized {
                        Circle().fill(Pc.accent).frame(width: 8, height: 8).offset(x: -1, y: 1)
                    }
                }
        }
        .buttonStyle(.plain)
        .accessibilityLabel("这次怎么做")
        .largeSymbol("这次怎么做", "slider.horizontal.3")
        .accessibilityIdentifier("new-options")
        .sheet(isPresented: $open) { NewOptionsSheet(target: $target) }
    }

    private var customized: Bool {
        !target.kind.isEmpty || !target.permission.isEmpty
    }
}

/// How a new conversation runs: one row each for where, who, the mode and
/// the model. Each row is the menu or sheet the composer used to carry.
private struct NewOptionsSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Binding var target: NewTarget

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                OptionRow(title: "在哪里", detail: "会话在哪个文件夹里做") { WhereChip(target: $target) }
                if model.providers.count > 1 {
                    OptionRow(title: "由谁来做", detail: "电脑默认或指定的执行者") { WhoChip(target: $target) }
                }
                OptionRow(title: "权限", detail: "不问你就能做什么") { ModeChip(target: $target) }
                if !model.credentials.isEmpty {
                    OptionRow(title: "运行方式", detail: "模型、思考强度和上下文，对之后的任务都生效", last: true) { RunChip() }
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 18)
            .padding(.top, 8)
            .background(Pc.paper.ignoresSafeArea())
            .navigationTitle("这次怎么做")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    if target != NewTarget(workspace: target.workspace) {
                        Button("恢复默认") {
                            target.kind = ""
                            target.permission = ""
                        }
                        .tint(Pc.ink2)
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }.accessibilityIdentifier("new-options-done")
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }
}

/// A title and what it decides on the left, its menu on the right.
struct OptionRow<Control: View>: View {
    var title: String
    var detail: String
    var last = false
    @ViewBuilder var control: Control

    var body: some View {
        VStack(spacing: 0) {
            FlexRow {
                VStack(alignment: .leading, spacing: 2) {
                    Text(LocalizedStringKey(title)).font(.body.weight(.medium)).foregroundStyle(Pc.ink)
                    Text(LocalizedStringKey(detail)).font(.caption).foregroundStyle(Pc.ink3).lineLimit(2)
                }
                Spacer(minLength: 8)
                control
            }
            .padding(.vertical, 12)
            if !last { Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale) }
        }
    }
}

/// A conversation's own page, under its header: who and where, its mode
/// and the model, its changes, the terminal itself, the rest of this
/// agent's conversations, and stopping the turn. Its settings open inside
/// the sheet; its pages open in the conversation's stack.
struct ConversationInfoSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @Environment(\.dismiss) private var dismiss
    var conversation: OpenConversation
    @Binding var showTerminal: Bool
    var canToggleTerminal: Bool
    var review: () -> Void

    var body: some View {
        let c = conversation
        let task = model.task(c.workspace, c.session)
        let isTerm = model.isTerminal(c.workspace, c.session)
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    HStack(spacing: 12) {
                        if let task { ChatAvatar(workspace: c.workspace, task: task) }
                        VStack(alignment: .leading, spacing: 2) {
                            Text(task?.title.isEmpty == false ? task!.title : String(localized: "新会话"))
                                .font(.headline).foregroundStyle(Pc.ink).lineLimit(2)
                            Text("\(task.map { model.agentTitle(c.workspace, $0) } ?? model.runtimeTitle(Permission.indexKind)) · \(model.place(c.workspace))")
                                .font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                            if let dir = model.workspace(c.workspace)?.dir {
                                Text(dir).font(.pcMonoSmall).foregroundStyle(Pc.ink3).lineLimit(1).truncationMode(.middle)
                            }
                        }
                        Spacer(minLength: 0)
                    }
                    .padding(.vertical, 8)

                    let tunesMode = task != nil && !model.readOnly && !isTerm
                    let tunesRun = !isTerm && !model.credentials.isEmpty
                    if tunesMode || tunesRun {
                        ListSection(title: "怎么做")
                        if let task, tunesMode {
                            OptionRow(title: "权限", detail: task.isIndex ? "正在跑的这一轮从下一步起生效" : "不问你就能做什么", last: !tunesRun) {
                                ModeButton(workspace: c.workspace, task: task)
                            }
                        }
                        if tunesRun {
                            NavigationLink {
                                RunSettingsForm()
                            } label: {
                                OptionRow(title: "运行方式", detail: "模型、思考强度和上下文", last: true) {
                                    HStack(spacing: 6) {
                                        Text(model.currentModel.map { model.shortName($0) } ?? String(localized: "模型"))
                                            .font(.subheadline).foregroundStyle(Pc.ink2).lineLimit(1).truncationMode(.middle)
                                        if !(model.currentModel?.efforts ?? []).isEmpty {
                                            EffortMeter(effort: model.runEffort, efforts: model.currentModel?.efforts ?? [])
                                        }
                                        Disclosure()
                                    }
                                }
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(RowPress())
                            .accessibilityIdentifier("info-run")
                        }
                    }

                    ListSection(title: "这个会话")
                    VStack(spacing: 0) {
                        if canToggleTerminal {
                            action(showTerminal ? "回到对话视图" : "查看终端画面", showTerminal ? "bubble.left.and.bubble.right" : "terminal") {
                                showTerminal.toggle()
                                dismiss()
                            }
                        }
                        if !isTerm {
                            action("查看改动并评论", "text.bubble") {
                                dismiss()
                                review()
                            }
                            .accessibilityIdentifier("info-review")
                        }
                        if let task {
                            action(String(localized: "\(model.agentTitle(c.workspace, task)) 的其他会话"), "clock.arrow.circlepath") {
                                dismiss()
                                nav.push(.agent(agentKind(task)))
                            }
                        }
                        if c.workspace != model.scratchID {
                            action("打开项目", "folder") {
                                dismiss()
                                nav.push(.project(c.workspace))
                            }
                        }
                        action("重新读取会话", "arrow.clockwise") {
                            Task { await model.load(model.transcript(workspace: c.workspace, session: c.session)) }
                            dismiss()
                        }
                    }
                    if model.isRunning(c.session), !model.readOnly {
                        Button {
                            Task { await model.cancel(workspace: c.workspace, session: c.session) }
                            dismiss()
                        } label: {
                            Label("停止这一轮", systemImage: "stop.circle")
                        }
                        .buttonStyle(.pc(.danger, .large))
                        .padding(.top, 16)
                    }
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 24)
            }
            .background(Pc.paper.ignoresSafeArea())
            .navigationTitle("会话信息")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }.accessibilityIdentifier("info-done")
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private func agentKind(_ t: TaskMeta) -> String { model.agentKey(conversation.workspace, t) }

    private func action(_ title: String, _ icon: String, _ run: @escaping () -> Void) -> some View {
        Button(action: run) {
            HStack(spacing: 12) {
                Image(systemName: icon).scaledFont(16, weight: .medium).foregroundStyle(Pc.ink2).frame(minWidth: 24).accessibilityHidden(true)
                Text(LocalizedStringKey(title)).font(.body).foregroundStyle(Pc.ink)
                Spacer(minLength: 0)
                Disclosure()
            }
            .padding(.vertical, 12)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPress())
    }
}
