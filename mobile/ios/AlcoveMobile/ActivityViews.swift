import AlcoveKit
import SwiftUI

private struct ActivityPart {
    let name: String
    let count: Int
    let color: Color

    init(_ name: String, _ count: Int, _ color: Color) {
        self.name = name
        self.count = count
        self.color = color
    }
}

private struct ActivityBar: View {
    let parts: [ActivityPart]
    @Binding var selected: String?
    @ScaledMetric(relativeTo: .footnote) private var width = 84.0

    private func toggle(_ name: String) {
        selected = selected == name ? nil : name
    }

    var body: some View {
        let visible = parts.filter { $0.count > 0 }
        let total = max(1, visible.reduce(0) { $0 + $1.count })
        GeometryReader { geo in
            HStack(spacing: 2) {
                ForEach(visible, id: \.name) { p in
                    Button { toggle(p.name) } label: {
                        p.color.opacity(selected == nil || selected == p.name ? 1 : 0.32).frame(width: max(0, geo.size.width - CGFloat(visible.count-1)*2) * CGFloat(p.count)/CGFloat(total))
                    }
                    .buttonStyle(.plain)
                }
            }
            .clipShape(Capsule())
        }
        .frame(height: 8)
        .accessibilityHidden(true)
        LazyVGrid(columns: [GridItem(.adaptive(minimum: width), alignment: .leading)], alignment: .leading) {
            ForEach(visible, id: \.name) { p in
                let active = selected == p.name
                Button { toggle(p.name) } label: {
                    HStack(spacing: 5) {
                        Circle().fill(p.color).frame(width: 8, height: 8)
                        Text("\(NSLocalizedString(p.name, comment: "")) \(p.count)").font(.footnote.monospacedDigit())
                    }
                    .foregroundStyle(active ? Pc.ink : Pc.ink2)
                    .padding(.horizontal, 9).frame(minHeight: 34)
                    .background(p.color.opacity(active ? 0.18 : 0.06), in: Capsule())
                    .overlay(Capsule().strokeBorder(p.color.opacity(active ? 0.7 : 0)))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).accessibilityIdentifier("filter-\(p.name)")
                .accessibilityAddTraits(active ? .isSelected : [])
            }
        }
    }
}

struct TurnProgress: View {
    let activity: TurnActivity
    let reveal: () -> Void
    @State private var filter: String?
    @State private var expanded = false

    var body: some View {
        if activity.count > 0 {
            VStack(alignment: .leading, spacing: 8) {
                Button {
                    expanded.toggle()
                    if expanded { reveal() } else { filter = nil }
                } label: {
                    HStack(spacing: 6) {
                        Image(systemName: "chart.bar.xaxis").accessibilityHidden(true)
                        Text("本轮执行 · \(activity.count) 步")
                        if activity.failed > 0 { StatusChip(text: "有失败", tone: .failed) }
                        Image(systemName: expanded ? "chevron.up" : "chevron.down")
                            .font(.caption2.bold()).accessibilityHidden(true)
                        Spacer(minLength: 0)
                    }
                    .font(.footnote.weight(.medium)).foregroundStyle(Pc.ink2)
                    .frame(minHeight: 44).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("turn-activity")
                if expanded {
                    if filter != nil {
                        Button("收起步骤") { filter = nil }.font(.footnote).foregroundStyle(Pc.accent)
                    }
                    ActivityBar(parts: [
                        ActivityPart("成功", activity.done, Pc.done), ActivityPart("进行中", activity.running, Pc.accent),
                        ActivityPart("出错", activity.failed, Pc.danger), ActivityPart("已停止", activity.stopped, Pc.ink3)
                    ], selected: $filter)
                    if let filter {
                        let matches = activity.steps.filter { $0.stepState.rawValue == filter }
                        if matches.isEmpty { Text("当前没有\(NSLocalizedString(filter, comment: ""))的步骤").font(.footnote).foregroundStyle(Pc.ink2) }
                        ForEach(matches) { row in
                            let verb = ToolVerb.of(row.toolName)
                            HStack(alignment: .firstTextBaseline) {
                                Label(row.agent.isEmpty ? verb.verb : String(localized: "子代理"), systemImage: verb.icon).foregroundStyle(Pc.ink)
                                Text(ToolArgs.summary(row.args, tool: row.toolName)).foregroundStyle(Pc.ink2).lineLimit(2)
                            }
                            .font(.footnote).accessibilityElement(children: .combine)
                            .accessibilityIdentifier("step-detail")
                        }
                    }
                    if activity.agents > 0 {
                        Text("\(activity.agents) 个子代理 · 内部执行 \(activity.childSteps) 步").font(.caption).foregroundStyle(Pc.ink2)
                    }
                }
            }
            .onChange(of: filter) { if filter != nil { reveal() } }
            .onChange(of: activity.steps.first?.id) { filter = nil; expanded = false }
        }
    }
}

enum ProjectFilter: Equatable {
    case status(String)
    case day(Date)

    @MainActor static func status(of task: TaskMeta, workspace: String, in model: AppModel) -> String {
        if model.waiting(task.id, in: workspace) { return "待处理" }
        return model.isRunning(task.id) ? "进行中" : "未运行"
    }

    @MainActor func matches(_ task: TaskMeta, workspace: String, in model: AppModel) -> Bool {
        switch self {
        case .status(let name): return Self.status(of: task, workspace: workspace, in: model) == name
        case .day(let date): return task.updatedAt.map { Calendar.current.isDate($0, inSameDayAs: date) } ?? false
        }
    }

    var title: String {
        switch self {
        case .status(let name): return NSLocalizedString(name, comment: "")
        case .day(let day): return String(localized: "\(day.formatted(.dateTime.month().day())) 更新")
        }
    }
}

struct ProjectOverview: View {
    @Environment(AppModel.self) private var model
    let workspace: String
    let tasks: [TaskMeta]
    @Binding var filter: ProjectFilter?
    @State private var expanded = false

    var body: some View {
        if !tasks.isEmpty {
            let counts = Dictionary(grouping: tasks) { ProjectFilter.status(of: $0, workspace: workspace, in: model) }
            VStack(alignment: .leading, spacing: 10) {
                Button {
                    withAnimation(.snappy) { expanded.toggle() }
                } label: {
                    HStack {
                        Label("项目概览", systemImage: "chart.bar").font(.subheadline.weight(.semibold))
                        Spacer()
                        Text("近 7 天").font(.caption)
                        Image(systemName: expanded ? "chevron.up" : "chevron.down").font(.caption).accessibilityHidden(true)
                    }
                    .contentShape(Rectangle()).frame(minHeight: 36)
                }
                .buttonStyle(.plain).foregroundStyle(Pc.ink).accessibilityIdentifier("project-overview")
                .accessibilityValue(expanded ? "已展开" : "已收起")
                ActivityBar(parts: [
                    ActivityPart("待处理", counts["待处理"]?.count ?? 0, Pc.wait),
                    ActivityPart("进行中", counts["进行中"]?.count ?? 0, Pc.accent),
                    ActivityPart("未运行", counts["未运行"]?.count ?? 0, Pc.ink3)
                ], selected: Binding(get: {
                    if case .status(let name) = filter { return name }
                    return nil
                }, set: { filter = $0.map(ProjectFilter.status) }))
                if expanded {
                    let days = projectDays()
                    Text("近 7 天 · 按会话最后更新日").font(.caption).foregroundStyle(Pc.ink2)
                    let peak = CGFloat(max(1, days.map(\.count).max() ?? 0))
                    HStack(alignment: .bottom, spacing: 4) {
                        ForEach(days, id: \.date) { d in
                            let active = filter == .day(d.date)
                            Button { filter = active ? nil : .day(d.date) } label: {
                                VStack(spacing: 5) {
                                    Spacer(minLength: 0)
                                    Text("\(d.count)").font(.caption.weight(.medium).monospacedDigit()).lineLimit(1).minimumScaleFactor(0.6)
                                    RoundedRectangle(cornerRadius: 4).fill(Pc.accent.gradient)
                                        .frame(width: 18, height: max(2, 64 * CGFloat(d.count) / peak))
                                        .opacity(d.count == 0 ? 0.18 : 1)
                                    Text(d.day).font(.caption2).lineLimit(1).minimumScaleFactor(0.5)
                                }
                                .foregroundStyle(active ? Pc.accent : Pc.ink2)
                                .padding(.vertical, 6).frame(maxWidth: .infinity).frame(minHeight: 120)
                                .background(Pc.accent.opacity(active ? 0.13 : 0), in: RoundedRectangle(cornerRadius: 9))
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain).accessibilityIdentifier("day-\(d.day)")
                            .accessibilityLabel("\(d.day)更新了 \(d.count) 个会话")
                            .accessibilityAddTraits(active ? .isSelected : [])
                        }
                    }
                    // Seven columns share the width.
                    .dynamicTypeSize(...DynamicTypeSize.accessibility2)
                }
                if let filter {
                    HStack {
                        Text(filter.title).foregroundStyle(Pc.ink)
                        Spacer()
                        Button("清除筛选") { self.filter = nil }.foregroundStyle(Pc.accent)
                    }.font(.footnote.weight(.medium))
                }
            }
            .padding(.horizontal, 14).padding(.vertical, 12)
            .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rCard))
        }
    }

    private struct Day {
        let date: Date
        let day: String
        let count: Int
    }

    private func projectDays() -> [Day] {
        let calendar = Calendar.current
        let today = calendar.startOfDay(for: Date())
        let counts = Dictionary(grouping: tasks.compactMap(\.updatedAt)) { calendar.startOfDay(for: $0) }
        return (-6...0).compactMap { offset in
            guard let day = calendar.date(byAdding: .day, value: offset, to: today) else { return nil }
            return Day(date: day, day: offset == 0 ? String(localized: "今天") : "\(calendar.component(.month, from: day))/\(calendar.component(.day, from: day))",
                       count: counts[day]?.count ?? 0)
        }
    }
}
