import AlcoveKit
import SwiftUI

/// 待办: what waits on you, what runs, and what ended, across the desktop.
struct InboxTab: View {
    enum Filter: Hashable, CaseIterable {
        case waiting, running, ended, alerts
        var title: String {
            switch self {
            case .waiting: "待处理"
            case .running: "进行中"
            case .ended: "已结束"
            case .alerts: "通知"
            }
        }
    }

    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav

    var body: some View {
        @Bindable var nav = nav
        NavigationStack(path: $nav.inbox) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    Picker("显示", selection: $nav.inboxFilter) {
                        ForEach(Filter.allCases, id: \.self) { f in
                            Text(label(f)).tag(f)
                        }
                    }
                    .pickerStyle(.segmented)
                    .padding(.top, 4)
                    .accessibilityIdentifier("inbox-filter")
                    switch nav.inboxFilter {
                    case .waiting: waiting
                    case .running: running
                    case .ended: ended
                    case .alerts:
                        if model.snapshot?.pushAvailable == true || model.pushEnabled {
                            Toggle("这台电脑的后台推送", isOn: Binding(
                                get: { model.pushEnabled },
                                set: { enabled in Task { await model.changePush(enabled) } }
                            ))
                            .disabled(!model.online || model.pushBusy)
                            .padding(.vertical, 12)
                            Text(model.pushStatus.isEmpty
                                ? "开启后，电脑会通过配置的推送服务向 Apple 发送设备推送标识和通知摘要。"
                                : model.pushStatus)
                                .font(.caption).foregroundStyle(.secondary)
                        }
                        let alerts = model.snapshot?.taskAlerts ?? []
                        if alerts.isEmpty { Text("还没有通知").foregroundStyle(.secondary).padding(.vertical) }
                        ForEach(alerts) { item in
                            VStack(alignment: .leading, spacing: 6) {
                                Text(item.message)
                                Text(Date(timeIntervalSince1970: Double(item.at) / 1000), format: .dateTime.month().day().hour().minute())
                                    .font(.caption).foregroundStyle(.secondary)
                            }.padding(.vertical, 12)
                            Divider()
                        }
                    }
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 24)
                .animation(.snappy(duration: 0.22), value: nav.inboxFilter)
            }
            .background(Pc.paper.ignoresSafeArea())
            .navigationTitle("待办")
            .navigationBarTitleDisplayMode(.large)
            .toolbar { ToolbarItem(placement: .topBarLeading) { MeButton() } }
            .navigationDestination(for: Route.self) { RouteDestination(route: $0, path: $nav.inbox) }
        }
    }

    private func label(_ f: Filter) -> String {
        let n: Int
        switch f {
        case .waiting: n = model.waitingCount
        case .running: n = model.runningConversations.count + activePanel.count
        case .ended, .alerts: n = 0
        }
        return n > 0 ? "\(f.title) \(n)" : f.title
    }

    // MARK: 待处理

    @ViewBuilder
    private var waiting: some View {
        let approvals = model.approvals
        let questions = model.questions
        let panel = model.panelWaiting
        let terms = model.terminalsWaiting
        if approvals.isEmpty, questions.isEmpty, panel.isEmpty, terms.isEmpty {
            EmptyState(symbol: "checkmark.circle", title: "没有等你的事", text: "审批、Index 交来的问题和等你按键的终端会出现在这里。") {}
                .padding(.top, 60)
                .frame(maxWidth: .infinity)
        }
        if !approvals.isEmpty {
            ListSection(title: "审批", count: approvals.count)
            VStack(spacing: 10) {
                ForEach(approvals) { a in
                    ApprovalCard(approval: a) { nav.open(a.workspaceId, a.request.sessionId) }
                }
            }
        }
        if !questions.isEmpty {
            ListSection(title: "要你回答", count: questions.count)
            VStack(spacing: 10) {
                ForEach(questions) { q in
                    QuestionCard(question: q) { nav.answering = q }
                }
            }
        }
        if !terms.isEmpty {
            ListSection(title: "终端等你操作", count: terms.count)
            ForEach(terms, id: \.sessionId) { t in
                Button { nav.open(t.workspaceId, t.sessionId) } label: { TerminalWaitRow(info: t) }
                    .buttonStyle(RowPress())
            }
        }
        if !panel.isEmpty {
            ListSection(title: "任务面板", count: panel.count)
            VStack(spacing: 10) {
                ForEach(panel) { PanelTaskCard(task: $0) }
            }
        }
    }

    // MARK: 进行中

    /// Panel tasks under way that wait on no one.
    private var activePanel: [PanelTask] {
        (model.snapshot?.panelTasks ?? []).filter {
            !$0.waitsOnUser && ["planning", "awaiting_start", "queued", "running", "waiting"].contains($0.state)
        }
    }

    @ViewBuilder
    private var running: some View {
        let convs = model.runningConversations
        let panel = activePanel
        let runtimes = model.runtimes
        if convs.isEmpty, panel.isEmpty, runtimes.isEmpty {
            EmptyState(symbol: "moon.zzz", title: "没有在跑的任务", text: "在对话里交给 Index 或别的 Agent 的事，跑起来时会出现在这里。") {}
                .padding(.top, 60)
                .frame(maxWidth: .infinity)
        }
        if !convs.isEmpty {
            ListSection(title: "会话", count: convs.count, tone: .running)
            conversationList(convs)
        }
        if !panel.isEmpty {
            ListSection(title: "任务面板", count: panel.count, tone: .running)
            VStack(spacing: 10) {
                ForEach(panel) { PanelTaskCard(task: $0) }
            }
        }
        if !runtimes.isEmpty {
            ListSection(title: "运行时", count: runtimes.count, tone: .running)
            VStack(spacing: 8) {
                ForEach(runtimes) { RuntimeRow(runtime: $0) }
            }
        }
    }

    // MARK: 已结束

    @ViewBuilder
    private var ended: some View {
        let convs = model.recentConversations(limit: 60).filter { !model.isRunning($0.task.id) && !model.waiting($0.task.id) }
        let panel = (model.snapshot?.panelTasks ?? []).filter { ["done", "failed", "cancelled"].contains($0.state) }
        if convs.isEmpty, panel.isEmpty {
            EmptyState(symbol: "tray", title: "还没有结束的任务", text: "做完、停止或退出的会话会按时间列在这里。") {}
                .padding(.top, 60)
                .frame(maxWidth: .infinity)
        }
        if !panel.isEmpty {
            ListSection(title: "任务面板", count: panel.count, tone: .quiet)
            ForEach(panel) { p in EndedPanelRow(task: p) }
        }
        let groups = Dictionary(grouping: convs) { When.bucket($0.task.updatedAt) }
        ForEach(When.Bucket.allCases.filter { groups[$0] != nil }, id: \.self) { b in
            ListSection(title: b.title)
            conversationList(groups[b]!)
        }
    }

    private func conversationList(_ list: [(workspace: String, task: TaskMeta)]) -> some View {
        LazyVStack(spacing: 0) {
            ForEach(Array(list.enumerated()), id: \.element.task.id) { i, c in
                Button { nav.open(c.workspace, c.task.id) } label: {
                    VStack(alignment: .leading, spacing: 0) {
                        ChatRow(workspace: c.workspace, task: c.task)
                        if let t = c.task.terminal, t.exited == true {
                            Text(t.exitCode.map { "已退出（\($0)）" } ?? "已退出")
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(t.exitCode == 0 || t.exitCode == nil ? Pc.ink3 : Pc.danger)
                                .padding(.leading, 62)
                                .padding(.bottom, 8)
                                .padding(.top, -4)
                        }
                    }
                }
                .buttonStyle(RowPress())
                if i < list.count - 1 { RowDivider() }
            }
        }
    }
}

/// A terminal session that waits on a key, to open and answer.
private struct TerminalWaitRow: View {
    @Environment(AppModel.self) private var model
    var info: TerminalSessionInfo

    var body: some View {
        let title = model.task(info.workspaceId, info.sessionId)?.title ?? ""
        HStack(spacing: 12) {
            Image(systemName: "terminal")
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(Pc.termInk)
                .frame(width: 46, height: 46)
                .background(Pc.term, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
            VStack(alignment: .leading, spacing: 3) {
                Text(title.isEmpty ? info.programTitle : title).font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                Text([info.programTitle, model.place(info.workspaceId), info.why ?? "等你按键"].filter { !$0.isEmpty }.joined(separator: " · "))
                    .font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(2)
            }
            Spacer(minLength: 4)
            StatusChip(text: "终端等待", tone: .waiting)
        }
        .padding(.vertical, 10)
        .contentShape(Rectangle())
    }
}

/// A panel task that ended: done, failed or cancelled.
private struct EndedPanelRow: View {
    @Environment(AppModel.self) private var model
    var task: PanelTask

    var body: some View {
        HStack(spacing: 12) {
            StatusMark(tone: tone, size: 18).frame(width: 46)
            VStack(alignment: .leading, spacing: 3) {
                Text(task.title).font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(2)
                Text([state, task.workspaceId.map { model.place($0) } ?? ""].filter { !$0.isEmpty }.joined(separator: " · "))
                    .font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
            }
            Spacer(minLength: 0)
        }
        .padding(.vertical, 10)
    }

    private var tone: Tone {
        switch task.state {
        case "done": .done
        case "failed": .failed
        default: .stopped
        }
    }

    private var state: String {
        switch task.state {
        case "done": "已完成"
        case "failed": "失败"
        default: "已取消"
        }
    }
}
