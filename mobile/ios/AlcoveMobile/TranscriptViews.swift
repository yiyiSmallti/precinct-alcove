import AlcoveKit
import SwiftUI

/// A conversation drawn as on the desktop: the user's words in a 笺 bubble,
/// each agent turn under one header, consecutive tool steps in one block.
enum ConversationItem: Identifiable, Equatable {
    case header(Int)
    case row(TranscriptRow)
    case steps([TranscriptRow])

    enum Key: Hashable { case header(Int), row(Int), steps(Int) }

    var id: Key {
        switch self {
        case .header(let i): return .header(i)
        case .row(let r): return .row(r.id)
        case .steps(let rs): return .steps(rs.first?.id ?? 0)
        }
    }

    func holds(_ row: Int) -> Bool {
        switch self {
        case .header: return false
        case .row(let r): return r.id == row
        case .steps(let rs): return rs.contains { $0.id == row }
        }
    }

    /// The last reply of each turn that has ended: before the next message,
    /// and at the end once nothing runs.
    static func turnEnds(_ rows: ArraySlice<TranscriptRow>, running: Bool) -> Set<Int> {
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

    static func build(_ rows: ArraySlice<TranscriptRow>) -> [ConversationItem] {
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

/// What the page draws from the rows, kept between redraws: a chunk of the
/// reply being written changes its one item, any other change the turn it
/// is in and those after it.
@MainActor final class ConversationOutline {
    private(set) var items: [ConversationItem] = []
    /// The replies that close a turn (ConversationItem.turnEnds).
    private(set) var ends = Set<Int>()
    private(set) var lastHeader: ConversationItem.Key?
    private(set) var activity = TurnActivity(rows: [])
    /// The last call still running.
    private(set) var busy: TranscriptRow?
    private var rows: [TranscriptRow] = []
    private var running = false
    /// Where each of the user's messages is among the rows and the items.
    private var turns: [(row: Int, item: Int)] = []

    func update(_ new: [TranscriptRow], running now: Bool) {
        var same = 0
        while same < rows.count, same < new.count, rows[same] == new[same] { same += 1 }
        if same == rows.count, same == new.count, now == running { return }
        if now == running, same == new.count - 1, new.count == rows.count, let row = new.last, let old = rows.last,
           row.id == old.id, row.kind == old.kind, row.agent.isEmpty == old.agent.isEmpty, let item = items.popLast() {
            if case .steps(var steps) = item {
                steps[steps.count - 1] = row
                items.append(.steps(steps))
            } else {
                items.append(.row(row))
            }
            rows = new
            if row.kind == .tool { count() }
            return
        }
        // Whole turns: one that starts before the change stands as it is.
        turns.removeAll { $0.row >= same }
        let from = turns.popLast() ?? (0, 0)
        for r in rows[from.row...] { ends.remove(r.id) }
        items.removeSubrange(from.item...)
        rows = new
        running = now
        let tail = new[from.row...]
        for item in ConversationItem.build(tail) {
            if case .row(let r) = item, r.kind == .user { turns.append((0, items.count)) }
            items.append(item)
        }
        var turn = turns.count
        for i in tail.indices.reversed() where new[i].kind == .user {
            turn -= 1
            turns[turn].row = i
        }
        ends.formUnion(ConversationItem.turnEnds(tail, running: now))
        lastHeader = items.last { if case .header = $0 { return true } else { return false } }?.id
        count()
    }

    private func count() {
        activity = TurnActivity(rows: rows)
        busy = rows.last { $0.busy }
    }
}

struct ConversationItemView: View, Equatable {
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
    /// What was read of a reply while it was being written.
    @State private var reader = MarkdownReader()

    init(text: String, streaming: Bool) { self.text = text; self.streaming = streaming }

    var body: some View {
        let blocks = streaming || reader.began ? reader.blocks(text) : Markdown.kept(text)
        VStack(alignment: .leading, spacing: style.spacing.block) {
            ForEach(blocks.indices, id: \.self) { i in
                MarkdownBlockView(block: blocks[i], caret: streaming && i == blocks.count - 1).equatable()
            }
            if streaming, blocks.isEmpty {
                Text("▍").foregroundStyle(Pc.accent)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// Running text of a reply, with the caret after it while it is written.
private struct Prose: View, Equatable {
    let text: String
    let font: Font
    let color: Color
    let caret: Bool
    private let style = ChatStyle()

    init(_ text: String, font: Font, color: Color = Pc.ink, caret: Bool) {
        self.text = text; self.font = font; self.color = color; self.caret = caret
    }

    nonisolated static func == (a: Prose, b: Prose) -> Bool {
        a.text == b.text && a.font == b.font && a.color == b.color && a.caret == b.caret
    }

    var body: some View {
        // Text still being written is different each time; not worth keeping.
        Text("\(Text(caret ? Markdown.inline(text) : Markdown.keptInline(text)))\(caret ? Text(" ▍").foregroundStyle(Pc.accent) : Text(""))")
            .font(font)
            .foregroundStyle(color)
            .lineSpacing(style.spacing.line)
            .textSelection(.enabled)
            .fixedSize(horizontal: false, vertical: true)
    }
}

/// The first rows of a table, and more of them at each tap: a grid lays
/// out all it has at once.
private struct TableBlock: View {
    let table: MarkdownTable
    @State private var shown = 30
    @ScaledMetric(relativeTo: .subheadline) private var scale = 1.0

    var body: some View {
        let rest = table.rows.count - shown
        VStack(alignment: .leading, spacing: 6) {
            ScrollView(.horizontal) {
                Grid(alignment: .topLeading, horizontalSpacing: 1, verticalSpacing: 1) {
                    ForEach(0..<min(shown, table.rows.count), id: \.self) { row in
                        GridRow {
                            ForEach(table.rows[row].indices, id: \.self) { col in
                                Text(Markdown.keptInline(table.rows[row][col]))
                                    .font(row == 0 ? .subheadline.bold() : .subheadline)
                                    .foregroundStyle(Pc.ink)
                                    .textSelection(.enabled)
                                    .frame(width: (col == 0 ? 96 : 170) * min(scale, 1.6), alignment: .leading)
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
            if rest > 0 {
                Button("显示更多行（还有 \(rest) 行）") { shown += 100 }
                    .font(.footnote.weight(.medium)).foregroundStyle(Pc.accent)
                    .frame(minHeight: 36).contentShape(Rectangle())
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("table-more")
            }
        }
    }
}

private struct MarkdownBlockView: View, Equatable {
    let block: Markdown.Block
    let caret: Bool
    private let style = ChatStyle()

    init(block: Markdown.Block, caret: Bool) { self.block = block; self.caret = caret }

    nonisolated static func == (a: MarkdownBlockView, b: MarkdownBlockView) -> Bool {
        a.caret == b.caret && a.block == b.block
    }

    var body: some View {
        switch block {
        case .paragraph(let s):
            Prose(s, font: style.body, caret: caret).equatable()
        case .heading(let level, let s):
            Prose(s, font: style.heading(level), caret: caret).equatable()
                .padding(.top, 4)
        case .list(let items):
            VStack(alignment: .leading, spacing: style.listGap) {
                ForEach(items.indices, id: \.self) { i in
                    let item = items[i]
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(item.marker)
                            .font(item.marker == "•" ? style.body.weight(.bold) : style.body.monospacedDigit())
                            .foregroundStyle(Pc.ink3)
                            .frame(minWidth: 14, alignment: .trailing)
                        Prose(item.text, font: style.body, caret: caret && i == items.count - 1).equatable()
                    }
                    .padding(.leading, CGFloat(item.level) * 18)
                }
            }
        case .quote(let s):
            Prose(s, font: style.body, color: Pc.ink2, caret: caret).equatable()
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
            TableBlock(table: table)
        case .rule:
            Rectangle().fill(Pc.line).frame(height: 1).padding(.vertical, 4)
        }
    }
}

/// Fenced code: its language, a copy button, and the code on 笺.
struct CodeBlock: View {
    var lang: String
    var text: String
    @State private var copied = false
    @AppStorage(PhoneSetting.chatCodeSize) private var size = ChatText.defaultCodeSize
    @ScaledMetric(relativeTo: .footnote) private var scale = 1.0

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
            .frame(minHeight: 34)
            Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale)
            ScrollView(.horizontal, showsIndicators: false) {
                Text(text)
                    .font(.system(size: size * scale, design: .monospaced))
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
                    .scaledFont(13, weight: .medium, relativeTo: .footnote)
                    .foregroundStyle(copied ? Pc.done : Pc.ink3)
                    .frame(minWidth: 32, minHeight: 28)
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
                        .accessibilityHidden(true)
                }
                .foregroundStyle(Pc.ink3)
            }
            .buttonStyle(.plain)
            .accessibilityValue(open ? "已展开" : "已收起")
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
                        .accessibilityHidden(true)
                        VStack(alignment: .leading, spacing: 1) {
                            Text("做了 \(rows.count) 步").font(.footnote.weight(.medium)).foregroundStyle(Pc.ink)
                            Text(summary).font(.caption).foregroundStyle(Pc.ink3).lineLimit(1)
                        }
                        Spacer(minLength: 0)
                        if rows.contains(where: { $0.isError }) { StatusChip(text: "有失败", tone: .failed) }
                        Image(systemName: "chevron.down").font(.caption2.weight(.semibold)).foregroundStyle(Pc.ink3).accessibilityHidden(true)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            } else {
                ForEach(Array(rows.enumerated()), id: \.element.id) { i, r in
                    StepRow(row: r, first: i == 0, last: i == rows.count - 1).equatable()
                }
                if folds {
                    Button {
                        withAnimation(.snappy(duration: 0.25)) { expanded = false }
                    } label: {
                        Text("收起").font(.caption.weight(.medium)).foregroundStyle(Pc.ink3)
                            .frame(maxWidth: .infinity).frame(minHeight: 30)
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

private struct StepRow: View, Equatable {
    let row: TranscriptRow
    let first: Bool
    let last: Bool
    @State private var open = false

    init(row: TranscriptRow, first: Bool, last: Bool) { self.row = row; self.first = first; self.last = last }

    nonisolated static func == (a: StepRow, b: StepRow) -> Bool {
        a.row == b.row && a.first == b.first && a.last == b.last
    }

    var body: some View {
        let v = ToolVerb.of(row.toolName)
        HStack(alignment: .top, spacing: 10) {
            Group {
                if row.busy {
                    ActivityOrb(size: 20, state: .running(row))
                } else if row.isError {
                    Image(systemName: "xmark").font(.system(size: 10, weight: .bold)).foregroundStyle(Pc.danger)
                } else {
                    Image(systemName: v.icon).font(.system(size: 10, weight: .medium)).foregroundStyle(Pc.ink2)
                }
            }
            .frame(width: 24, height: 24)
            .background(Pc.paper, in: Circle())
            .accessibilityHidden(true)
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
                            .accessibilityHidden(true)
                    }
                    .frame(minHeight: 24)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityValue(state)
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

    /// What the icon shows.
    private var state: String {
        let done = row.isError ? String(localized: "出错") : String(localized: "已完成")
        return row.busy ? String(localized: "进行中") : open ? done + "，" + String(localized: "已展开") : done
    }
}

private struct SubagentRow: View {
    var row: TranscriptRow

    private func word(_ tone: Tone) -> String {
        switch tone {
        case .running: return String(localized: "进行中")
        case .stopped: return String(localized: "已停止")
        case .failed: return String(localized: "出错")
        default: return String(localized: "已完成")
        }
    }

    var body: some View {
        let tone: Tone = row.busy ? .running : row.agentStatus == "stopped" ? .stopped : (row.isError || ["failed", "error"].contains(row.agentStatus)) ? .failed : .done
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                StatusMark(tone: tone)
                Text("子代理").font(.footnote).foregroundStyle(Pc.ink2)
                Text(row.agent).font(.subheadline.weight(.medium)).foregroundStyle(Pc.ink).lineLimit(1)
                    .accessibilityLabel("\(row.agent)，\(word(tone))")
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
                Text(text.utf8.count > 6000 && text.count > 6000 ? "…" + text.suffix(6000) : text)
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
        // Arguments still being written: not an object yet.
        guard s.utf8.last(where: { $0 > 32 }) == UInt8(ascii: "}"), let d = s.data(using: .utf8) else { return nil }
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
        var state = State()
        state.read(s.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline))
        return state.finished()
    }

    /// Reads lines in order; what it holds between two reads is all a later
    /// line can still change.
    struct State {
        private var out: [Block] = []
        private var para: [String] = []
        private var quote: [String] = []
        private var items: [Item] = []
        private var code: String?
        private var lang = ""

        private mutating func flush() {
            if !para.isEmpty { out.append(.paragraph(para.joined(separator: "\n"))); para = [] }
            if !quote.isEmpty { out.append(.quote(quote.joined(separator: "\n"))); quote = [] }
            if !items.isEmpty { out.append(.list(items)); items = [] }
        }

        func finished() -> [Block] {
            var end = self
            if let c = code { end.out.append(.code(lang, String(c.dropFirst()), closed: false)) }
            end.flush()
            return end.out
        }

        /// Reads lines up to the first that may still turn out otherwise:
        /// only `settled` of them are whole, and a table goes on until a
        /// line that is not its. Returns how many were read.
        @discardableResult
        mutating func read(_ lines: [Substring], settled: Int? = nil) -> Int {
            let end = settled ?? lines.count
            var index = 0
            while index < end {
                let line = lines[index]
                index += 1
                let t = line.trimmingCharacters(in: .whitespaces)
                if code != nil {
                    if t.hasPrefix("```") {
                        out.append(.code(lang, String(code!.dropFirst()), closed: true))
                        code = nil
                    } else {
                        // A line break before each, the first one's dropped above.
                        code! += "\n"
                        code! += line
                    }
                    continue
                }
                if t.hasPrefix("```") {
                    flush()
                    lang = String(t.dropFirst(3)).trimmingCharacters(in: .whitespaces)
                    code = ""
                    continue
                }
                if t.isEmpty { flush(); continue }
                if settled != nil, index >= end, line.contains("|") { return index - 1 }
                if let table = MarkdownTable(lines: lines, start: index - 1) {
                    if settled != nil, index + table.rows.count >= end { return index - 1 }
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
            return index
        }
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

    @MainActor private static var read = Recent<[Block]>(limit: 1 << 20)
    @MainActor private static var parsed = Recent<AttributedString>(limit: 1 << 18)

    /// blocks and inline, kept for the next time a row comes on screen.
    @MainActor static func kept(_ s: String) -> [Block] { read.value(s) { blocks(s) } }
    @MainActor static func keptInline(_ s: String) -> AttributedString { parsed.value(s) { inline(s) } }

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

/// A reply while it is written: only what the new text can still change is
/// read again. The blocks are always those Markdown.blocks gives.
final class MarkdownReader {
    private var text = ""
    private var state = Markdown.State()
    private var blocks: [Markdown.Block] = []
    /// How much of the text, in UTF-8, state has read.
    private var done = 0
    private(set) var began = false

    func blocks(_ new: String) -> [Markdown.Block] {
        if began, new == text { return blocks }
        began = true
        var new = new
        new.makeContiguousUTF8()
        if done > 0, !Self.agree(new, text, done) {
            state = Markdown.State()
            done = 0
        }
        text = new
        let start = new.utf8.index(new.startIndex, offsetBy: done)
        let lines = new[start...].split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
        // The last line is not whole, nor the break before it if a line feed
        // may still join its carriage return.
        let whole = lines.count - (new.utf8.last == 13 ? 2 : 1)
        let read = whole > 0 ? state.read(lines, settled: whole) : 0
        if read > 0 { done += new.utf8.distance(from: start, to: lines[read].startIndex) }
        var rest = state
        rest.read(Array(lines[read...]))
        blocks = rest.finished()
        return blocks
    }

    private static func agree(_ a: String, _ b: String, _ n: Int) -> Bool {
        guard a.utf8.count >= n, b.utf8.count >= n else { return false }
        return a.utf8.withContiguousStorageIfAvailable { x in
            b.utf8.withContiguousStorageIfAvailable { y in memcmp(x.baseAddress!, y.baseAddress!, n) == 0 } ?? false
        } ?? false
    }
}

/// The values made last, by their text, up to about limit bytes of it: when
/// the newer half is full the older one goes.
private struct Recent<Value> {
    let limit: Int
    private var new: [String: Value] = [:]
    private var old: [String: Value] = [:]
    private var size = 0

    init(limit: Int) { self.limit = limit }

    mutating func value(_ key: String, _ make: () -> Value) -> Value {
        if let v = new[key] { return v }
        let v = old[key] ?? make()
        let cost = key.utf8.count + 64
        guard cost <= limit / 2 else { return v }
        if size + cost > limit / 2 { old = new; new = [:]; size = 0 }
        new[key] = v
        size += cost
        return v
    }
}
