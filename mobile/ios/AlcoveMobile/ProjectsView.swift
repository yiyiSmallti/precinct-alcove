import AlcoveKit
import SwiftUI

/// Adds a project on the desktop: browse its folders from the home folder
/// (or a place where projects already are), then take the folder on screen
/// or make a new one in it.
struct NewProjectSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    var created: (Workspace) -> Void

    @State private var listing: DirsListing?
    @State private var loading = false
    @State private var loadError: String?
    @State private var naming = false
    @State private var folderName = ""
    @State private var creating = false
    @State private var createError: String?

    var body: some View {
        NavigationStack {
            // The actions sit under the list, not over it: a bar inset over
            // a scroll view lets the rows show through.
            VStack(spacing: 0) {
                Group {
                    if let l = listing {
                        browser(l)
                    } else if let loadError {
                        VStack {
                            Banner(tone: .failed, text: loadError) {
                                Button("重试") { Task { await go(nil) } }.buttonStyle(.pc(.secondary))
                            }
                            Spacer()
                        }
                        .padding(16)
                    } else {
                        Spinner(size: 22).frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                }
                .frame(maxHeight: .infinity)
                if let l = listing { actions(l) }
            }
            .pcGround()
            .navigationTitle("新建项目")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }.tint(Pc.ink)
                }
            }
        }
        .task { await go(nil) }
        .alert("新建文件夹", isPresented: $naming) {
            TextField("文件夹名称", text: $folderName)
                .accessibilityIdentifier("project-folder-name")
            Button("取消", role: .cancel) {}
            Button("新建") { Task { await create(makeDir: true) } }
        }
    }

    private func browser(_ l: DirsListing) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 10) {
                Crumbs(path: l.path, home: l.home, go: { p in Task { await go(p) } })
                    .padding(.top, 4)
                if let loadError {
                    Banner(tone: .failed, text: loadError) { EmptyView() }
                }
                if l.path == l.home, !places(l).isEmpty {
                    SectionTitle("常用位置")
                    PaperGroup {
                        ForEach(Array(places(l).enumerated()), id: \.offset) { i, p in
                            if i > 0 { GroupDivider(inset: 60) }
                            FolderRow(icon: "folder.badge.gearshape", name: (p as NSString).lastPathComponent, detail: display(p)) {
                                Task { await go(p) }
                            }
                        }
                    }
                }
                SectionTitle(l.path == l.home ? "主目录" : (l.path as NSString).lastPathComponent)
                PaperGroup {
                    if let parent = l.parent {
                        FolderRow(icon: "arrow.turn.left.up", name: "上一级", detail: display(parent), quiet: true) {
                            Task { await go(parent) }
                        }
                        if !l.dirs.isEmpty { GroupDivider(inset: 60) }
                    }
                    ForEach(Array(l.dirs.enumerated()), id: \.element.id) { i, d in
                        if i > 0 { GroupDivider(inset: 60) }
                        FolderRow(icon: d.workspace == nil ? "folder" : "folder.fill", name: d.name,
                                  detail: d.workspace.map { "已是项目「\($0)」" }, project: d.workspace != nil) {
                            Task { await go(d.path) }
                        }
                        .accessibilityIdentifier("dir-\(d.name)")
                    }
                    if l.dirs.isEmpty {
                        Text("这里没有子文件夹").font(.subheadline).foregroundStyle(Pc.ink3)
                            .padding(.horizontal, 16).frame(minHeight: 52)
                    }
                }
                if l.truncated == true {
                    Text("只显示前 \(l.dirs.count) 个").font(.footnote).foregroundStyle(Pc.ink3).padding(.horizontal, 4)
                }
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 16)
        }
        .opacity(loading ? 0.55 : 1)
        .allowsHitTesting(!loading)
        .animation(.easeOut(duration: 0.15), value: loading)
    }

    private func actions(_ l: DirsListing) -> some View {
        let taken = model.workspaces.first { $0.dir == l.path }
        return VStack(alignment: .leading, spacing: 8) {
            if let createError {
                Label(createError, systemImage: "exclamationmark.triangle")
                    .font(.footnote).foregroundStyle(Pc.danger)
            } else if let taken {
                Text("已是项目「\(taken.name)」").font(.footnote).foregroundStyle(Pc.ink3)
            }
            HStack(spacing: 10) {
                Button {
                    folderName = ""
                    createError = nil
                    naming = true
                } label: {
                    Label("新建文件夹", systemImage: "folder.badge.plus")
                }
                .buttonStyle(.pc(.secondary, .medium))
                .accessibilityIdentifier("project-new-folder")
                Button {
                    Task { await create(makeDir: false) }
                } label: {
                    if creating { Spinner(size: 16, color: Pc.onAccent) } else { Text("用这个文件夹") }
                }
                .buttonStyle(.pc(.primary, .medium))
                .disabled(taken != nil)
                .accessibilityIdentifier("project-use-folder")
            }
            .disabled(creating || loading)
        }
        .padding(.horizontal, 16)
        .padding(.top, 12)
        .padding(.bottom, 8)
        .background(Pc.ground.ignoresSafeArea(edges: .bottom))
        .overlay(alignment: .top) { Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale) }
    }

    /// Where projects already are (their parent folders), most used first.
    private func places(_ l: DirsListing) -> [String] {
        var count: [String: Int] = [:]
        for w in model.projects {
            let parent = (w.dir as NSString).deletingLastPathComponent
            if parent != l.home, parent != "/" { count[parent, default: 0] += 1 }
        }
        return count.sorted { $0.value != $1.value ? $0.value > $1.value : $0.key < $1.key }.prefix(4).map(\.key)
    }

    /// A desktop path as the phone shows it: the home folder as ~.
    private func display(_ path: String) -> String {
        guard let home = listing?.home, !home.isEmpty else { return path }
        if path == home { return "~" }
        if path.hasPrefix(home + "/") { return "~" + path.dropFirst(home.count) }
        return path
    }

    private func go(_ path: String?) async {
        loading = true
        do {
            let l = try await model.dirs(path)
            withAnimation(.snappy(duration: 0.2)) { listing = l }
            loadError = nil
            createError = nil
        } catch {
            loadError = error.localizedDescription
        }
        loading = false
    }

    private func create(makeDir: Bool) async {
        guard let l = listing else { return }
        let name = folderName.trimmingCharacters(in: .whitespacesAndNewlines)
        var dir = l.path
        if makeDir {
            if let problem = problem(name, in: l) {
                createError = problem
                return
            }
            dir = (l.path as NSString).appendingPathComponent(name)
        }
        creating = true
        createError = nil
        do {
            let w = try await model.createProject(name: makeDir ? name : "", dir: dir, makeDir: makeDir)
            created(w)
            dismiss()
        } catch {
            createError = error.localizedDescription
        }
        creating = false
    }

    /// What is wrong with a new folder's name, before asking the desktop.
    private func problem(_ name: String, in l: DirsListing) -> String? {
        if name.isEmpty { return "请填写文件夹名称" }
        if name.contains("/") || name.contains(":") { return "文件夹名称里不能有 / 或 :" }
        if name.hasPrefix(".") { return "文件夹名称不能以 . 开头" }
        if l.dirs.contains(where: { $0.name.caseInsensitiveCompare(name) == .orderedSame }) { return "这里已经有「\(name)」" }
        return nil
    }
}

/// The folders from the top down to the one on screen; each takes you there.
private struct Crumbs: View {
    var path: String
    var home: String
    var go: (String) -> Void

    var body: some View {
        let parts = crumbs
        ScrollViewReader { proxy in
            ScrollView(.horizontal) {
                HStack(spacing: 4) {
                    ForEach(Array(parts.enumerated()), id: \.offset) { i, c in
                        if i > 0 {
                            Image(systemName: "chevron.right").font(.system(size: 9, weight: .semibold)).foregroundStyle(Pc.ink3)
                        }
                        Button { go(c.path) } label: {
                            Text(c.name)
                                .font(.subheadline.weight(i == parts.count - 1 ? .semibold : .regular))
                                .foregroundStyle(i == parts.count - 1 ? Pc.ink : Pc.ink2)
                                .padding(.horizontal, 8)
                                .frame(height: 30)
                                .background(i == parts.count - 1 ? Pc.paper : Color.clear, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .id(i)
                    }
                }
                .padding(.horizontal, 2)
            }
            .scrollIndicators(.hidden)
            .defaultScrollAnchor(.trailing)
            .onAppear { proxy.scrollTo(parts.count - 1, anchor: .trailing) }
            // 路径变了以后新的面包屑要等这一轮布局完成才能滚到，所以推到下一轮主循环。
            .onChange(of: path) {
                let last = parts.count - 1
                DispatchQueue.main.async { withAnimation(.snappy(duration: 0.2)) { proxy.scrollTo(last, anchor: .trailing) } }
            }
        }
    }

    private var crumbs: [(name: String, path: String)] {
        var out: [(String, String)] = []
        var rest: Substring
        var at: String
        if !home.isEmpty, path == home || path.hasPrefix(home + "/") {
            out.append(("~", home))
            rest = path.dropFirst(home.count)
            at = home
        } else {
            out.append(("/", "/"))
            rest = Substring(path)
            at = ""
        }
        for part in rest.split(separator: "/") {
            at += "/" + part
            out.append((String(part), at))
        }
        return out
    }
}

private struct FolderRow: View {
    var icon: String
    var name: String
    var detail: String?
    var quiet = false
    var project = false
    var action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 12) {
                Image(systemName: icon)
                    .font(.system(size: 15, weight: .medium))
                    .foregroundStyle(project ? Pc.accent : Pc.ink2)
                    .frame(width: 32, height: 32)
                    .background(project ? Pc.accent.opacity(0.12) : Pc.well, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                VStack(alignment: .leading, spacing: 2) {
                    Text(name).font(.body).foregroundStyle(quiet ? Pc.ink2 : Pc.ink).lineLimit(1)
                    if let detail {
                        Text(detail).font(.caption).foregroundStyle(Pc.ink3).lineLimit(1).truncationMode(.head)
                    }
                }
                Spacer(minLength: 4)
                if !quiet {
                    Image(systemName: "chevron.right").font(.caption.weight(.semibold)).foregroundStyle(Pc.ink3)
                }
            }
            .padding(.horizontal, 16)
            .frame(minHeight: 52)
        }
        .buttonStyle(RowButtonStyle())
    }
}

/// Renaming a project, asked the same way wherever a project is offered.
private struct ProjectEditing: ViewModifier {
    @Environment(AppModel.self) private var model
    @Binding var renaming: Workspace?
    @State private var draft = ""

    func body(content: Content) -> some View {
        content
            .onChange(of: renaming) { _, w in if let w { draft = w.name } }
            .alert("给项目改名", isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
                TextField("项目名称", text: $draft)
                    .accessibilityIdentifier("project-rename-field")
                Button("取消", role: .cancel) { renaming = nil }
                Button("保存") {
                    if let w = renaming { Task { await model.renameProject(w.id, to: draft) } }
                    renaming = nil
                }
            }
    }
}

/// Asking before a project is removed. It goes on the project's own row:
/// iOS shows the question as a popover pointing at the view it is attached
/// to, so on a whole page it would point at the page instead of the row.
private struct ProjectRemoval: ViewModifier {
    @Environment(AppModel.self) private var model
    var workspace: Workspace
    @Binding var removing: Workspace?

    func body(content: Content) -> some View {
        content
            .confirmationDialog("移除「\(workspace.name)」？", isPresented: Binding(get: { removing?.id == workspace.id }, set: { if !$0 { removing = nil } }), titleVisibility: .visible) {
                Button("移除项目", role: .destructive) {
                    let id = workspace.id
                    removing = nil
                    Task { await model.removeProject(id) }
                }
            } message: {
                Text("会话记录一起删除，文件夹保留")
            }
    }
}

extension View {
    func projectEditing(renaming: Binding<Workspace?>) -> some View {
        modifier(ProjectEditing(renaming: renaming))
    }

    func projectRemoval(_ workspace: Workspace, removing: Binding<Workspace?>) -> some View {
        modifier(ProjectRemoval(workspace: workspace, removing: removing))
    }
}
