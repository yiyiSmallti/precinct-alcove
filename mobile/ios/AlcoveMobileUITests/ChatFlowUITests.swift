import XCTest

final class ChatFlowUITests: XCTestCase {
    private let app = XCUIApplication()
    private var dir: URL!

    override func setUpWithError() throws {
        guard let out = ProcessInfo.processInfo.environment["ALCOVE_CHAT_UI"] else { throw XCTSkip("需要演示模拟器") }
        dir = URL(fileURLWithPath: out, isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        continueAfterFailure = false
        app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-BotWorkflowDemo"]
        if name.contains("testHistory") { app.launchArguments.append("-demo-long-chat") }
        app.launch()
        let contacts = find("filter-agents")
        if !contacts.waitForExistence(timeout: 4), find("pair-code").waitForExistence(timeout: 3) {
            app.buttons["改用配对码"].tap()
            find("pair-code").typeText("alcove-demo:v1:apple-review")
            find("pair-submit").tap()
            XCTAssertTrue(find("pair-confirm").waitForExistence(timeout: 10))
            find("pair-confirm").tap()
        }
        XCTAssertTrue(contacts.waitForExistence(timeout: 15))
        if !contacts.isSelected { contacts.tap() }
    }

    private func find(_ id: String) -> XCUIElement {
        app.descendants(matching: .any).matching(identifier: id).firstMatch
    }

    private func shot(_ name: String) {
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? png.write(to: dir.appendingPathComponent("\(name).png"))
        let a = XCTAttachment(data: png, uniformTypeIdentifier: "public.png")
        a.name = name
        a.lifetime = .keepAlways
        add(a)
    }

    func testMessages() throws {
        XCTAssertTrue(find("agent-index").waitForExistence(timeout: 20))
        shot("01-list")
        find("filter-recent").tap()
        XCTAssertTrue(find("thread-project-all").waitForExistence(timeout: 4))
        shot("02-recent")
        find("filter-agents").tap()
        find("agent-index").tap()
        XCTAssertTrue(find("conversation-header").waitForExistence(timeout: 10))
        shot("03-chat")
        find("composer").tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        shot("04-reply")
        XCTAssertTrue(find("approval-allow").isHittable)
        XCTAssertLessThan(find("approval-allow").frame.maxY, find("composer").frame.minY)
        XCTAssertFalse(find("jump-latest").exists)
    }

    func testPriorities() throws {
        let login = find("thread-chat-demo-approve")
        XCTAssertTrue(login.waitForExistence(timeout: 15))
        login.tap()
        let allow = find("approval-allow")
        XCTAssertTrue(allow.waitForExistence(timeout: 8))
        find("expand-tools").tap()
        shot("08-tools")
        XCTAssertTrue(app.staticTexts["src/login.ts"].firstMatch.exists)
        app.buttons["收起"].firstMatch.tap()
        find("turn-activity").tap()
        XCTAssertTrue(find("filter-成功").waitForExistence(timeout: 3))
        find("filter-成功").tap()
        XCTAssertTrue(find("step-detail").waitForExistence(timeout: 3))
        shot("09-details")
        find("turn-activity").tap()
        allow.tap()
        XCTAssertTrue(allow.waitForNonExistence(timeout: 8))
        app.navigationBars.buttons.element(boundBy: 0).tap()
        XCTAssertTrue(find("filter-recent").waitForExistence(timeout: 8))
        find("filter-recent").tap()
        let sample = find("thread-project-ws-sample")
        XCTAssertTrue(sample.waitForExistence(timeout: 4))
        sample.tap()
        XCTAssertTrue(sample.isSelected)
        XCTAssertFalse(find("thread-chat-demo-question").exists)
        shot("10-project")
        find("thread-project-all").tap()
        find("thread-group-finished").tap()
        XCTAssertFalse(find("thread-chat-demo-welcome").exists)
        XCTAssertTrue(find("thread-chat-demo-question").exists)
        shot("11-fold")
        find("thread-chat-demo-question").tap()
        XCTAssertTrue(find("question-option").waitForExistence(timeout: 6))
        shot("12-choice")
        find("question-option").tap()
        XCTAssertTrue(find("question-option").waitForNonExistence(timeout: 6))
    }

    func testHistory() throws {
        let history = find("agent-history-index")
        XCTAssertTrue(history.waitForExistence(timeout: 10))
        history.tap()
        let long = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "很长的会话")).firstMatch
        XCTAssertTrue(long.waitForExistence(timeout: 6))
        long.tap()
        let last = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "第 50 个问题的回答")).firstMatch
        XCTAssertTrue(last.waitForExistence(timeout: 6))
        XCTAssertTrue(last.isHittable)
        find("transcript").swipeDown()
        let jump = find("jump-latest")
        XCTAssertTrue(jump.waitForExistence(timeout: 5))
        shot("13-history")
        jump.tap()
        XCTAssertTrue(jump.waitForNonExistence(timeout: 5))
        XCTAssertTrue(last.isHittable)
        shot("14-latest")
    }

    func testContact() throws {
        XCTAssertTrue(find("agent-index").waitForExistence(timeout: 20))
        app.swipeUp()
        shot("05-contacts")
        find("bot-row-helper").tap()
        XCTAssertTrue(find("bot-page").waitForExistence(timeout: 8))
        shot("06-bot")
        XCTAssertTrue(find("bot-history").waitForExistence(timeout: 5))
        find("bot-history").tap()
        app.swipeDown()
        shot("07-up")
        XCTAssertTrue(find("jump-latest").waitForExistence(timeout: 5))
        find("jump-latest").tap()
        XCTAssertTrue(find("jump-latest").waitForNonExistence(timeout: 4))
        find("bot-input").tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        shot("07-bot-keyboard")
        XCTAssertLessThan(find("approval-allow").frame.maxY, find("bot-input").frame.minY)
    }
}
