import AlcoveKit
import PDFKit
import SwiftUI

/// Each screen loads from the currently paired connection. Mutations stay on
/// the screen with the user's input intact if the desktop refuses them.
struct DesktopContent<Value, Content: View>: View {
    @Environment(AppModel.self) private var model
    let load: (RemoteSession) async throws -> Value
    @ViewBuilder var content: (Value) -> Content
    @State private var value: Value?
    @State private var failure: String?

    var body: some View {
        Group {
            if let value { content(value) }
            else if let failure {
                ContentUnavailableView {
                    Label("读取失败", systemImage: "exclamationmark.triangle")
                } description: { Text(failure) } actions: {
                    Button("重试") { Task { await reload() } }
                }
            } else { ProgressView() }
        }
        .task { await reload() }
        .refreshable { await reload() }
        .tint(Pc.accent)
    }

    private func reload() async {
        failure = nil
        do {
            let response = try await load(model.live())
            if !Task.isCancelled { value = response }
        } catch {
            if !Task.isCancelled { failure = error.localizedDescription; value = nil }
        }
    }
}

struct ProjectTools: View {
    @Environment(AppModel.self) private var model
    @Environment(Navigator.self) private var nav
    let workspace: String
    @State private var launching = false

    var body: some View {
        let owner = model.workspace(workspace)?.owner ?? ""
        if model.active?.isDemo == false && (owner.isEmpty || owner == "personal") {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 10) {
                    NavigationLink { ProjectFiles(workspace: workspace, folder: "") } label: {
                        Label("文件", systemImage: "folder")
                    }
                    NavigationLink { GitPanel(workspace: workspace) } label: {
                        Label("Git", systemImage: "point.3.connected.trianglepath.dotted")
                    }
                    NavigationLink { PullRequests(workspace: workspace) } label: {
                        Label("PR", systemImage: "arrow.triangle.merge")
                    }
                    if !model.readOnly {
                        Button {
                            launching = true
                            let host = model.activeID
                            Task {
                                defer { launching = false }
                                do {
                                    let sid = try await model.live().startShell(workspace)
                                    await model.refresh()
                                    if host == model.activeID { nav.open(workspace, sid) }
                                } catch { model.report(error) }
                            }
                        } label: { Label("新开终端", systemImage: "terminal") }
                        .disabled(launching)
                    }
                }
                .font(.subheadline.weight(.medium))
                .buttonStyle(.bordered)
                .tint(Pc.accent)
            }
            .disabled(!model.online)
            .padding(.vertical, 8)
        }
    }
}

private struct ProjectFiles: View {
    let workspace, folder: String
    @State private var query = ""
    @State private var search = ""

    var body: some View {
        DesktopContent { session in
            try await session.projectFiles(workspace, path: folder, query: search)
        } content: { result in
            List {
                if result.truncated { Text("只显示部分结果，请缩小搜索范围").foregroundStyle(Pc.ink3) }
                if result.entries.isEmpty { Text("没有文件") }
                ForEach(result.entries.sorted { $0.directory && !$1.directory }) { file in
                    row(file)
                }
            }
        }
        .id(search)
        .searchable(text: $query, prompt: "搜索文件名和内容")
        .task(id: query) {
            do { try await Task.sleep(for: .milliseconds(350)) } catch { return }
            search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        .navigationTitle(folder.isEmpty ? String(localized: "文件") : (folder as NSString).lastPathComponent)
    }

    private func row(_ file: ProjectFile) -> some View {
        NavigationLink {
            if file.directory {
                AnyView(ProjectFiles(workspace: workspace, folder: file.path))
            } else {
                ProjectPreview(workspace: workspace, file: file)
            }
        } label: {
            Label {
                VStack(alignment: .leading) {
                    Text(search.isEmpty ? (file.path as NSString).lastPathComponent : file.path)
                    if let line = file.line { Text("第 \(line) 行").font(.caption).foregroundStyle(Pc.ink3) }
                    else if !file.directory { Text(ByteCountFormatter.string(fromByteCount: Int64(file.size), countStyle: .file)).font(.caption).foregroundStyle(Pc.ink3) }
                }
            } icon: { Image(systemName: file.directory ? "folder" : "doc").accessibilityLabel(file.directory ? "文件夹" : "文件") }
        }
    }
}

private struct ProjectPreview: View {
    let workspace: String
    let file: ProjectFile

    var body: some View {
        DesktopContent { try await $0.preview(workspace, path: file.path) } content: { preview in
            if let text = preview.text {
                SourceEditor(workspace: workspace, path: file.path, initial: text, revision: preview.revision)
            } else if let data = preview.data, preview.mime == "application/pdf" {
                PortableDocument(data: data)
            } else if let data = preview.data, let image = UIImage(data: data) {
                ScrollView([.horizontal, .vertical]) { Image(uiImage: image) }
                    .overlay { PreviewMosaic() }
            } else { ContentUnavailableView("无法预览", systemImage: "doc") }
        }
        .navigationTitle((file.path as NSString).lastPathComponent)
        .navigationBarTitleDisplayMode(.inline)
    }
}

private struct PortableDocument: UIViewRepresentable {
    let data: Data
    func makeUIView(context: Context) -> PDFView {
        let view = PDFView()
        view.document = PDFDocument(data: data)
        view.autoScales = true
        return view
    }
    func updateUIView(_ view: PDFView, context: Context) {
        if view.document == nil { view.document = PDFDocument(data: data) }
    }
}

private struct SourceEditor: View {
    @Environment(AppModel.self) private var model
    let workspace, path: String
    @State var initial: String
    @State var revision: String
    @State private var editing = false
    @State private var text = ""
    @State private var saving = false
    @State private var discard = false

    var body: some View {
        Group {
            if editing {
                TextEditor(text: $text)
                    .autocorrectionDisabled().textInputAutocapitalization(.never)
                    .disabled(saving)
            } else {
                ScrollView([.horizontal, .vertical]) {
                    Text(verbatim: initial).textSelection(.enabled).padding()
                }
            }
        }
        .font(.system(.body, design: .monospaced))
        .navigationBarBackButtonHidden(editing)
        .toolbar {
            if editing {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { if text != initial { discard = true } else { editing = false } }.disabled(saving)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("保存") {
                        saving = true
                        Task {
                            defer { saving = false }
                            do {
                                revision = try await model.live().saveFile(workspace, path: path, revision: revision, text: text)
                                initial = text
                                editing = false
                            } catch { model.report(error) }
                        }
                    }.disabled(saving || model.readOnly || !model.online || text == initial)
                }
            } else if !model.readOnly {
                ToolbarItem(placement: .primaryAction) { Button("编辑") { text = initial; editing = true } }
            }
        }
        .confirmationDialog("放弃未保存的修改？", isPresented: $discard, titleVisibility: .visible) {
            Button("放弃修改", role: .destructive) { editing = false }
        }
    }
}

private struct GitPanel: View {
    @Environment(AppModel.self) private var model
    let workspace: String
    @State private var refresh = 0
    @State private var message = ""
    @State private var busy = false
    @State private var push = false
    @State private var result = ""

    var body: some View {
        DesktopContent { try await $0.gitStatus(workspace) } content: { status in
            List {
                Section {
                    LabeledContent("当前分支", value: status.branch)
                    if !result.isEmpty { Text(result).foregroundStyle(Pc.done) }
                    if !model.readOnly {
                        Button("推送到 origin") { push = true }
                            .disabled(status.branch.isEmpty)
                            .confirmationDialog("确认推送到 origin/\(status.branch)？", isPresented: $push, titleVisibility: .visible) {
                                Button("推送") { run("已推送") { try await $0.push(workspace, confirmedBranch: status.branch) } }
                            }
                    }
                }
                let unstaged = status.files.filter(\.unstaged)
                Section("未暂存") {
                    ForEach(unstaged) { file in
                        HStack {
                            Text(file.path)
                            Spacer()
                            if !model.readOnly {
                                Button("暂存") { stage([file.path]) }.buttonStyle(.borderless)
                            }
                        }
                    }
                    if !unstaged.isEmpty && !model.readOnly { Button("全部暂存") { stage(unstaged.map(\.path)) }.disabled(unstaged.count > 500) }
                }
                Section("已暂存") {
                    ForEach(status.files.filter(\.staged)) { file in Text(file.path) }
                    if !model.readOnly {
                        TextField("提交说明", text: $message, axis: .vertical)
                        Button("提交已暂存的改动") {
                            run("已提交") { session in
                                try await session.commit(workspace, message: message, reviewed: status)
                                message = ""
                            }
                        }.disabled(message.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !status.files.contains(where: \.staged))
                    }
                }
            }
            .disabled(busy || !model.online)
        }
        .id(refresh)
        .overlay { if busy { ProgressView() } }
        .navigationTitle("Git")
    }

    private func stage(_ paths: [String]) {
        run("已暂存") { try await $0.stage(workspace, paths: paths) }
    }

    private func run(_ label: String.LocalizationValue, action: @escaping (RemoteSession) async throws -> Void) {
        busy = true
        result = ""
        Task {
            defer { busy = false }
            do {
                try await action(model.live())
                result = String(localized: label)
                refresh += 1
            } catch { model.report(error) }
        }
    }
}

private struct PullRequests: View {
    @Environment(AppModel.self) private var model
    let workspace: String
    @State private var refresh = 0
    @State private var selected: PullRequest?
    @State private var strategy = "merge"
    @State private var merging = false

    var body: some View {
        DesktopContent { try await $0.pullRequests(workspace) } content: { prs in
            List {
                if prs.isEmpty { Text("没有打开的 PR") }
                ForEach(prs) { pr in
                    DisclosureGroup {
                        Text(verbatim: pr.body).textSelection(.enabled)
                        Text([pr.reviewDecision, pr.mergeable].compactMap { $0 }.joined(separator: " · ")).font(.caption)
                        if let url = URL(string: pr.url), url.scheme == "https" { Link("在浏览器中查看", destination: url) }
                        if !model.readOnly && !pr.isDraft {
                            Picker("合并方式", selection: $strategy) {
                                Text("合并提交").tag("merge")
                                Text("压缩合并").tag("squash")
                                Text("变基合并").tag("rebase")
                            }
                            Button("合并 PR…") { selected = pr }.disabled(pr.mergeable == "CONFLICTING")
                        }
                    } label: {
                        VStack(alignment: .leading, spacing: 5) {
                            Text("#\(pr.number) \(pr.title)")
                            Text("\(pr.headRefName) → \(pr.baseRefName)").font(.caption).foregroundStyle(Pc.ink3)
                            if pr.isDraft { Text("草稿").font(.caption) }
                        }
                    }
                }
            }
            .disabled(merging || !model.online)
        }
        .id(refresh)
        .navigationTitle("Pull Requests")
        .overlay { if merging { ProgressView() } }
        .alert("确认合并 PR？", isPresented: Binding(get: { selected != nil }, set: { if !$0 { selected = nil } }), presenting: selected) { pr in
            Button("合并", role: .destructive) {
                merging = true
                Task {
                    defer { merging = false }
                    do {
                        try await model.live().merge(workspace, confirmedPR: pr, strategy: strategy)
                        refresh += 1
                    } catch { model.report(error) }
                }
            }
            Button("取消", role: .cancel) {}
        } message: { pr in
            Text("#\(pr.number) \(pr.title)\n\(pr.headRefName) → \(pr.baseRefName)\n\(strategy) · \(pr.headRefOid.prefix(8))")
        }
    }
}
