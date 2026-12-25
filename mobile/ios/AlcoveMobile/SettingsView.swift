import AlcoveKit
import SwiftUI

/// 设置: one row per page. What this phone remembers about itself first,
/// then the computer in front and the ones it is paired with.
struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @Binding var path: [Route]
    @State private var keepsChats = AppModel.shared.keepsChats

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 10) {
                linkCard.padding(.top, 8)
                SectionTitle("手机")
                rows([.appearance, .chat, .alerts, .voice, .terminal, .links])
                PaperGroup {
                    ValueRow(title: "离线保存最近的会话", icon: "arrow.down.circle") {
                        Toggle("离线保存最近的会话", isOn: Binding(get: { keepsChats }, set: { keepsChats = $0; model.keepChats($0) }))
                            .labelsHidden().tint(Pc.accent).accessibilityIdentifier("settings-offline-chats")
                    }
                }
                SettingsNote("打开过的最近 40 个会话保存在这部手机上，连不上电脑时也能看。锁屏时加密，不进备份；关掉会立即删除已保存的内容。")
                SectionTitle("电脑")
                rows([.computer, .projects, .desktops])
                SectionTitle("更多")
                rows([.phone, .connection, .about])
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 24)
        }
        .pcGround()
        .navigationTitle("设置")
        .navigationBarTitleDisplayMode(.inline)
    }

    private func rows(_ pages: [SettingsPage]) -> some View {
        PaperGroup {
            ForEach(pages, id: \.self) { page in
                if page != pages.first { GroupDivider(inset: 60) }
                Button { path.append(.settingsPage(page)) } label: {
                    ValueRow(title: page.title, icon: page.icon) { Disclosure() }
                }
                .buttonStyle(RowButtonStyle())
                .accessibilityIdentifier("settings-page-\(page.rawValue)")
            }
        }
    }
}

extension SettingsView {
    /// Index, and where she is reached from this phone; on a desktop
    /// without her conversation, the built-in executor instead.
    private var linkCard: some View {
        let phase: IndexMark.Phase = model.online ? .idle : .stopped
        let who = model.butlerContact ?? model.contact(for: Permission.indexKind)
        return VStack(spacing: 12) {
            AgentAvatar(agent: who, size: 64)
                .opacity(phase == .stopped ? 0.6 : 1)
            VStack(spacing: 5) {
                Text(who.title).scaledFont(24, weight: .semibold, design: .serif, relativeTo: .title2).foregroundStyle(Pc.ink)
                HStack(spacing: 6) {
                    LinkDot()
                    Text(linkLine).font(.footnote).foregroundStyle(Pc.ink2).lineLimit(1)
                }
            }
            if !model.runtimes.isEmpty || model.readOnly {
                HStack(spacing: 8) {
                    if model.readOnly { StatusChip(text: "只读", tone: .quiet) }
                    if !model.runtimes.isEmpty { StatusChip(text: String(localized: "\(model.runtimes.count) 个在运行"), tone: .quiet) }
                }
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 22)
        .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale))
    }

    private var linkLine: String {
        let desk = model.active?.deviceName ?? "电脑"
        switch model.link {
        case .online(let t): return String(localized: "已连接「\(desk)」· \(NSLocalizedString(t.label, comment: ""))")
        case .connecting: return String(localized: "正在连接「\(desk)」…")
        case .offline, .idle: return String(localized: "没连上「\(desk)」")
        }
    }
}

/// 电脑上的设置: the desktop's own settings and what runs there.
struct ComputerSettings: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        SettingsScroll {
            if model.partial || model.snapshot == nil {
                SettingsNote("连上电脑后，才能查看和修改电脑上的设置。").padding(.top, 12)
            } else {
                DesktopSettingsGroup().padding(.top, 12)
                SettingsNote(model.readOnly ? "这部手机只有只读权限，不能修改。" : "改动会保存到「\(model.active?.deviceName ?? "")」，对它的所有设备生效。")
                if !model.runtimes.isEmpty {
                    SectionTitle("正在运行", count: nil)
                    PaperGroup {
                        ForEach(Array(model.runtimes.enumerated()), id: \.offset) { i, r in
                            if i > 0 { GroupDivider() }
                            RuntimeRow(runtime: r)
                        }
                    }
                }
            }
        }
    }
}

/// 项目: the desktop's projects, to add, rename or remove.
struct ProjectSettings: View {
    @Environment(AppModel.self) private var model
    @State private var creating = false
    @State private var renaming: Workspace?
    @State private var removing: Workspace?

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ForEach(model.projects) { w in
                    ProjectRow(workspace: w, rename: { renaming = w }, remove: { removing = w })
                        .projectRemoval(w, removing: $removing)
                    GroupDivider(inset: 60)
                }
                Button { creating = true } label: {
                    HStack(spacing: 12) {
                        Image(systemName: "folder.badge.plus")
                            .font(.subheadline.weight(.semibold))
                            .frame(width: 32, height: 32)
                            .background(Pc.accent.opacity(0.12), in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                        Text("新建项目")
                    }
                    .foregroundStyle(model.readOnly ? Pc.ink3 : Pc.accent)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .frame(minHeight: 52)
                }
                .buttonStyle(RowButtonStyle())
                .disabled(model.readOnly || !model.online)
                .accessibilityIdentifier("settings-new-project")
            }
            .padding(.top, 12)
        }
        .sheet(isPresented: $creating) { NewProjectSheet { _ in } }
        .projectEditing(renaming: $renaming)
    }
}

/// 已配对的电脑, and the account's others.
struct DesktopsSettings: View {
    @Environment(AppModel.self) private var model
    @Binding var path: [Route]
    @State private var forgetting: TrustedDesktop?

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ForEach(model.desktops) { d in
                    DesktopRow(desk: d, active: d.id == model.activeID) {
                        model.select(d.id)
                        path = []
                    } forget: {
                        forgetting = d
                    }
                    GroupDivider()
                }
                Button { path.append(.pair) } label: {
                    HStack(spacing: 12) {
                        Image(systemName: "plus")
                            .font(.subheadline.weight(.semibold))
                            .frame(width: 32, height: 32)
                            .background(Pc.accent.opacity(0.12), in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                        Text("添加电脑")
                    }
                    .foregroundStyle(Pc.accent)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .frame(minHeight: 52)
                }
                .buttonStyle(RowButtonStyle())
            }
            .padding(.top, 12)

            SectionTitle("我的电脑")
            MyComputersGroup { path = [] }
        }
        .confirmationDialog("忘记「\(forgetting?.deviceName ?? "")」？", isPresented: Binding(get: { forgetting != nil }, set: { if !$0 { forgetting = nil } }), titleVisibility: .visible) {
            Button("忘记这台电脑", role: .destructive) {
                if let d = forgetting { model.forget(d.id) }
                forgetting = nil
            }
        } message: {
            Text("这会删除手机上与这台电脑相关的项目列表、离线会话、草稿、待发送消息和附件，无法恢复。电脑仍会信任这部手机。")
        }
    }
}

/// A project on the desktop: its name and folder, with renaming and
/// removing it.
private struct ProjectRow: View {
    @Environment(AppModel.self) private var model
    var workspace: Workspace
    var rename: () -> Void
    var remove: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            WorkspaceAvatar(name: workspace.name)
            VStack(alignment: .leading, spacing: 2) {
                Text(workspace.name).font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                Text(workspace.dir).font(.pcMonoSmall).foregroundStyle(Pc.ink3).lineLimit(1).truncationMode(.head)
            }
            Spacer(minLength: 4)
            if !model.readOnly {
                Menu {
                    Button("改名", systemImage: "pencil", action: rename)
                    Button("移除项目", systemImage: "trash", role: .destructive, action: remove)
                } label: {
                    Image(systemName: "ellipsis")
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(Pc.ink2)
                        .frame(width: 34, height: 34)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel("\(workspace.name) 的操作")
                .accessibilityIdentifier("project-menu-\(workspace.name)")
                .disabled(!model.online)
            }
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .padding(.vertical, 10)
    }
}

private struct DesktopRow: View {
    @Environment(AppModel.self) private var model
    var desk: TrustedDesktop
    var active: Bool
    var select: () -> Void
    var forget: () -> Void

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: "desktopcomputer")
                .font(.subheadline)
                .foregroundStyle(Pc.ink2)
                .frame(width: 32, height: 32)
                .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 8) {
                    Text(desk.deviceName).font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                    if active {
                        StatusChip(text: model.online ? "已连接" : "当前", tone: model.online ? .done : .quiet)
                    }
                }
                Text("安全码 \(desk.safetyNumber)").font(.pcMonoSmall).foregroundStyle(Pc.ink2).textSelection(.enabled)
                Text(detail).font(.footnote).foregroundStyle(Pc.ink3)
            }
            Spacer(minLength: 4)
            Menu {
                if !active { Button("切换到这台", systemImage: "arrow.left.arrow.right", action: select) }
                Button("忘记这台电脑", systemImage: "trash", role: .destructive, action: forget)
            } label: {
                Image(systemName: "ellipsis")
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Pc.ink2)
                    .frame(width: 34, height: 34)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("\(desk.deviceName) 的操作")
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .padding(.vertical, 12)
        .contentShape(Rectangle())
        .onTapGesture { if !active { select() } }
    }

    private var detail: String {
        var parts = [String(localized: "配对于 \(When.day(desk.pairedAt))")]
        if let seen = desk.lastSeen { parts.append(String(localized: "最近连接 \(When.ago(seen))")) }
        parts.append(NSLocalizedString(desk.reachNote, comment: ""))
        return parts.joined(separator: " · ")
    }
}

/// The account's desktops: once a paired desktop handed this phone the
/// account, the others online can be connected with one tap, no code.
private struct MyComputersGroup: View {
    @Environment(AppModel.self) private var model
    var opened: () -> Void
    @State private var forgetting = false

    var body: some View {
        PaperGroup {
            if let account = model.account {
                ValueRow(title: "账号", icon: "person.crop.circle") {
                    Text(account.label).foregroundStyle(Pc.ink2).lineLimit(1)
                }
                GroupDivider()
                ForEach(model.myComputers) { m in
                    memberRow(m)
                    GroupDivider()
                }
                if model.myComputersLoaded, model.myComputers.isEmpty, model.myComputersError == nil {
                    note(String(localized: "没找到在线的其他电脑：同一账号的电脑要开着，并打开「通过 Alcove 服务从外网连接」"))
                    GroupDivider()
                }
                if let e = model.myComputersError {
                    note(e)
                    GroupDivider()
                }
                Button { Task { await model.findMyComputers() } } label: {
                    HStack(spacing: 12) {
                        Group {
                            if model.myComputersBusy { ProgressView() } else { Image(systemName: "magnifyingglass") }
                        }
                        .font(.subheadline.weight(.semibold))
                        .frame(width: 32, height: 32)
                        .background(Pc.accent.opacity(0.12), in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                        Text("查找在线的电脑")
                    }
                    .foregroundStyle(Pc.accent)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .frame(minHeight: 52)
                }
                .buttonStyle(RowButtonStyle())
                .disabled(model.myComputersBusy)
                .accessibilityIdentifier("my-computers-find")
                GroupDivider()
                Button("在这部手机上忘记账号", role: .destructive) { forgetting = true }
                    .font(.subheadline)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .frame(minHeight: 48)
            } else {
                note(model.accountHint ?? String(localized: "在已配对的电脑上，到 设置 › 设备 ›「已信任设备」里点这部手机旁的「把我的账号给这部手机」，之后同一账号的其他电脑点一下就能连，不用再扫码。电脑的账号要设了信任口令。"))
            }
        }
        .task { if model.account != nil, !model.myComputersLoaded { await model.findMyComputers() } }
        .confirmationDialog("在这部手机上忘记账号？", isPresented: $forgetting, titleVisibility: .visible) {
            Button("忘记账号", role: .destructive) { model.forgetAccount() }
        } message: {
            Text("已连过的电脑仍会信任这部手机")
        }
    }

    private func memberRow(_ m: AccountGroup.Member) -> some View {
        Button {
            Task {
                if await model.join(m) { opened() }
            }
        } label: {
            HStack(spacing: 12) {
                Image(systemName: "desktopcomputer")
                    .font(.subheadline)
                    .foregroundStyle(Pc.ink2)
                    .frame(width: 32, height: 32)
                    .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                VStack(alignment: .leading, spacing: 2) {
                    Text(m.name.isEmpty ? String(localized: "未命名的电脑") : m.name).font(.body.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                    Text(model.isPaired(m) ? String(localized: "已配对") : String(localized: "在线 · 点一下连接")).font(.footnote).foregroundStyle(Pc.ink3)
                }
                Spacer(minLength: 4)
                if model.joining == m.deviceID { ProgressView() }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowButtonStyle())
        .disabled(model.joining != nil)
        .accessibilityIdentifier("my-computer-\(m.deviceID)")
    }

    private func note(_ text: String) -> some View {
        Text(text)
            .font(.footnote)
            .foregroundStyle(Pc.ink2)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
    }
}

