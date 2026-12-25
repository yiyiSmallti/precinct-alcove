import AlcoveKit
import Charts
import SwiftUI
import WebKit

private struct VisualDraftKey: EnvironmentKey {
    static let defaultValue: Binding<String>? = nil
}

extension EnvironmentValues {
    var visualDraft: Binding<String>? {
        get { self[VisualDraftKey.self] }
        set { self[VisualDraftKey.self] = newValue }
    }
}

struct ReplyVisual: View {
    @Environment(\.visualDraft) private var draft
    let language: String
    let code: String
    @State private var source = false
    @State private var preview = false
    @State private var mode: String?
    @State private var point: Int?
    @State private var node: Int?

    var body: some View {
        if let figure = ReplyFigure.parse(language: language, code: code) {
            VStack(alignment: .leading, spacing: 12) {
                FlexRow(spacing: 8) {
                    Image(systemName: symbol(figure)).foregroundStyle(Pc.accent).accessibilityHidden(true)
                    Text(title(figure)).font(.subheadline.weight(.semibold)).foregroundStyle(Pc.ink)
                    Spacer(minLength: 0)
                    if !source, let draft {
                        Button("追问") {
                            draft.wrappedValue += (draft.wrappedValue.isEmpty ? "" : "\n\n") + question(figure)
                        }
                        .font(.footnote.weight(.medium)).foregroundStyle(Pc.accent).buttonStyle(.plain)
                        .accessibilityIdentifier("ask-\(language)")
                    }
                    Button(source ? "查看图形" : "查看源码") { source.toggle() }
                        .font(.footnote).foregroundStyle(Pc.accent).buttonStyle(.plain)
                }
                if source {
                    CodeBlock(lang: language, text: code)
                } else {
                    switch figure {
                    case .chart(let series): SeriesView(series: series, mode: $mode, point: $point)
                    case .flow(let graph): FlowView(graph: graph, selected: $node)
                    }
                }
            }
            .padding(12)
            .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rCard))
            .overlay(RoundedRectangle(cornerRadius: Pc.rCard).strokeBorder(Pc.line))
            .onChange(of: code) { source = false; mode = nil; node = nil; point = nil }
        } else {
            if language == "html", code.utf8.count <= 512 * 1024, !code.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                HStack {
                    Button("预览 HTML", systemImage: "safari") { preview = true }
                        .buttonStyle(.pc(.secondary)).accessibilityIdentifier("preview-html")
                    Text("隔离运行页面脚本").font(.caption).foregroundStyle(Pc.ink3)
                }
                .sheet(isPresented: $preview) {
                    NavigationStack {
                        HTMLPreview(code: code)
                            .navigationTitle("HTML 预览")
                            .navigationBarTitleDisplayMode(.inline)
                            .toolbar {
                                ToolbarItem(placement: .confirmationAction) {
                                    Button("完成") { preview = false }
                                }
                            }
                    }
                }
            }
            CodeBlock(lang: language, text: code)
        }
    }

    private func question(_ figure: ReplyFigure) -> String {
        switch figure {
        case .chart(let series):
            let i = min(point ?? series.values.count - 1, series.values.count - 1)
            let value = series.values[i].formatted(.number.grouping(.never).precision(.significantDigits(1...15)))
            return "请结合「\(title(figure))」分析「\(series.labels[i])」（\(value)）这个数据点，并说明可能的原因。"
        case .flow(let graph):
            guard let node, let i = graph.nodeIDs.firstIndex(of: node) else { return "请解释这张流程图的主要步骤和分支条件。" }
            return "请解释流程图中「\(graph.names[i])」这一步的作用、前置条件和后续分支。"
        }
    }

    private func symbol(_ figure: ReplyFigure) -> String {
        guard case .chart(let series) = figure else { return "point.3.connected.trianglepath.dotted" }
        switch mode ?? series.type {
        case "pie": return "chart.pie.fill"
        case "line": return "chart.xyaxis.line"
        default: return "chart.bar.fill"
        }
    }

    private func title(_ figure: ReplyFigure) -> String {
        switch figure {
        case .chart(let series):
            if let title = series.title, !title.isEmpty { return title }
            let type = mode ?? series.type
            return type == "pie" ? String(localized: "饼图") : type == "line" ? String(localized: "折线图") : String(localized: "柱状图")
        case .flow: return String(localized: "流程图")
        }
    }
}

private struct SeriesView: View {
    let series: ReplyFigure.Series
    @Binding var mode: String?
    @Binding var point: Int?
    private var type: String { mode ?? series.type }
    private var index: Int { min(point ?? series.values.count - 1, series.values.count - 1) }
    private var total: Double { series.values.reduce(0, +) }
    private var canPie: Bool {
        series.values.count <= 12 && total > 0 && series.values.allSatisfy { $0 >= 0 }
    }

    var body: some View {
        ViewThatFits(in: .horizontal) {
            HStack { summary.fixedSize(); Spacer(); modes }
            VStack(alignment: .leading, spacing: 8) { summary; modes }
        }
        if type == "pie" && canPie {
            donut
        } else {
            GeometryReader { geo in
                ScrollView(.horizontal) {
                    plot.frame(width: max(geo.size.width, CGFloat(series.values.count * 60 + 40)), height: 164)
                        .padding(.vertical, 8)
                }
            }
            .frame(height: 180)
        }
    }

    private var summary: some View {
        HStack(spacing: 8) {
            Text(series.values[index].formatted(.number.precision(.significantDigits(1...12))))
                .font(.title2.weight(.semibold)).monospacedDigit().foregroundStyle(Pc.ink)
            Text(series.labels[index]).font(.footnote).foregroundStyle(Pc.ink2)
            if index > 0 && type != "pie" {
                let delta = series.values[index] - series.values[index-1]
                Text(delta.formatted(.number.sign(strategy: .always()).precision(.significantDigits(1...5))))
                    .font(.caption.weight(.semibold)).monospacedDigit().foregroundStyle(Pc.accent)
                    .padding(.horizontal, 7).padding(.vertical, 4)
                    .background(Pc.accent.opacity(0.10), in: Capsule())
                    .accessibilityLabel("相比\(series.labels[index-1])变化 \(delta)")
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chart-summary")
    }

    private var modes: some View {
        HStack(spacing: 2) {
            modeButton("bar", String(localized: "柱状"))
            modeButton("line", String(localized: "折线"))
            if canPie { modeButton("pie", String(localized: "占比")) }
        }
        .padding(3)
        .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rControl))
    }

    private func modeButton(_ value: String, _ name: String) -> some View {
        Button { mode = value } label: {
            Text(name).font(.caption.weight(.medium)).fixedSize()
                .foregroundStyle(type == value ? Pc.accent : Pc.ink2)
                .frame(minWidth: 44, minHeight: 32)
                .background(type == value ? Pc.raised : Color.clear, in: RoundedRectangle(cornerRadius: 6))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("mode-\(value)")
        .accessibilityAddTraits(type == value ? .isSelected : [])
    }

    private var plot: some View {
        Chart(series.values.indices, id: \.self) { i in
            let x = PlottableValue.value("项目", String(i))
            let y = PlottableValue.value("数值", series.values[i])
            if type == "line" {
                if series.values.allSatisfy({ $0 >= 0 }) {
                    AreaMark(x: x, y: y)
                        .foregroundStyle(LinearGradient(colors: [Pc.accent.opacity(0.2), Pc.accent.opacity(0.01)], startPoint: .top, endPoint: .bottom))
                        .interpolationMethod(.monotone)
                }
                LineMark(x: x, y: y).foregroundStyle(Pc.accent).interpolationMethod(.monotone)
                PointMark(x: x, y: y).foregroundStyle(Pc.accent).symbolSize(index == i ? 78 : 26)
                if index == i { RuleMark(x: x).foregroundStyle(Pc.accent.opacity(0.35)) }
            } else {
                BarMark(x: x, y: y, width: .ratio(0.56)).cornerRadius(5)
                    .foregroundStyle(Pc.accent.opacity(index == i ? 1 : 0.36).gradient)
            }
        }
        .chartXAxis {
            AxisMarks(values: series.values.indices.map { String($0) }) { value in
                if let key = value.as(String.self), let i = Int(key), series.labels.indices.contains(i) {
                    AxisValueLabel {
                        Text(series.labels[i]).lineLimit(1).frame(maxWidth: 56)
                            .foregroundStyle(i == index ? Pc.accent : Pc.ink3)
                    }
                }
            }
        }
        .chartOverlay { proxy in
            GeometryReader { geo in
                if let plot = proxy.plotFrame {
                    let r = geo[plot]
                    HStack(spacing: 0) {
                        ForEach(series.values.indices, id: \.self) { i in
                            Button { point = i } label: { Color.clear.contentShape(Rectangle()) }
                                .buttonStyle(.plain)
                                .accessibilityLabel("\(series.labels[i])，\(series.values[i].formatted())")
                                .accessibilityIdentifier("chart-point-\(i)")
                        }
                    }
                    .frame(width: r.width, height: r.height)
                    .position(x: r.midX, y: r.midY)
                }
            }
        }
    }

    private func color(_ i: Int) -> Color {
        [Pc.accent, Pc.done, Pc.wait, Pc.danger][i % 4].opacity(1 - Double(i/4) * 0.23)
    }

    private func portion(_ i: Int) -> String {
        (series.values[i] / total).formatted(.percent.precision(.fractionLength(1)))
    }

    private var donut: some View {
        VStack(spacing: 8) {
            Chart(series.values.indices, id: \.self) { i in
                SectorMark(angle: .value("数值", series.values[i]), innerRadius: .ratio(0.6),
                           outerRadius: .ratio(i == index ? 1 : 0.91), angularInset: 1)
                    .cornerRadius(3).foregroundStyle(color(i))
            }
            .chartAngleSelection(value: Binding<Double?>(get: { nil }, set: { angle in
                guard let angle else { return }
                var end = 0.0
                for i in series.values.indices {
                    end += series.values[i]
                    if angle < end { point = i; break }
                }
            }))
            .frame(height: 166)
            .overlay {
                Text(portion(index)).font(.headline).monospacedDigit().foregroundStyle(Pc.ink).allowsHitTesting(false)
            }
            ForEach(series.values.indices, id: \.self) { i in
                Button { point = i } label: {
                    HStack {
                        Circle().fill(color(i)).frame(width: 9, height: 9)
                        Text(series.labels[i])
                        Spacer()
                        Text(series.values[i].formatted()).fontWeight(.medium)
                        Text(portion(i)).foregroundStyle(Pc.ink2).frame(minWidth: 62, alignment: .trailing)
                    }
                    .font(.footnote.monospacedDigit()).foregroundStyle(Pc.ink)
                    .padding(.horizontal, 8).frame(minHeight: 36)
                    .background(color(i).opacity(index == i ? 0.12 : 0), in: RoundedRectangle(cornerRadius: Pc.rControl))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).accessibilityIdentifier("pie-row-\(i)")
            }
        }
    }
}

private struct FlowView: View {
    let graph: ReplyFigure.Flow
    @Binding var selected: Int?

    private func related(_ edge: ReplyFigure.Flow.Edge) -> Bool {
        guard let selected else { return true }
        return graph.nodeIDs[edge.from] == selected || graph.nodeIDs[edge.to] == selected
    }

    private func draw(_ context: inout GraphicsContext, _ size: CGSize) {
        for edge in graph.edges {
            let a = graph.points[edge.from], b = graph.points[edge.to]
            let dx: CGFloat = graph.horizontal ? (b.x > a.x ? 1 : -1) : 0
            let dy: CGFloat = graph.horizontal ? 0 : (b.y > a.y ? 1 : -1)
            let start = CGPoint(x: a.x+58*dx, y: a.y+20*dy)
            let end = CGPoint(x: b.x-58*dx, y: b.y-20*dy)
            let mid = CGPoint(x: (start.x+end.x)/2, y: (start.y+end.y)/2)
            var path = Path()
            path.move(to: start)
            if graph.horizontal {
                path.addCurve(to: end, control1: CGPoint(x: mid.x, y: a.y), control2: CGPoint(x: mid.x, y: b.y))
            } else {
                path.addCurve(to: end, control1: CGPoint(x: a.x, y: mid.y), control2: CGPoint(x: b.x, y: mid.y))
            }
            for d: CGFloat in [-4, 4] {
                path.move(to: CGPoint(x: end.x-6*dx+d*dy, y: end.y-6*dy+d*dx))
                path.addLine(to: end)
            }
            context.stroke(path, with: .color(related(edge) ? Pc.accent : Pc.lineStrong), lineWidth: 1.6)
        }
    }

    private func node(_ i: Int) -> some View {
        let id = graph.nodeIDs[i]
        let outgoing = graph.edges.filter { graph.nodeIDs[$0.from] == id }.count
        let tint = outgoing > 1 ? Pc.wait : outgoing == 0 ? Pc.done : Pc.accent
        let active = selected == id
        return Button { selected = active ? nil : id } label: {
            HStack(spacing: 6) {
                if outgoing > 1 {
                    Image(systemName: "arrow.triangle.branch").font(.caption.bold())
                } else {
                    Circle().frame(width: 8, height: 8)
                }
                Text(graph.names[i]).font(.footnote.weight(.medium)).foregroundStyle(active ? Pc.onAccent : Pc.ink)
                    .lineLimit(2).minimumScaleFactor(0.8).multilineTextAlignment(.center)
            }
            .foregroundStyle(active ? Pc.onAccent : tint)
            .padding(.horizontal, 6).frame(width: 116, height: 40)
            .background(active ? tint : Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rControl))
            .overlay(RoundedRectangle(cornerRadius: Pc.rControl).strokeBorder(tint.opacity(0.4)))
            .shadow(color: Pc.ink.opacity(0.07), radius: 3, y: 2)
        }
        .buttonStyle(.plain).accessibilityLabel(graph.names[i]).accessibilityIdentifier("flow-node-\(i)")
        .accessibilityAddTraits(active ? .isSelected : [])
        .position(graph.points[i])
    }

    var body: some View {
        GeometryReader { geo in
            ScrollView(graph.size.height > 404 ? [.horizontal, .vertical] : .horizontal) {
                ZStack(alignment: .topLeading) {
                    Canvas(renderer: draw)
                    ForEach(graph.edges.indices, id: \.self) { i in
                        let edge = graph.edges[i]
                        let a = graph.points[edge.from], b = graph.points[edge.to]
                        if !edge.label.isEmpty {
                            Text(edge.label).font(.caption.weight(.medium))
                                .foregroundStyle(related(edge) ? Pc.accent : Pc.ink3)
                                .lineLimit(1).fixedSize(horizontal: false, vertical: true).padding(.horizontal, 4).frame(maxWidth: 64)
                                .background(Pc.well)
                                .position(x: (a.x+b.x)/2, y: (a.y+b.y)/2)
                        }
                    }
                    ForEach(graph.names.indices, id: \.self) { i in node(i) }
                }
                .frame(width: graph.size.width, height: graph.size.height)
                // Nodes have fixed places and sizes.
                .dynamicTypeSize(...DynamicTypeSize.xLarge)
                .frame(minWidth: geo.size.width)
            }
        }
        .frame(height: min(graph.size.height, 404))
        .padding(.vertical, 12)
        .background {
            Canvas { context, size in
                for x in stride(from: CGFloat(8), to: size.width, by: 16) {
                    for y in stride(from: CGFloat(8), to: size.height, by: 16) {
                        context.fill(Path(ellipseIn: CGRect(x: x, y: y, width: 2, height: 2)), with: .color(Pc.ink3.opacity(0.16)))
                    }
                }
            }
            .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rControl))
        }
        if let selected, let i = graph.nodeIDs.firstIndex(of: selected) {
            HStack {
                Text(graph.names[i]).font(.subheadline.weight(.medium))
                Spacer()
                Button("显示全部") { self.selected = nil }.font(.footnote).foregroundStyle(Pc.accent)
            }
            ForEach(graph.edges.indices, id: \.self) { i in
                let edge = graph.edges[i]
                if related(edge) {
                    let arrow = edge.label.isEmpty ? " → " : " → \(edge.label) → "
                    Text(graph.names[edge.from] + arrow + graph.names[edge.to])
                        .font(.footnote).foregroundStyle(Pc.ink2)
                        .accessibilityIdentifier("flow-detail-\(i)")
                }
            }
        }
    }
}

/// The outer page owns no app bridge or persistent site data. Its policy
/// also applies to the script-enabled, opaque-origin srcdoc frame.
private struct HTMLPreview: UIViewRepresentable {
    let code: String

    func makeCoordinator() -> Delegate { Delegate() }

    final class Delegate: NSObject, WKNavigationDelegate {
        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                     decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            let url = action.request.url?.absoluteString
            decisionHandler((url == "about:blank" || url == "about:srcdoc") && !action.shouldPerformDownload ? .allow : .cancel)
        }
    }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        let web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = context.coordinator
        let escaped = code.replacingOccurrences(of: "&", with: "&amp;")
            .replacingOccurrences(of: "\"", with: "&quot;")
            .replacingOccurrences(of: "<", with: "&lt;")
            .replacingOccurrences(of: ">", with: "&gt;")
        web.loadHTMLString("""
            <!doctype html><meta charset=utf-8><meta name="viewport" content="width=device-width,initial-scale=1">
            <meta http-equiv="Content-Security-Policy" content="default-src 'none'; frame-src about:; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; form-action 'none'; base-uri 'none'">
            <style>body{margin:0}iframe{display:block;border:0;width:100%;height:100vh}</style>
            <iframe sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="\(escaped)"></iframe>
            """, baseURL: nil)
        return web
    }

    func updateUIView(_ view: WKWebView, context: Context) {}
}

struct VisualMenu: View {
    @Binding var draft: String

    var body: some View {
        Menu {
            Button("智能界面") { append(String(localized: "/intelligent-ui 请用 Intelligent UI 直接画在回复里。")) }
            chart("柱状图", "bar")
            chart("折线图", "line")
            chart("饼图", "pie")
            Button("流程图") {
                append("请用 mermaid 代码块绘制流程图，以 flowchart TD 开头，每行用 A[步骤] -->|条件| B[下一步] 格式连接节点，只使用简单节点和箭头。")
            }
            Button("交互页面") {
                append("请用一个 html 代码块给出可直接预览的交互页面，内联样式和脚本，不使用外部资源。")
            }
        } label: {
            Image(systemName: "chart.bar").font(.body.weight(.medium)).foregroundStyle(Pc.ink2)
                .dynamicTypeSize(...DynamicTypeSize.xLarge)
                .frame(width: 34, height: 34).contentShape(Rectangle())
        }
        .accessibilityLabel("可视化回复")
        .largeSymbol("可视化回复", "chart.bar")
        .accessibilityIdentifier("visual-menu")
    }

    private func chart(_ title: String, _ type: String) -> some View {
        Button(LocalizedStringKey(title)) {
            append(#"请用 chart 代码块绘制\#(title)，JSON 格式为 {"type":"\#(type)","title":"标题","labels":["项目"],"values":[1]}，请替换成实际数据。"#)
        }
    }

    private func append(_ text: String) {
        draft += (draft.isEmpty ? "" : "\n\n") + text
    }
}
