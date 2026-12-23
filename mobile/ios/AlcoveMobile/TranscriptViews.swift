import AlcoveKit
import SwiftUI
import ThinkingOrbsKit

/// A conversation drawn as on the desktop: the user's words in a 笺 bubble,
/// each agent turn under one header, consecutive tool steps in one block.
enum ConversationItem: Identifiable {
    case header(Int)
    case row(TranscriptRow)
    case steps([TranscriptRow])

    var id: String {
        switch self {
        case .header(let i): return "h\(i)"
        case .row(let r): return "r\(r.id)"
        case .steps(let rs): return "s\(rs.first?.id ?? 0)"
        }
    }

    /// The last reply of each turn that has ended: before the next message,
    /// and at the end once nothing runs.
    static func turnEnds(_ rows: [TranscriptRow], running: Bool) -> Set<Int> {
        var out = Set<Int>()
        var last: Int?
        for r in rows {
            switch r.kind {
            case .user:
                if let l = last { out.insert(l) }
                last = nil
            case .assistant:
                last = r.id
            default:
                break
            }
        }
        if !running, let l = last { out.insert(l) }
        return out
    }

    static func build(_ rows: [TranscriptRow]) -> [ConversationItem] {
        var out: [ConversationItem] = []
        var steps: [TranscriptRow] = []
        var inTurn = false
        func flush() {
            if !steps.isEmpty { out.append(.steps(steps)) }
            steps = []
        }
        for r in rows {
            switch r.kind {
            case .user:
                flush()
                inTurn = false
                out.append(.row(r))
            case .notice, .compaction, .mode:
                // A mode switch sits inside the turn: what follows stays
                // under its header.
                flush()
                out.append(.row(r))
            case .assistant, .reasoning, .tool:
                if !inTurn {
                    flush()
                    out.append(.header(r.id))
                    inTurn = true
                }
                if r.kind == .tool, r.agent.isEmpty {
                    steps.append(r)
                } else {
                    flush()
                    out.append(.row(r))
                }
            }
        }
        flush()
        return out
    }
}

struct ConversationItemView: View {
    var item: ConversationItem
    var agent: String
    var phase: IndexMark.Phase
    /// What the turn waits on you for, beside its header while it waits.
    var waitText = String(localized: "等你确认")
    /// The reply that closes a finished turn carries its actions.
    var actions = false

    var body: some View {
        switch item {
        case .header:
            AgentHeader(name: agent, phase: phase, waitText: waitText)
        case .steps(let rows):
            StepsBlock(rows: rows)
        case .row(let row):
            switch row.kind {
            case .user:
                UserBubble(text: row.text)
            case .assistant:
                VStack(alignment: .leading, spacing: 10) {
                    AssistantText(text: row.text, streaming: row.streaming)
                    if actions, !row.streaming { ReplyActions(text: row.text) }
                }
            case .reasoning:
                ReasoningRow(row: row)
            case .tool:
                SubagentRow(row: row)
            case .notice:
                Text(row.text)
                    .font(.footnote)
                    .foregroundStyle(Pc.ink3)
                    .frame(maxWidth: .infinity)
                    .multilineTextAlignment(.center)
            case .mode:
                Label(row.text, systemImage: "arrow.triangle.swap")
                    .font(.footnote)
                    .foregroundStyle(Pc.ink3)
                    .frame(maxWidth: .infinity)
                    .multilineTextAlignment(.center)
                    // One element read as the line: the icon's own name
                    // (交换) says nothing.
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(row.text)
                    .accessibilityIdentifier("mode-switch")
            case .compaction:
                HStack(spacing: 8) {
                    Rectangle().fill(Pc.line).frame(height: 1)
                    Text(row.done ? "上下文已压缩" : "正在压缩上下文…").font(.caption).foregroundStyle(Pc.ink3).fixedSize()
                    Rectangle().fill(Pc.line).frame(height: 1)
                }
            }
        }
    }
}

/// The agent's name at the start of its turn, with its picture as the
/// desktop shows it.
private struct AgentHeader: View {
    @Environment(AppModel.self) private var model
    @Environment(\.chatAgent) private var chatAgent
    var name: String
    var phase: IndexMark.Phase
    var waitText: String

    var body: some View {
        HStack(spacing: 4) {
            AgentAvatar(agent: chatAgent ?? model.contact(for: Permission.indexKind), size: 22)
            Text(name).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
            if phase == .waiting {
                Text(waitText).font(.caption).foregroundStyle(Pc.wait)
            }
        }
        .padding(.top, 4)
        .accessibilityElement(children: .combine)
    }
}

private struct UserBubble: View {
    let text: String
    private let style = ChatStyle()

    init(text: String) { self.text = text }

    var body: some View {
        HStack {
            Spacer(minLength: 48)
            Text(text)
                .font(style.body)
                .foregroundStyle(Pc.ink)
                .lineSpacing(style.bubbleLine)
                .padding(.horizontal, 15)
                .padding(.vertical, 10)
                .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
                .contentShape(.contextMenuPreview, RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
                .contextMenu {
                    Button("复制", systemImage: "doc.on.doc") { UIPasteboard.general.string = text }
                }
        }
    }
}

struct AssistantText: View {
    let text: String
    let streaming: Bool
    private let style = ChatStyle()

    init(text: String, streaming: Bool) { self.text = text; self.streaming = streaming }

    var body: some View {
        let blocks = Markdown.blocks(text)
        VStack(alignment: .leading, spacing: style.spacing.block) {
            ForEach(Array(blocks.enumerated()), id: \.offset) { i, block in
                MarkdownBlockView(block: block, caret: streaming && i == blocks.count - 1)
            }
            if streaming, blocks.isEmpty {
                Text("▍").foregroundStyle(Pc.accent)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct MarkdownBlockView: View {
    let block: Markdown.Block
    let caret: Bool
    private let style = ChatStyle()

    init(block: Markdown.Block, caret: Bool) { self.block = block; self.caret = caret }

    var body: some View {
        switch block {
        case .paragraph(let s):
            prose(s, font: style.body)
        case .heading(let level, let s):
            prose(s, font: style.heading(level))
                .padding(.top, 4)
        case .list(let items):
            VStack(alignment: .leading, spacing: style.listGap) {
                ForEach(Array(items.enumerated()), id: \.offset) { i, item in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(item.marker)
                            .font(item.marker == "•" ? style.body.weight(.bold) : style.body.monospacedDigit())
                            .foregroundStyle(Pc.ink3)
                            .frame(minWidth: 14, alignment: .trailing)
                        prose(item.text, font: style.body, caretHere: caret && i == items.count - 1)
                    }
                    .padding(.leading, CGFloat(item.level) * 18)
                }
            }
        case .quote(let s):
            prose(s, font: style.body, color: Pc.ink2)
                .padding(.leading, 12)
                .overlay(alignment: .leading) { Capsule().fill(Pc.lineStrong).frame(width: 3) }
        case .code(let lang, let s, let closed):
            if ["ui", "intelligent-ui"].contains(lang), (closed || caret), s.utf8.count <= 64 * 1024 {
                IntelligentUIReply(code: s, streaming: !closed)
            } else if closed, ["chart", "mermaid", "html"].contains(lang) {
                ReplyVisual(language: lang, code: s)
            } else {
                CodeBlock(lang: lang, text: s)
            }
            if caret { Text("▍").foregroundStyle(Pc.accent) }
        case .table(let table):
            ScrollView(.horizontal) {
                Grid(alignment: .topLeading, horizontalSpacing: 1, verticalSpacing: 1) {
                    ForEach(Array(table.rows.enumerated()), id: \.offset) { row, fields in
                        GridRow {
                            ForEach(Array(fields.enumerated()), id: \.offset) { col, cell in
                                Text(Markdown.inline(cell))
                                    .font(row == 0 ? .subheadline.bold() : .subheadline)
                                    .foregroundStyle(Pc.ink)
                                    .textSelection(.enabled)
                                    .frame(width: col == 0 ? 96 : 170, alignment: .leading)
                                    .fixedSize(horizontal: false, vertical: true)
                                    .padding(10)
                                    .frame(maxHeight: .infinity, alignment: .topLeading)
                                    .background(row == 0 ? Pc.well : Pc.paper)
                            }
                        }
                    }
                }
                .padding(1)
                .background(Pc.line)
                .clipShape(RoundedRectangle(cornerRadius: 8))
                .padding(.bottom, 5)
            }
            .accessibilityIdentifier("markdown-table")
        case .rule:
            Rectangle().fill(Pc.line).frame(height: 1).padding(.vertical, 4)
        }
    }

    private func prose(_ s: String, font: Font, color: Color = Pc.ink, caretHere: Bool? = nil) -> some View {
        let showCaret = caretHere ?? caret
        return Text("\(Text(Markdown.inline(s)))\(showCaret ? Text(" ▍").foregroundStyle(Pc.accent) : Text(""))")
            .font(font)
            .foregroundStyle(color)
            .lineSpacing(style.spacing.line)
            .textSelection(.enabled)
            .fixedSize(horizontal: false, vertical: true)
    }
}

/// Fenced code: its language, a copy button, and the code on 笺.
struct CodeBlock: View {
    var lang: String
    var text: String
    @State private var copied = false
    @AppStorage(PhoneSetting.chatCodeSize) private var size = ChatText.defaultCodeSize

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(lang.isEmpty ? String(localized: "代码") : lang).font(.caption.monospaced()).foregroundStyle(Pc.ink3)
                Spacer()
                Button {
                    UIPasteboard.general.string = text
                    copied = true
                    Task { try? await Task.sleep(for: .seconds(1.5)); copied = false }
                } label: {
                    Label(copied ? "已复制" : "复制", systemImage: copied ? "checkmark" : "doc.on.doc")
                        .font(.caption.weight(.medium))
                        .foregroundStyle(Pc.ink2)
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 12)
            .frame(height: 34)
            Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale)
            ScrollView(.horizontal, showsIndicators: false) {
                Text(text)
                    .font(.system(size: size, design: .monospaced))
                    .foregroundStyle(Pc.ink)
                    .lineSpacing(3)
                    .textSelection(.enabled)
                    .padding(12)
            }
        }
        .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous).strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale))
    }
}

/// Under a finished reply: copy it.
private struct ReplyActions: View {
    var text: String
    @State private var copied = false

    var body: some View {
        HStack(spacing: 4) {
            Button {
                UIPasteboard.general.string = text
                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                copied = true
                Task { try? await Task.sleep(for: .seconds(1.5)); copied = false }
            } label: {
                Image(systemName: copied ? "checkmark" : "doc.on.doc")
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(copied ? Pc.done : Pc.ink3)
                    .frame(width: 32, height: 28)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(copied ? "已复制" : "复制回复")
        }
        .padding(.leading, -8)
    }
}

private struct ReasoningRow: View {
    var row: TranscriptRow
    @State private var open = false

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Button {
                withAnimation(.easeOut(duration: 0.2)) { open.toggle() }
            } label: {
                HStack(spacing: 5) {
                    Text(row.streaming ? "正在思考" : "思考过程").font(.footnote)
                    Image(systemName: "chevron.right")
                        .font(.caption2.weight(.semibold))
                        .rotationEffect(.degrees(open ? 90 : 0))
                }
                .foregroundStyle(Pc.ink3)
            }
            .buttonStyle(.plain)
            if open {
                Text(row.text)
                    .font(.footnote)
                    .foregroundStyle(Pc.ink2)
                    .textSelection(.enabled)
                    .padding(.leading, 10)
                    .overlay(alignment: .leading) { Rectangle().fill(Pc.line).frame(width: 2) }
            }
        }
    }
}

/// Consecutive tool calls: one 笺 block, a timeline of steps (state or
/// icon, verb, the object in mono); a step opens to its arguments and
/// output. Long finished runs fold to one line.
private struct StepsBlock: View {
    var rows: [TranscriptRow]
    @State private var expanded = false

    var body: some View {
        let busy = rows.contains { $0.busy }
        let folds = rows.count > 3 && !busy
        VStack(alignment: .leading, spacing: 0) {
            if folds, !expanded {
                Button {
                    withAnimation(.snappy(duration: 0.25)) { expanded = true }
                } label: {
                    HStack(spacing: 10) {
                        HStack(spacing: -6) {
                            ForEach(Array(Set(rows.map { ToolVerb.of($0.toolName).icon })).sorted().prefix(3), id: \.self) { icon in
                                Image(systemName: icon)
                                    .font(.system(size: 10, weight: .medium))
                                    .foregroundStyle(Pc.ink2)
                                    .frame(width: 24, height: 24)
                                    .background(Pc.paper, in: Circle())
                                    .overlay(Circle().strokeBorder(Pc.well, lineWidth: 2))
                            }
                        }
                        VStack(alignment: .leading, spacing: 1) {
                            Text("做了 \(rows.count) 步").font(.footnote.weight(.medium)).foregroundStyle(Pc.ink)
                            Text(summary).font(.caption).foregroundStyle(Pc.ink3).lineLimit(1)
                        }
                        Spacer(minLength: 0)
                        if rows.contains(where: { $0.isError }) { StatusChip(text: "有失败", tone: .failed) }
                        Image(systemName: "chevron.down").font(.caption2.weight(.semibold)).foregroundStyle(Pc.ink3)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            } else {
                ForEach(Array(rows.enumerated()), id: \.element.id) { i, r in
                    StepRow(row: r, first: i == 0, last: i == rows.count - 1)
                }
                if folds {
                    Button {
                        withAnimation(.snappy(duration: 0.25)) { expanded = false }
                    } label: {
                        Text("收起").font(.caption.weight(.medium)).foregroundStyle(Pc.ink3)
                            .frame(maxWidth: .infinity).frame(height: 30)
                    }
                    .buttonStyle(.plain)
                }
            }
        }
        .padding(.vertical, 4)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
    }

    /// "运行命令 ×3 · 读取文件 ×2"
    private var summary: String {
        var order: [String] = []
        var n: [String: Int] = [:]
        for r in rows {
            let v = ToolVerb.of(r.toolName).verb
            if n[v] == nil { order.append(v) }
            n[v, default: 0] += 1
        }
        return order.map { n[$0]! > 1 ? "\($0) ×\(n[$0]!)" : $0 }.joined(separator: " · ")
    }
}

private struct StepRow: View {
    var row: TranscriptRow
    var first: Bool
    var last: Bool
    @State private var open = false

    var body: some View {
        let v = ToolVerb.of(row.toolName)
        HStack(alignment: .top, spacing: 10) {
            Group {
                if row.busy {
                    ThinkingOrb(state: .running(row), size: .px20).accessibilityHidden(true)
                } else if row.isError {
                    Image(systemName: "xmark").font(.system(size: 10, weight: .bold)).foregroundStyle(Pc.danger)
                } else {
                    Image(systemName: v.icon).font(.system(size: 10, weight: .medium)).foregroundStyle(Pc.ink2)
                }
            }
            .frame(width: 24, height: 24)
            .background(Pc.paper, in: Circle())
            VStack(alignment: .leading, spacing: 8) {
                Button {
                    withAnimation(.easeOut(duration: 0.2)) { open.toggle() }
                } label: {
                    HStack(spacing: 8) {
                        Text(v.verb).font(.footnote).foregroundStyle(Pc.ink2).fixedSize()
                        Text(ToolArgs.summary(row.args, tool: row.toolName))
                            .font(.pcMonoSmall)
                            .foregroundStyle(Pc.ink)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        Spacer(minLength: 0)
                        Image(systemName: "chevron.right")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(Pc.ink3)
                            .rotationEffect(.degrees(open ? 90 : 0))
                    }
                    .frame(minHeight: 24)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                if open {
                    if !row.args.isEmpty { TermBlock(title: String(localized: "参数"), text: ToolArgs.pretty(row.args)) }
                    let out = row.result.isEmpty ? row.output : row.result
                    if !out.isEmpty { TermBlock(title: row.isError ? String(localized: "错误") : String(localized: "结果"), text: out) }
                } else if row.isError, !row.result.isEmpty {
                    Text(row.result)
                        .font(.footnote)
                        .foregroundStyle(Pc.danger)
                        .lineLimit(3)
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 5)
        .background(alignment: .topLeading) {
            // The thread between steps, through each step's icon.
            VStack(spacing: 0) {
                Rectangle().fill(first ? Color.clear : Pc.lineStrong).frame(width: 1, height: 17)
                Rectangle().fill(last ? Color.clear : Pc.lineStrong).frame(width: 1)
            }
            .padding(.leading, 12 + 11.5)
        }
    }
}

private struct SubagentRow: View {
    var row: TranscriptRow

    var body: some View {
        let tone: Tone = row.busy ? .running : row.agentStatus == "stopped" ? .stopped : (row.isError || ["failed", "error"].contains(row.agentStatus)) ? .failed : .done
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                StatusMark(tone: tone)
                Text("子代理").font(.footnote).foregroundStyle(Pc.ink2)
                Text(row.agent).font(.subheadline.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                Spacer(minLength: 0)
                if row.agentSteps > 0 {
                    Text("\(row.agentSteps) 步").font(.caption.monospacedDigit()).foregroundStyle(Pc.ink3)
                }
            }
            if row.agentStatus == "running", !row.agentTool.isEmpty {
                Text("\(ToolVerb.of(row.agentTool).verb) \(row.agentTool)").font(.pcMonoSmall).foregroundStyle(Pc.ink3).lineLimit(1)
            }
            if !row.agentResult.isEmpty {
                Text(row.agentResult).font(.footnote).foregroundStyle(Pc.ink2).lineLimit(6).textSelection(.enabled)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
    }
}

/// Command output on the terminal colour.
private struct TermBlock: View {
    var title: String
    var text: String

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.caption2).foregroundStyle(Pc.termInk.opacity(0.6))
            ScrollView(.horizontal, showsIndicators: false) {
                Text(text.count > 6000 ? "…" + text.suffix(6000) : text)
                    .font(.pcMonoSmall)
                    .foregroundStyle(Pc.termInk)
                    .textSelection(.enabled)
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Pc.term, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
    }
}

enum ToolArgs {
    private static let keys = ["command", "cmd", "file_path", "path", "pattern", "query", "url", "description", "prompt"]

    /// The one argument worth a glance: the command, the path, the query;
    /// for a plan handed in, its first line without the heading marks (none
    /// while it is still being written: the card shows it once it is in).
    static func summary(_ args: String, tool: String = "") -> String {
        if tool.lowercased() == "exit_plan_mode" {
            let plan = object(args)?["plan"] as? String ?? ""
            for line in plan.components(separatedBy: .newlines) {
                let l = line.trimmingCharacters(in: .whitespaces).drop { $0 == "#" }.trimmingCharacters(in: .whitespaces)
                if !l.isEmpty { return l }
            }
            return ""
        }
        guard let o = object(args) else { return firstLine(args) }
        for k in keys {
            if let v = o[k] as? String, !v.isEmpty { return firstLine(v) }
            if let v = o[k] as? [String], !v.isEmpty { return v.joined(separator: " ") }
        }
        return firstLine(args)
    }

    static func pretty(_ args: String) -> String {
        guard let o = object(args) else { return args }
        if o.count == 1, let v = o.values.first as? String { return v }
        guard let d = try? JSONSerialization.data(withJSONObject: o, options: [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]) else { return args }
        return String(decoding: d, as: UTF8.self)
    }

    private static func object(_ s: String) -> [String: Any]? {
        guard let d = s.data(using: .utf8) else { return nil }
        return (try? JSONSerialization.jsonObject(with: d)) as? [String: Any]
    }

    private static func firstLine(_ s: String) -> String {
        let t = s.trimmingCharacters(in: .whitespacesAndNewlines)
        return t.split(separator: "\n", maxSplits: 1).first.map(String.init) ?? t
    }
}

/// Enough Markdown for replies: headings, lists, quotes, rules and fenced
/// code as blocks; bold, italics, links and code inline.
enum Markdown {
    struct Item: Equatable {
        var marker: String
        var level: Int
        var text: String
    }

    enum Block: Equatable {
        case paragraph(String)
        case heading(Int, String)
        case list([Item])
        case quote(String)
        case code(String, String, closed: Bool)
        case table(MarkdownTable)
        case rule
    }

    static func blocks(_ s: String) -> [Block] {
        var out: [Block] = []
        var para: [String] = []
        var quote: [String] = []
        var items: [Item] = []
        var code: [Substring]?
        var lang = ""

        func flush() {
            if !para.isEmpty { out.append(.paragraph(para.joined(separator: "\n"))); para = [] }
            if !quote.isEmpty { out.append(.quote(quote.joined(separator: "\n"))); quote = [] }
            if !items.isEmpty { out.append(.list(items)); items = [] }
        }

        let lines = s.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
        var index = 0
        while index < lines.count {
            let line = lines[index]
            index += 1
            let t = line.trimmingCharacters(in: .whitespaces)
            if var c = code {
                if t.hasPrefix("```") {
                    out.append(.code(lang, c.joined(separator: "\n"), closed: true))
                    code = nil
                } else {
                    c.append(line)
                    code = c
                }
                continue
            }
            if t.hasPrefix("```") {
                flush()
                lang = String(t.dropFirst(3)).trimmingCharacters(in: .whitespaces)
                code = []
                continue
            }
            if t.isEmpty { flush(); continue }
            if let table = MarkdownTable(lines: lines, start: index - 1) {
                flush()
                out.append(.table(table))
                index += table.rows.count // divider and data after the header
                continue
            }
            if t == "---" || t == "***" || t == "___" { flush(); out.append(.rule); continue }
            let indent = line.prefix { $0 == " " || $0 == "\t" }.count
            if let h = heading(t) { flush(); out.append(.heading(h.0, h.1)); continue }
            if t.hasPrefix("> ") || t == ">" {
                if !para.isEmpty || !items.isEmpty { let q = quote; quote = []; flush(); quote = q }
                quote.append(String(t.dropFirst(t == ">" ? 1 : 2)))
                continue
            }
            if let item = listItem(t, level: min(indent / 2, 3)) {
                if !para.isEmpty || !quote.isEmpty { let keep = items; items = []; flush(); items = keep }
                items.append(item)
                continue
            }
            if !items.isEmpty, indent >= 2 {
                // A wrapped line of the item above.
                items[items.count - 1].text += "\n" + t
                continue
            }
            if !items.isEmpty || !quote.isEmpty { flush() }
            para.append(String(line))
        }
        if let c = code { out.append(.code(lang, c.joined(separator: "\n"), closed: false)) }
        flush()
        return out
    }

    private static func heading(_ t: String) -> (Int, String)? {
        let hashes = t.prefix { $0 == "#" }.count
        guard (1...6).contains(hashes), t.dropFirst(hashes).first == " " else { return nil }
        return (hashes, String(t.dropFirst(hashes + 1)))
    }

    private static func listItem(_ t: String, level: Int) -> Item? {
        for m in ["- ", "* ", "+ "] where t.hasPrefix(m) {
            return Item(marker: "•", level: level, text: String(t.dropFirst(2)))
        }
        let digits = t.prefix { $0.isNumber }
        if !digits.isEmpty, digits.count <= 3 {
            let rest = t.dropFirst(digits.count)
            if rest.hasPrefix(". ") || rest.hasPrefix(") ") {
                return Item(marker: digits + ".", level: level, text: String(rest.dropFirst(2)))
            }
        }
        return nil
    }

    static func inline(_ s: String) -> AttributedString {
        let opts = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        var a = (try? AttributedString(markdown: s, options: opts)) ?? AttributedString(s)
        for run in a.runs {
            if run.inlinePresentationIntent?.contains(.code) == true {
                a[run.range].font = .system(.callout, design: .monospaced)
                a[run.range].backgroundColor = Pc.btn
            }
            if run.link != nil {
                a[run.range].foregroundColor = Pc.accent
            }
        }
        return a
    }
}
