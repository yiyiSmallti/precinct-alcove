import AlcoveKit
import SwiftUI

/// Stable even when two projects have sessions with the same name.
private struct ThreadLink: Identifiable {
    let workspace: String
    let task: TaskMeta
    var id: OpenConversation { .init(workspace: workspace, session: task.id) }
}

private struct ThreadRows: View {
    @Environment(Navigator.self) private var nav
    let rows: [ThreadLink]

    var body: some View {
        LazyVStack(spacing: 0) {
            ForEach(rows) { row in
                Button { nav.open(row.workspace, row.task.id) } label: {
                    ChatRow(workspace: row.workspace, task: row.task, compact: true)
                }
                .buttonStyle(RowPress())
                .accessibilityIdentifier("thread-\(row.task.id)")
                if row.id != rows.last?.id { RowDivider(inset: 48) }
            }
        }
    }
}

/// Show concrete destinations above the contacts. The total also includes
/// requests that have no task page, so keep the link to the full inbox.
struct WaitingConversations: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    var body: some View {
        let pending = model.recentConversations(limit: .max)
            .lazy.filter { model.waiting($0.task.id, in: $0.workspace) }.prefix(2)
        VStack(spacing: 0) {
            WaitingLink(count: model.waitingCount) { nav.showWaiting() }
            ThreadRows(rows: pending.map { ThreadLink(workspace: $0.workspace, task: $0.task) })
            RowDivider(inset: 0).padding(.top, 6)
        }
    }
}

private struct WaitingLink: View {
    let count: Int
    let action: () -> Void
    var body: some View {
        Button(action: action) {
            HStack(spacing: 5) {
                Text("\(count) 件事等你处理").foregroundStyle(Pc.wait)
                Spacer()
                Text("去待办").foregroundStyle(Pc.accent)
                Image(systemName: "chevron.right").font(.caption2.bold()).foregroundStyle(Pc.accent).accessibilityHidden(true)
            }
            .font(.footnote.weight(.semibold))
            .frame(minHeight: 44).contentShape(Rectangle())
        }
        .buttonStyle(RowPress())
        .accessibilityIdentifier("waiting-line")
    }
}

/// Filter only these rows. Browsing a different project must never redirect
/// the message being composed at the bottom of the screen.
struct ConversationList: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @State private var project: String?
    @State private var collapsed = Set<SectionKind>()

    private enum SectionKind: String, CaseIterable {
        case waiting = "待处理", working = "进行中", finished = "已结束"
    }

    var body: some View {
        let all = model.recentConversations(limit: .max)
        let ids = Set(all.map(\.workspace))
        let places = model.workspaces.filter { ids.contains($0.id) }
        let selected = places.count > 1 ? places.first { $0.id == project }?.id : nil
        let rows = all.compactMap { item -> ThreadLink? in
            guard selected == nil || item.workspace == selected else { return nil }
            return ThreadLink(workspace: item.workspace, task: item.task)
        }
        let groups = Dictionary(grouping: rows) { row -> SectionKind in
            if model.waiting(row.task.id, in: row.workspace) { return .waiting }
            return model.isRunning(row.task.id) ? .working : .finished
        }
        if places.count > 1 {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    chip(nil, String(localized: "全部项目"), selected: selected)
                    ForEach(places) { w in chip(w.id, model.place(w.id), selected: selected) }
                }
            }
            .accessibilityLabel("筛选项目")
        }
        if selected == nil, model.waitingCount > 0 {
            WaitingLink(count: model.waitingCount) { nav.showWaiting() }
            ThreadRows(rows: groups[.waiting] ?? [])
        }
        ForEach(SectionKind.allCases, id: \.self) { kind in
            if let items = groups[kind], kind != .waiting || selected != nil || model.waitingCount == 0 {
                let hidden = collapsed.contains(kind)
                Button {
                    if hidden { collapsed.remove(kind) } else { collapsed.insert(kind) }
                } label: {
                    HStack(spacing: 6) {
                        Text(LocalizedStringKey(kind.rawValue))
                        Text("\(items.count)").monospacedDigit()
                        Spacer()
                        Image(systemName: hidden ? "chevron.right" : "chevron.down")
                            .font(.caption2.bold()).accessibilityHidden(true)
                    }
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(kind == .waiting ? Pc.wait : Pc.ink2)
                    .frame(minHeight: 44).contentShape(Rectangle())
                }
                .buttonStyle(RowPress())
                .accessibilityValue(hidden ? "已收起" : "已展开")
                .accessibilityIdentifier("thread-group-\(kind)")
                if !hidden { ThreadRows(rows: items) }
            }
        }
        if all.isEmpty {
            EmptyState(symbol: "bubble.left.and.bubble.right", title: "还没有会话",
                       text: model.readOnly ? "电脑上的会话会同步到这里。" : "在下方输入任务，或点右上角「新会话」。") {}
                .frame(maxWidth: .infinity).padding(.top, 40)
        }
    }

    private func chip(_ id: String?, _ text: String, selected: String?) -> some View {
        Button { project = id } label: {
            Text(text).font(.footnote.weight(.medium)).lineLimit(1)
                .foregroundStyle(id == selected ? Pc.onAccent : Pc.ink2)
                .padding(.horizontal, 13).frame(minHeight: 32)
                .background(id == selected ? Pc.accent : Pc.well, in: Capsule())
                .frame(minHeight: 44).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(id == selected ? .isSelected : [])
        .accessibilityIdentifier("thread-project-\(id ?? "all")")
    }
}
