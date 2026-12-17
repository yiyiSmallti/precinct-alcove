import CoreGraphics
import Foundation

/// The same bounded data formats as internal/shell/visual_data.go.
/// Unknown syntax must leave the entire original code block visible.
public enum ReplyFigure {
    case chart(Series)
    case flow(Flow)

    public struct Series: Decodable {
        public let type: String
        public let title: String?
        public let labels: [String]
        public let values: [Double]

        var valid: Bool {
            ["bar", "line", "pie"].contains(type) && (1...64).contains(values.count)
                && labels.count == values.count && labels.allSatisfy { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
                && values.allSatisfy { $0 == 0 || (1e-9...1e12).contains(abs($0)) }
                && (type != "pie" || (values.count <= 12 && values.allSatisfy { $0 >= 0 } && values.contains { $0 > 0 }))
        }
    }

    public struct Flow {
        public struct Edge {
            public let from, to: Int
            public let label: String
        }
        public var names: [String] = []
        public private(set) var nodeIDs: [Int] = []
        public var edges: [Edge] = []
        public var points: [CGPoint] = []
        public var size: CGSize = .zero
        public var horizontal = false

        fileprivate init?(_ lines: [String]) {
            guard let head = match(#"^(?:graph|flowchart)\s+(TD|TB|BT|LR|RL)$"#, lines[0]) else { return nil }
            horizontal = ["LR", "RL"].contains(head[1])
            var ids: [String: Int] = [:]
            for line in lines.dropFirst() {
                var prev: Int?
                for raw in line.components(separatedBy: "-->") {
                    var part = raw.trimmingCharacters(in: .whitespaces)
                    var label = ""
                    if prev != nil, part.hasPrefix("|") {
                        guard let end = part.dropFirst().firstIndex(of: "|") else { return nil }
                        label = String(part[part.index(after: part.startIndex)..<end])
                        part = String(part[part.index(after: end)...]).trimmingCharacters(in: .whitespaces)
                    }
                    guard let m = match(#"^([\p{L}\p{N}_-]+)\s*(?:\[([^\[\]]+)\]|\(([^()]+)\)|\{([^{}]+)\})?$"#, part) else { return nil }
                    let id = ids[m[1]] ?? names.count
                    if id == names.count { ids[m[1]] = id; names.append(m[1]); nodeIDs.append(id) }
                    let name = m.dropFirst(2).joined().trimmingCharacters(in: .whitespaces).trimmingCharacters(in: CharacterSet(charactersIn: "\""))
                    if !name.isEmpty { names[id] = name }
                    if let prev { edges.append(Edge(from: prev, to: id, label: label)) }
                    guard names.count <= 32, edges.count <= 48 else { return nil }
                    prev = id
                }
            }
            guard !edges.isEmpty else { return nil }
            var ranks = [Int](repeating: 0, count: names.count)
            for _ in names {
                var changed = false
                for e in edges where ranks[e.to] <= ranks[e.from] {
                    ranks[e.to] = ranks[e.from] + 1
                    changed = true
                }
                if !changed { break }
            }
            // Avoid drawing over nodes on a loop or a long edge.
            if edges.contains(where: { ranks[$0.to] != ranks[$0.from] + 1 }) {
                let original = names
                horizontal = true
                names = []
                nodeIDs = []
                for (i, e) in edges.enumerated() {
                    names += [original[e.from], original[e.to]]
                    nodeIDs += [e.from, e.to]
                    edges[i] = Edge(from: 2*i, to: 2*i+1, label: e.label)
                    points += [CGPoint(x: 60, y: 24+i*60), CGPoint(x: 264, y: 24+i*60)]
                }
                size = CGSize(width: 324, height: edges.count*60)
                return
            }
            let depth = (ranks.max() ?? 0) + 1
            var counts = [Int](repeating: 0, count: depth)
            var slots = counts
            for r in ranks { counts[r] += 1 }
            let breadth = counts.max() ?? 1
            size = horizontal ? CGSize(width: 204*depth-84, height: 64*breadth-16)
                              : CGSize(width: 136*breadth-16, height: 96*depth-48)
            for rank in ranks {
                let lane = CGFloat(slots[rank]) + CGFloat(breadth-counts[rank])/2
                slots[rank] += 1
                let r = CGFloat(["BT", "RL"].contains(head[1]) ? depth-rank-1 : rank)
                points.append(horizontal ? CGPoint(x: 60+204*r, y: 24+64*lane) : CGPoint(x: 60+136*lane, y: 24+96*r))
            }
        }
    }

    public static func parse(language: String, code: String) -> ReplyFigure? {
        guard code.utf8.count <= 32768 else { return nil }
        if language == "chart", let series = try? JSONDecoder().decode(Series.self, from: Data(code.utf8)), series.valid {
            return .chart(series)
        }
        guard language == "mermaid" else { return nil }
        let lines = code.components(separatedBy: CharacterSet(charactersIn: ";\n"))
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty && !$0.hasPrefix("%%") }
        guard lines.count >= 2 else { return nil }
        if let head = match(#"^pie(?:\s+showData)?(?:\s+title\s+(.+))?$"#, lines[0]) {
            var labels: [String] = [], values: [Double] = []
            for line in lines.dropFirst() {
                guard let m = match(#"^"([^"]+)"\s*:\s*([0-9]+(?:\.[0-9]+)?)$"#, line),
                      let v = Double(m[2]), labels.count < 12 else { return nil }
                labels.append(m[1])
                values.append(v)
            }
            let series = Series(type: "pie", title: head[1], labels: labels, values: values)
            return series.valid ? .chart(series) : nil
        }
        return Flow(lines).map(ReplyFigure.flow)
    }
}

private func match(_ pattern: String, _ text: String) -> [String]? {
    guard let re = try? NSRegularExpression(pattern: pattern),
          let m = re.firstMatch(in: text, range: NSRange(text.startIndex..., in: text)) else { return nil }
    return (0..<m.numberOfRanges).map { i in
        guard let range = Range(m.range(at: i), in: text) else { return "" }
        return String(text[range])
    }
}

public extension TranscriptRow {
    enum StepState: String { case done = "成功", running = "进行中", failed = "出错", stopped = "已停止" }

    var stepState: StepState {
        if busy { return .running }
        if agentStatus == "stopped" { return .stopped }
        if isError || ["error", "failed"].contains(agentStatus) { return .failed }
        return .done
    }
}

public struct TurnActivity {
    public private(set) var steps: [TranscriptRow] = []
    public private(set) var done = 0, running = 0, failed = 0, stopped = 0, agents = 0, childSteps = 0
    public var count: Int { done + running + failed + stopped }

    public init(rows: [TranscriptRow]) {
        for row in rows.reversed() {
            if row.kind == .user { break }
            guard row.kind == .tool else { continue }
            if !row.agent.isEmpty { agents += 1; childSteps += row.agentSteps }
            steps.append(row)
            switch row.stepState {
            case .running: running += 1
            case .stopped: stopped += 1
            case .failed: failed += 1
            case .done: done += 1
            }
        }
        steps.reverse()
    }
}
