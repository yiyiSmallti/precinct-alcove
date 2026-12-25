import XCTest

/// Xcode extracts only literals typed as localized. This reads the sources
/// instead, so a Chinese literal shown through a plain String is caught too.
final class EnglishCoverageTests: XCTestCase {
    private let mobile = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent()

    /// Not interface text: what the demo computer says, the record of a
    /// conversation as the computer keeps it, and prompts written for the agent.
    private let content: Set = ["Demo.swift", "Transcript.swift"]
    private let prompt = "请"

    private func strings(_ language: String) throws -> [String: String] {
        let file = mobile.appendingPathComponent("ios/AlcoveMobile/\(language).lproj/Localizable.strings")
        return try XCTUnwrap(PropertyListSerialization.propertyList(from: Data(contentsOf: file), format: nil) as? [String: String])
    }

    private func isChinese(_ s: String) -> Bool { s.range(of: "[一-鿿]", options: .regularExpression) != nil }
    private func holes(_ s: String) -> String {
        s.replacingOccurrences(of: "%(@|lld|llu|lf|d|u)", with: "%", options: .regularExpression)
    }

    /// The string literals of Swift source, each interpolation as "%" and
    /// the literals inside interpolations on their own.
    private func literals(_ text: [Character]) -> [(literal: String, before: String)] {
        var found: [(String, String)] = []
        var i = 0
        while i < text.count {
            if text[i] == "/", i + 1 < text.count, text[i + 1] == "/" {
                while i < text.count, text[i] != "\n" { i += 1 }
            } else if text[i] == "#", i + 1 < text.count, text[i + 1] == "\"" {
                i += 2
                while i + 1 < text.count, !(text[i] == "\"" && text[i + 1] == "#") { i += 1 }
                i += 2
            } else if text[i] == "\"" {
                let before = String(text[max(0, i - 14)..<i])
                var literal = ""
                i += 1
                while i < text.count, text[i] != "\"" {
                    guard text[i] == "\\" else { literal.append(text[i]); i += 1; continue }
                    guard text[i + 1] == "(" else {
                        literal.append(text[i + 1] == "n" ? "\n" : text[i + 1])
                        i += 2
                        continue
                    }
                    let start = i + 2
                    var depth = 1, quoted = false
                    i = start
                    while i < text.count, depth > 0 {
                        if text[i] == "\"" { quoted.toggle() }
                        if !quoted, text[i] == "(" { depth += 1 }
                        if !quoted, text[i] == ")" { depth -= 1 }
                        i += 1
                    }
                    found += literals(Array(text[start..<(i - 1)]))
                    literal += "%"
                }
                found.append((literal, before))
                i += 1
            } else { i += 1 }
        }
        return found
    }

    func testEveryInterfaceStringHasEnglish() throws {
        let english = try strings("en")
        XCTAssertEqual(Set(english.keys), Set(try strings("zh-Hans").keys))
        for (key, value) in english { XCTAssertFalse(value.isEmpty || isChinese(value), key) }
        let known = Set(english.keys.map(holes))
        var seen = 0
        for folder in ["ios/AlcoveMobile", "AlcoveKit/Sources/AlcoveKit"] {
            for file in try FileManager.default.contentsOfDirectory(at: mobile.appendingPathComponent(folder), includingPropertiesForKeys: nil)
            where file.pathExtension == "swift" && !content.contains(file.lastPathComponent) {
                for (literal, before) in literals(Array(try String(contentsOf: file, encoding: .utf8)))
                where isChinese(literal) && !literal.hasPrefix(prompt) && !before.hasSuffix("defaultValue: ") {
                    seen += 1
                    XCTAssertTrue(known.contains(holes(literal)), "\(file.lastPathComponent): \(literal)")
                }
            }
        }
        XCTAssertGreaterThan(seen, 500)
    }

    /// The widget has its own strings; the shared code and the notification
    /// extension show none.
    func testExtensionsHaveEnglish() throws {
        let widget = mobile.appendingPathComponent("ios/AlcoveWidget")
        func table(_ language: String) throws -> [String: String] {
            let data = try Data(contentsOf: widget.appendingPathComponent("\(language).lproj/Localizable.strings"))
            return try XCTUnwrap(PropertyListSerialization.propertyList(from: data, format: nil) as? [String: String])
        }
        let english = try table("en")
        XCTAssertEqual(Set(english.keys), Set(try table("zh-Hans").keys))
        for (key, value) in english { XCTAssertFalse(value.isEmpty || isChinese(value), key) }
        let known = Set(english.keys.map(holes))
        for (folder, known) in [("ios/AlcoveWidget", known), ("ios/AlcoveNotifications", []), ("AlcoveKit/Sources/AlcoveShared", [])] {
            for file in try FileManager.default.contentsOfDirectory(at: mobile.appendingPathComponent(folder), includingPropertiesForKeys: nil)
            where file.pathExtension == "swift" {
                for (literal, _) in literals(Array(try String(contentsOf: file, encoding: .utf8))) where isChinese(literal) {
                    XCTAssertTrue(known.contains(holes(literal)), "\(file.lastPathComponent): \(literal)")
                }
            }
        }
    }

    /// Interpolated text passed on as a plain String skips the translation
    /// even though its key has one.
    func testInterpolatedStatusTextIsLocalized() throws {
        for name in ["Cards.swift", "Conversation.swift", "AgentView.swift", "ProjectsTab.swift"] {
            let file = mobile.appendingPathComponent("ios/AlcoveMobile/" + name)
            for line in try String(contentsOf: file, encoding: .utf8).split(separator: "\n") {
                let bare = line.range(of: "(StatusChip|Banner|ChipLabel|EmptyHint)\\(.*text: \"[^\"]*[一-鿿][^\"]*\\\\\\(", options: .regularExpression)
                XCTAssertNil(bare, "\(name): \(line)")
            }
        }
    }
}
