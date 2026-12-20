import XCTest
@testable import AlcoveKit

final class PhoneSettingsTests: XCTestCase {
    func testReturnKeyIsOneTypedLineBreak() {
        XCTAssertTrue(ReturnKey.pressed("hello", "hello\n"))
        XCTAssertTrue(ReturnKey.pressed("hello", "hel\nlo"))
        XCTAssertTrue(ReturnKey.pressed("a\n\nb", "a\n\n\nb"))
        XCTAssertFalse(ReturnKey.pressed("hello", "hello!"))
        XCTAssertFalse(ReturnKey.pressed("hello", "hello\nworld"))
        XCTAssertFalse(ReturnKey.pressed("hello\n", "hello"))
        XCTAssertFalse(ReturnKey.pressed("hello", "jello\n"))
    }

    func testOnlyWebPagesOpenInTheApp() throws {
        XCTAssertTrue(LinkTarget.isWeb(try XCTUnwrap(URL(string: "HTTPS://example.com/a"))))
        for other in ["tel:123", "app-settings:", "https:///path", "file:///etc/hosts"] {
            XCTAssertFalse(LinkTarget.isWeb(try XCTUnwrap(URL(string: other))), other)
        }
    }

    func testMutedAlertsSurviveARelaunch() throws {
        let name = UUID().uuidString
        let defaults = try XCTUnwrap(UserDefaults(suiteName: name))
        defer { defaults.removePersistentDomain(forName: name) }
        XCTAssertEqual(AlertCategory.muted(defaults), [])
        AlertCategory.mute([.progress, .done], defaults)
        XCTAssertEqual(AlertCategory.muted(try XCTUnwrap(UserDefaults(suiteName: name))), [.progress, .done])
    }

    private func alert(_ json: String) throws -> TaskAlert {
        try GoJSON.decoder.decode(TaskAlert.self, from: Data("{\"id\":\"a\",\"at\":1,\"message\":\"m\"\(json)}".utf8))
    }

    func testAlertCategories() throws {
        XCTAssertEqual(try alert("").category, .other, "an older computer")
        XCTAssertEqual(try alert(#","kind":"approval""#).category, .needsYou)
        XCTAssertEqual(try alert(#","needsUser":true"#).category, .needsYou)
        XCTAssertEqual(try alert(#","kind":"stopped""#).category, .failed)
        XCTAssertEqual(try alert(#","kind":"followUp""#).category, .progress)
        XCTAssertEqual(try alert(#","kind":"later""#).category, .other)
    }

    func testForegroundAlertsShowOnceAndFollowTheSettings() throws {
        var alerts = ForegroundAlerts()
        let now = Date()
        let done = try alert(#","kind":"done""#)
        XCTAssertTrue(alerts.show(done, muted: [], quiet: false, at: now))
        XCTAssertFalse(alerts.showPush("m", quiet: false, at: now), "the link already brought it")
        XCTAssertTrue(alerts.showPush("m", quiet: false, at: now), "the next one is another computer's")
        XCTAssertFalse(alerts.show(done, muted: [.done], quiet: false, at: now))
        XCTAssertFalse(alerts.show(done, muted: [], quiet: true, at: now))
        XCTAssertFalse(alerts.showPush("other", quiet: true, at: now))
        XCTAssertTrue(alerts.showPush("m", quiet: false, at: now.addingTimeInterval(31)))
    }

    func testListeningEndsAfterASilence() {
        let start = Date()
        func at(_ s: Double) -> Date { start.addingTimeInterval(s) }
        var gate = SilenceGate(seconds: 2, at: start)
        XCTAssertFalse(gate.expired(at: at(1.9)))
        gate.heard(level: 0.2, at: at(1.5))
        XCTAssertFalse(gate.expired(at: at(3)))
        gate.heard(words: "hello", at: at(3))
        gate.heard(level: 0.2, at: at(4.9)) // noise after the words
        gate.heard(words: "hello", at: at(4.9))
        XCTAssertTrue(gate.expired(at: at(5)))
        XCTAssertFalse(SilenceGate(seconds: 0, at: start).expired(at: at(600)))
    }

    func testCursor() {
        let screen = TerminalScreen(cols: 10, rows: 2, maxScrollback: 10)
        screen.feed(Data("one\r\ntwo\r\n$ ".utf8))
        XCTAssertEqual(screen.lines(cursor: .hidden), screen.lines)
        let last = screen.lines(cursor: .block)[2]
        XCTAssertEqual(last.spans.map(\.text), ["$ ", " "])
        XCTAssertEqual(last.spans.last?.style.inverse, true)
        XCTAssertEqual(screen.lines(cursor: .underline)[2].spans.last?.style.underline, true)
        screen.feed(Data("\u{1b}[?25l".utf8))
        XCTAssertEqual(screen.lines(cursor: .block), screen.lines)
    }
}
