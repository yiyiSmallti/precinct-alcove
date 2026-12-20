import XCTest
@testable import AlcoveKit

final class ReplyFigureTests: XCTestCase {
    func testDataAndFallback() {
        for type in ["bar", "line", "pie"] {
            let input = #"{"type":"\#(type)","labels":["一","二"],"values":[1,3]}"#
            guard case .chart(let series) = ReplyFigure.parse(language: "chart", code: input) else {
                return XCTFail(input)
            }
            XCTAssertEqual(series.values, [1, 3])
        }
        for input in [#"{"type":"line","labels":[],"values":[1]}"#,
                      #"{"type":"bar","labels":["缺"],"values":[null]}"#,
                      #"{"type":"pie","labels":["负"],"values":[-1]}"#] {
            XCTAssertNil(ReplyFigure.parse(language: "chart", code: input))
        }
        XCTAssertNotNil(ReplyFigure.parse(language: "mermaid", code: "pie showData title 去向\n\"书籍\": 3\n\"电影\": 2"))
        XCTAssertNil(ReplyFigure.parse(language: "mermaid", code: "graph LR;A --> B;click B alert"))
        XCTAssertNil(ReplyFigure.parse(language: "mermaid", code: "graph LR;" + String(repeating: "A-->B;", count: 49)))
    }

    func testBranchAndLoop() throws {
        let source = "flowchart TD\nA[提交] --> B{测试}\nB -->|通过| C[发布]\nB -->|失败| D[修复]"
        guard case .flow(let graph) = ReplyFigure.parse(language: "mermaid", code: source) else { return XCTFail() }
        XCTAssertEqual(graph.names, ["提交", "测试", "发布", "修复"])
        XCTAssertEqual(graph.edges.map(\.label), ["", "通过", "失败"])
        XCTAssertEqual(graph.points[2].y, graph.points[3].y)
        guard case .flow(let loop) = ReplyFigure.parse(language: "mermaid", code: source + "\nD --> B") else { return XCTFail() }
        XCTAssertEqual(loop.edges.count, 4)
        XCTAssertEqual(loop.nodeIDs.firstIndex(of: loop.nodeIDs.last!), 1)
        XCTAssertEqual(loop.names.suffix(2), ["修复", "测试"])
    }

    func testLatestActivity() {
        let session = TranscriptSession(id: "test")
        session.restore(TranscriptSnapshot(seq: 1, entries: [
            TranscriptEntryData(kind: "tool", done: true),
            TranscriptEntryData(kind: "user"),
            TranscriptEntryData(kind: "tool", done: true),
            TranscriptEntryData(kind: "tool", isError: true, done: true),
            TranscriptEntryData(kind: "tool", done: true, agent: "a", agentStatus: "running", agentSteps: 3),
            TranscriptEntryData(kind: "tool", done: true, agent: "b", agentStatus: "stopped")
        ]), alive: true)
        let a = TurnActivity(rows: session.rows)
        XCTAssertEqual(a.steps.map(\.stepState), [.done, .failed, .running, .stopped])
        XCTAssertEqual([a.count, a.done, a.failed, a.running, a.stopped, a.agents, a.childSteps], [4, 1, 1, 1, 1, 2, 3])
    }
}
