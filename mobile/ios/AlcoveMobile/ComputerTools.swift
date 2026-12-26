import AlcoveKit
import SwiftUI

struct ComputerTools: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            NavigationLink { AllDesktops() } label: { Label("所有电脑", systemImage: "desktopcomputer") }
            if model.active?.isDemo == false {
                NavigationLink { AutomationPanel() } label: { Label("自动化", systemImage: "clock.arrow.circlepath") }
                if !model.readOnly {
                    NavigationLink { PersonalBots() } label: { Label("新建与设置助手", systemImage: "person.crop.circle.badge.plus") }
                }
                NavigationLink { UsagePanel() } label: { Label("用量", systemImage: "chart.bar") }
            }
            NavigationLink { OutboxPanel() } label: {
                Label("待发送消息", systemImage: "tray.and.arrow.up")
                if !model.mail.store.queue.isEmpty { Text("\(model.mail.store.queue.count)") }
            }
            NavigationLink { ConnectionLog() } label: { Label("连接日志", systemImage: "list.bullet.rectangle") }
            if let url = URL(string: UIApplication.openSettingsURLString) {
                Link(destination: url) { Label("在系统设置中更改语言", systemImage: "globe") }
            }
        }
        .buttonStyle(.borderless)
        .labelStyle(ToolLabel())
        .tint(Pc.accent)
    }

    private struct ToolLabel: LabelStyle {
        func makeBody(configuration: Configuration) -> some View {
            HStack(spacing: 12) {
                configuration.icon.dynamicTypeSize(...DynamicTypeSize.xLarge).frame(width: 42, height: 42)
                    .background(Pc.well, in: RoundedRectangle(cornerRadius: 12))
                configuration.title.foregroundStyle(Pc.ink).multilineTextAlignment(.leading)
                Spacer()
                Image(systemName: "chevron.right").font(.caption).foregroundStyle(Pc.ink3).accessibilityHidden(true)
            }
            .padding(.vertical, 6)
            .contentShape(Rectangle())
        }
    }
}

private struct AutomationPanel: View {
    @Environment(AppModel.self) private var model
    @State private var refresh = 0
    @State private var saving = false

    var body: some View {
        DesktopContent { try await $0.automations() } content: { rows in
            List {
                if rows.isEmpty { Text("还没有自动化") }
                ForEach(Array(rows.enumerated()), id: \.offset) { _, item in
                    VStack(alignment: .leading, spacing: 6) {
                        Toggle(item.name, isOn: Binding(get: { item.paused != true }, set: { on in
                            saving = true
                            Task {
                                defer { saving = false }
                                do {
                                    try await model.live().pause(item, paused: !on)
                                    refresh += 1
                                } catch { model.report(error) }
                            }
                        })).disabled(model.readOnly || saving || !model.online)
                        Text([item.botName, item.workspaceName, item.cron, item.tz].compactMap { $0 }.joined(separator: " · "))
                            .font(.caption).foregroundStyle(Pc.ink3)
                        if let next = item.next { Text("下次运行 \(next.formatted())").font(.footnote) }
                        if let last = item.last { Text("上次运行 \(last.formatted())").font(.footnote) }
                        Text(item.prompt).font(.subheadline).textSelection(.enabled)
                    }
                }
            }
        }
        .id(refresh)
        .navigationTitle("自动化")
    }
}

private struct PersonalBots: View {
    @Environment(AppModel.self) private var model
    @State private var editing: BotSettings?
    @State private var refresh = 0

    var body: some View {
        DesktopContent { try await $0.personalBots() } content: { bots in
            List {
                Button("新建助手", systemImage: "plus") { editing = BotSettings() }
                Section("自建助手") {
                    ForEach(bots) { bot in
                        Button { editing = bot } label: {
                            HStack(spacing: 12) {
                                if let contact = model.bot(id: bot.id) { BotAvatar(bot: contact, size: 40) }
                                VStack(alignment: .leading) {
                                    Text(bot.name).foregroundStyle(Pc.ink)
                                    Text(bot.signature).font(.footnote).foregroundStyle(Pc.ink3)
                                }
                            }
                        }
                    }
                }
            }
        }
        .id(refresh)
        .navigationTitle("助手设置")
        .sheet(item: $editing) { bot in
            BotEditor(bot: bot) { refresh += 1 }
        }
    }
}

private struct BotSkillsPage: View {
    @Binding var bot: BotSettings
    @State private var query = ""

    var body: some View {
        DesktopContent { try await $0.botSkills(bot.id) } content: { skills in
            let matches = skills.filter {
                query.isEmpty || [$0.name, $0.description, $0.plugin].joined(separator: " ").localizedCaseInsensitiveContains(query)
            }
            List {
                Text("选中的技能说明会随对话发给此助手。返回助手设置后点保存。")
                    .font(.footnote).foregroundStyle(Pc.ink3)
                if matches.isEmpty { Text("没有匹配的技能") }
                ForEach(matches) { skill in
                    Toggle(isOn: selection(skill)) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text(skill.name).font(.headline)
                            Text(source(skill)).font(.caption).foregroundStyle(Pc.ink3)
                            if !skill.description.isEmpty { Text(skill.description).font(.footnote) }
                        }
                    }
                }
            }
        }
        .searchable(text: $query, prompt: "搜索技能")
        .navigationTitle("管理技能")
    }

    private func source(_ skill: BotSkill) -> String {
        if !skill.available { return "技能不可用，可取消选择" }
        if skill.scope == "plugin" { return "插件 · " + skill.plugin }
        return skill.scope == "bot" ? "助手自带" : "个人"
    }

    private func selection(_ skill: BotSkill) -> Binding<Bool> {
        Binding {
            bot.skillChanges?[skill.name] ?? skill.selected
        } set: { on in
            var changes = bot.skillChanges ?? [:]
            changes[skill.name] = on == skill.selected ? nil : on
            bot.skillChanges = changes
        }
    }
}

private struct BotEditor: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State var bot: BotSettings
    var saved: () -> Void
    @State private var saving = false
    @State private var errorText = ""
    @State private var discard = false

    var body: some View {
        NavigationStack {
            Form {
                TextField("名字", text: $bot.name)
                TextField("简介", text: $bot.signature, axis: .vertical)
                if bot.canManageSkills == true {
                    NavigationLink {
                        BotSkillsPage(bot: $bot)
                    } label: {
                        Label("管理技能", systemImage: "books.vertical")
                    }
                }
                Section("助手指令") { TextEditor(text: $bot.soul).frame(minHeight: 180) }
                if bot.id.isEmpty { Text("使用电脑的默认模型，仅在本机运行，不授予项目访问权限。").font(.footnote) }
                if !errorText.isEmpty { Text(errorText).foregroundStyle(.red) }
            }
            .disabled(saving)
            .navigationTitle("助手设置")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { discard = true }.disabled(saving) }
                ToolbarItem(placement: .confirmationAction) {
                    Button("保存") {
                        saving = true
                        Task {
                            defer { saving = false }
                            do {
                                _ = try await model.live().saveBot(bot)
                                saved()
                                dismiss()
                            } catch { errorText = error.localizedDescription }
                        }
                    }.disabled(saving || bot.name.isEmpty || bot.soul.isEmpty || model.readOnly || !model.online)
                }
            }
            .confirmationDialog("放弃未保存的修改？", isPresented: $discard, titleVisibility: .visible) {
                Button("放弃修改", role: .destructive) { dismiss() }
            }
        }
        .interactiveDismissDisabled()
    }
}

private struct UsagePanel: View {
    var body: some View {
        DesktopContent { try await $0.tokenUsage() } content: { usage in
            List {
                Section("本月") { totals(usage.Month) }
                Section("累计") { totals(usage.Total) }
                Section("按项目") {
                    ForEach(usage.Workspaces ?? [], id: \.ID) { row in
                        LabeledContent(row.Name ?? "", value: row.Total.formatted())
                    }
                }
                Section("每日用量") {
                    ForEach((usage.Days ?? []).reversed(), id: \.Day) { row in
                        LabeledContent(row.Day ?? "", value: row.Total.formatted())
                    }
                }
            }
        }.navigationTitle("用量")
    }

    @ViewBuilder private func totals(_ counts: TokenUsage.Counts) -> some View {
        LabeledContent("Token", value: counts.Total.formatted())
        LabeledContent("回复", value: counts.Replies.formatted())
        LabeledContent("输入", value: counts.Input.formatted())
        LabeledContent("输出", value: counts.Output.formatted())
        LabeledContent("读取缓存", value: counts.CacheRead.formatted())
        LabeledContent("写入缓存", value: counts.CacheWrite.formatted())
    }
}

private struct AllDesktops: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    @State private var reports: [String: Summary] = [:]
    @State private var offline = Set<String>()

    typealias Summary = DesktopSummary

    var body: some View {
        let hosts = model.desktops.filter { !$0.isDemo }
        let totals = hosts.compactMap { reports[$0.id] }
        List {
            Section("汇总") {
                LabeledContent("在线", value: "\(totals.count) / \(hosts.count)")
                LabeledContent("会话", value: totals.reduce(0) { $0 + $1.tasks }.formatted())
                LabeledContent("进行中", value: totals.reduce(0) { $0 + $1.running }.formatted())
                LabeledContent("待处理", value: totals.reduce(0) { $0 + $1.waiting }.formatted())
            }
            ForEach(hosts) { desk in
                Section {
                    Button(desk.deviceName) {
                        model.select(desk.id)
                        nav.me = false
                    }
                    if let info = reports[desk.id] {
                        Text("\(info.projects) 个项目 · \(info.tasks) 个会话")
                        Text("\(info.running) 进行中 · \(info.waiting) 待处理").foregroundStyle(Pc.ink3)
                    } else if offline.contains(desk.id) { Text("离线") }
                    else { ProgressView() }
                }
            }
        }
        .navigationTitle("所有电脑")
        .task { await reload(hosts) }
        .refreshable { await reload(hosts) }
    }

    private func reload(_ hosts: [TrustedDesktop]) async {
        guard let identity = model.identity else { return }
        reports = [:]
        offline = []
        await withTaskGroup(of: (String, Summary?).self) { group in
            for desk in hosts {
                if desk.id == model.activeID, model.online, let snapshot = model.snapshot {
                    reports[desk.id] = Summary(snapshot, terminals: Array(model.terminalInfos.values))
                    continue
                }
                group.addTask {
                    do {
                        let (_, connection) = try await Connector.connect(desk, local: identity)
                        defer { connection.close() }
                        return (desk.id, Summary(try await connection.snapshot()))
                    } catch { return (desk.id, nil) }
                }
            }
            for await (id, summary) in group where !Task.isCancelled {
                if let summary { reports[id] = summary } else { offline.insert(id) }
            }
        }
    }
}

/// Never store endpoint strings, raw errors, tokens or request parameters.
struct ConnectionEvent: Identifiable {
    let id = UUID()
    let at = Date()
    let desktop: String
    let message: String

    init(desktop: String, link: AppModel.Link, issue: ConnectionIssue?, elapsed: Int? = nil) {
        self.desktop = desktop
        switch link {
        case .connecting: message = String(localized: "正在连接")
        case .online(let transport):
            var label = NSLocalizedString(transport.label, comment: "")
            if case .punched(let endpoint) = transport {
                label += endpoint == "webrtc" ? " · WebRTC" : " · QUIC"
            }
            if let elapsed { label += " · \(elapsed) ms" }
            message = label
        case .offline(_, let rejected): message = issue?.message ?? (rejected ? String(localized: "连接被拒绝") : String(localized: "连接中断"))
        case .idle: message = String(localized: "已断开")
        }
    }
}

struct ConnectionLog: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        List(model.connectionEvents.reversed()) { event in
            VStack(alignment: .leading, spacing: 4) {
                Text(event.message)
                Text("\(event.at.formatted()) · \(event.desktop)").font(.caption).foregroundStyle(Pc.ink3)
            }
        }.navigationTitle("连接日志")
    }
}
