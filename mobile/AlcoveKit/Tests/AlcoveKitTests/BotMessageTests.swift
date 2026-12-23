import XCTest
@testable import AlcoveKit

final class BotMessageTests: XCTestCase {
    func testHistoryWithChoicesActionsAndUnknownCards() throws {
        let data = Data(#"""
        {"botId":"maker","messages":[
          {"id":"1","from":"bot","card":{"kind":"choice","question":"Style?","options":["A","B"]}},
          {"id":"2","from":"bot","card":{"body":"**Ready**","actions":[{"id":"go","label":"Go"}]}},
          {"id":"3","from":"bot","text":"hello","card":{"options":[{}]}},
          {"id":"4","from":"me","text":"hello"}]}
        """#.utf8)
        let msgs = try JSONDecoder().decode(BotHistoryResponse.self, from: data).messages
        XCTAssertEqual(msgs[0].card?.options, ["A", "B"])
        XCTAssertEqual(msgs[1].card?.actions?.first?.id, "go")
        XCTAssertNil(msgs[2].card)
        XCTAssertEqual(msgs[2].text, "hello")
        XCTAssertNil(msgs[3].card)
    }

    func testPipeTables() {
        func parse(_ s: String) -> [[String]]? {
            MarkdownTable(lines: s.split(separator: "\n", omittingEmptySubsequences: false), start: 0)?.rows
        }
        let table = parse("| key | A | B | C |\n|---|:---|---:|:---:|\n| color | a\\|b | `x|y` | **red** |\n\nnext")
        XCTAssertEqual(table, [["key", "A", "B", "C"], ["color", "a|b", "`x|y`", "**red**"]])
        XCTAssertEqual(parse("a | b\n--- | ---\nx | y\nend")?.last, ["x", "y"])
        XCTAssertNil(parse("a | b\nc | d"))
        XCTAssertNil(parse("a | b\n---"))
        XCTAssertNil(parse("a|b\n---|:"))
    }
}
