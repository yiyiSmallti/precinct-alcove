import XCTest

/// Drives the app the way a person does, against a real Alcove core that
/// e2e/mobile_ui_test.go starts: paste the pairing code, check the safety
/// number, find the desktop's project in 项目, start a conversation from
/// its page, allow its command on the phone, read the reply,
/// send a follow-up; change the conversation's permission mode and approve
/// a plan from plan mode; then make a project in a new folder, rename one,
/// pick the model, effort and context behind the composer's options, turn compaction off
/// in 设置 and remove a project.
///
/// Failure modes checked (the Go side checks the desktop's half):
///  1. Pairing from the app fails or shows no safety number.
///  2. The phone does not open on 消息, or 项目 does not show the
///     desktop's workspace, or its page starts conversations elsewhere.
///  3. A new conversation does not start, or its approval never reaches
///     the phone.
///  4. Allowing on the phone does not resume the turn: no reply appears.
///  5. A follow-up from the composer is not delivered.
///  6. The new-project sheet does not offer the folder where projects are,
///     or making a folder there does not open a conversation in it.
///  7. A rename from 项目 does not show.
/// 14. 待办 does not list the conversation that ran, or 消息 does not show
///     it as Index's latest.
///  8. The composer offers no model, effort or context to pick, a pick
///     does not show on the chip, or 设置 does not offer compaction.
///  9. A removed project stays in the list.
/// 10. The composer's 权限 chip does not offer Index's modes, or the one
///     picked does not show on it.
/// 11. The conversation's mode button does not show the task's mode, or
///     完全放行 takes effect without asking once more.
/// 12. A mode picked in the conversation does not show on its info sheet.
/// 13. A plan from plan mode does not reach the phone as a question, shows
///     as raw Markdown, or approved does not switch the mode: no line in
///     the conversation, the info sheet still says 计划模式.
///
/// Inputs come from the Go harness through TEST_RUNNER_ environment
/// variables; screenshots and observed.json go to ALCOVE_UI_OUT.
final class PairAndApproveUITests: XCTestCase {
    private var out: URL?
    private var app: XCUIApplication!

    override func setUp() {
        continueAfterFailure = false
    }

    /// The tests look for the app's Chinese words, whatever the simulator speaks.
    private static func installed(language: String) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(\(language))"]
        return app
    }

    /// Opens the conversation's page from its header. An alert lies over the
    /// header for a few seconds and takes the tap: close it and tap again.
    private func openInfo(showing content: XCUIElement) {
        for _ in 0..<3 {
            let alert = element("task-alert")
            if alert.exists { alert.tap(); _ = alert.waitForNonExistence(timeout: 3) }
            element("conversation-header").tap()
            if content.waitForExistence(timeout: 5) { return }
        }
    }

    /// Driven by e2e/mobile_pair_ui_test.go, which runs both computers.
    func testPairSecondComputerKeepsTheFirstQueue() throws {
        let env = ProcessInfo.processInfo.environment
        guard let first = env["ALCOVE_PAIR_FIRST"], let second = env["ALCOVE_PAIR_SECOND"],
              let folder = env["ALCOVE_UI_OUT"] else {
            throw XCTSkip("由 e2e/mobile_pair_ui_test.go 启动两台电脑并提供配对码")
        }
        let out = URL(fileURLWithPath: folder, isDirectory: true)
        self.out = out
        func ask(_ name: String) throws {
            let file = out.appendingPathComponent(name)
            try Data().write(to: file)
            let gone = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in
                !FileManager.default.fileExists(atPath: file.path)
            }, object: nil)
            wait(for: [gone], timeout: 60)
        }
        func text(_ part: String) -> XCUIElement {
            app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
        }
        func enter(_ code: String) {
            let field = element("pair-code")
            XCTAssertTrue(field.waitForExistence(timeout: 30))
            app.buttons["改用配对码"].tap()
            field.typeText(code)
            element("pair-submit").tap()
        }

        app = Self.installed(language: "zh-Hans")
        app.launch()
        enter(first)
        XCTAssertTrue(element("pair-confirm").waitForExistence(timeout: 30))
        element("pair-confirm").tap()
        XCTAssertTrue(element("composer").waitForExistence(timeout: 30))
        XCTAssertTrue(element("agent-index").waitForExistence(timeout: 30))

        // The first computer goes away; a message waits for it.
        try ask("first-stop")
        XCTAssertTrue(text("First-Mac").waitForExistence(timeout: 60))
        element("composer").tap()
        element("composer").typeText("queued-for-first")
        element("composer-send").tap()
        let waiting = app.buttons["待发 1"]
        XCTAssertTrue(waiting.waitForExistence(timeout: 10))
        shot("pair-1-queued")

        // The safety check of the second one stays until it is answered.
        element("open-me").tap()
        element("me-add-desktop").tap()
        enter(second)
        XCTAssertTrue(element("pair-confirm").waitForExistence(timeout: 30))
        sleep(2)
        XCTAssertTrue(element("pair-confirm").isHittable, "切换电脑后核对页消失了")
        XCTAssertFalse(element("me-done").exists)
        shot("pair-2-safety")
        element("pair-confirm").tap()
        XCTAssertTrue(element("open-me").waitForExistence(timeout: 15))

        // Back on the first one, its message goes out by itself.
        try ask("first-start")
        element("open-me").tap()
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "First-Mac")).firstMatch.tap()
        XCTAssertTrue(element("agent-index").waitForExistence(timeout: 60))
        if waiting.waitForExistence(timeout: 5) {
            let sent = XCTNSPredicateExpectation(predicate: NSPredicate { [app] _, _ in
                guard waiting.exists, waiting.isHittable else { return !waiting.exists }
                waiting.tap()
                defer { app!.swipeDown(velocity: .fast) }
                // Without a runtime the computer turns it down.
                return app!.buttons["重新发送"].waitForExistence(timeout: 3)
            }, object: nil)
            wait(for: [sent], timeout: 60)
        }
        shot("pair-3-sent")
        app.terminate()

        // The English interface says in English what is wrong.
        try ask("first-stop")
        app = Self.installed(language: "en")
        app.launch()
        XCTAssertTrue(text("Can't connect to First-Mac").waitForExistence(timeout: 60))
        shot("pair-4-english")

        // Opened without its computer, the app still has the projects of
        // the last time, and a new conversation there waits.
        XCTAssertTrue(element("offline-banner").waitForExistence(timeout: 10))
        tab("Projects")
        let project = app.buttons["第一台的项目"]
        XCTAssertTrue(project.waitForExistence(timeout: 10), "离线打开后没有上次的项目")
        project.tap()
        XCTAssertTrue(element("composer").waitForExistence(timeout: 10))
        XCTAssertTrue(element("composer").isEnabled, "离线时不能写新会话")
        element("composer").tap()
        element("composer").typeText("queued-offline")
        element("composer-send").tap()
        // The message the first computer turned down may be listed too.
        let queued = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Queued ")).firstMatch
        XCTAssertTrue(queued.waitForExistence(timeout: 10), "离线的新会话没有排队")
        shot("pair-5-offline-project")
        queued.tap()
        XCTAssertTrue(text("queued-offline").waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Waiting to send"].exists, "离线写的消息没有在等待发送")
        shot("pair-6-offline-queue")
        // One turned down holds back the later ones of its place.
        if app.buttons["Resend"].exists {
            app.buttons["Remove"].firstMatch.tap()
            let confirm = app.alerts.buttons["Remove"]
            XCTAssertTrue(confirm.waitForExistence(timeout: 5))
            confirm.tap()
            XCTAssertTrue(app.buttons["Resend"].waitForNonExistence(timeout: 5))
        }
        XCTAssertTrue(text("queued-offline").exists)
        app.terminate()

        // It survives a relaunch and goes out once the computer is back.
        app.launch()
        XCTAssertTrue(element("offline-banner").waitForExistence(timeout: 30))
        try ask("first-start")
        let live = XCTNSPredicateExpectation(predicate: NSPredicate { [self] _, _ in !element("offline-banner").exists }, object: nil)
        wait(for: [live], timeout: 90)
        tab("Projects")
        project.tap()
        // Sent: it is gone, or the computer without a runtime turned it
        // down; either way it no longer waits.
        if queued.waitForExistence(timeout: 5) {
            queued.tap()
            let sent = XCTNSPredicateExpectation(predicate: NSPredicate { [app] _, _ in !app!.staticTexts["Waiting to send"].exists }, object: nil)
            wait(for: [sent], timeout: 60)
        }
        shot("pair-7-offline-sent")
    }

    /// 设置: every page in both looks and in English, then that choices last
    /// a relaunch and do what they say.
    func testSettingsPages() throws {
        guard ProcessInfo.processInfo.environment["ALCOVE_SETTINGS_UI"] == "1" else {
            throw XCTSkip("需要独立的演示模拟器")
        }
        out = ProcessInfo.processInfo.environment["ALCOVE_UI_OUT"].map { URL(fileURLWithPath: $0, isDirectory: true) }
        let pages = ["appearance", "chat", "alerts", "voice", "terminal", "links", "computer", "projects", "desktops",
                     "phone", "connection", "about"]
        for (name, language, look) in [("light", "zh-Hans", "light"), ("dark", "zh-Hans", "dark"), ("en", "en", "light")] {
            app = Self.installed(language: language)
            app.launchArguments += ["-settings.appearance", look]
            app.launch()
            pairDemoIfNeeded()
            openSettings()
            shot("settings-\(name)-menu")
            for page in pages {
                openPage(page)
                shot("settings-\(name)-\(page)")
                if ["chat", "alerts", "terminal", "connection", "computer"].contains(page) {
                    app.swipeUp()
                    shot("settings-\(name)-\(page)-2")
                }
                app.navigationBars.buttons.element(boundBy: 0).tap()
            }
            app.terminate()
        }

        app = Self.installed(language: "zh-Hans")
        app.launch()
        openSettings()
        func pick(_ row: String, _ value: String) {
            element(row).tap()
            let choice = app.buttons[value].firstMatch
            XCTAssertTrue(choice.waitForExistence(timeout: 5), "没有「\(value)」")
            choice.tap()
        }
        openPage("appearance")
        pick("settings-appearance", "深色")
        app.navigationBars.buttons.element(boundBy: 0).tap()
        openPage("chat")
        for _ in 0..<4 { app.steppers.firstMatch.buttons.element(boundBy: 1).tap() }
        pick("settings-chat-spacing", "宽松")
        app.swipeUp()
        pick("settings-return-key", "发送")
        app.navigationBars.buttons.element(boundBy: 0).tap()
        openPage("alerts")
        let progress = toggle("settings-alert-progress")
        progress.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap()
        XCTAssertEqual(progress.value as? String, "0")
        shot("settings-after-alerts")
        app.terminate()

        app.launch()
        openSettings()
        shot("settings-after-menu")
        openPage("chat")
        XCTAssertTrue(app.staticTexts["21"].exists, "字号没有保存")
        shot("settings-after-chat")
        app.navigationBars.buttons.element(boundBy: 0).tap()
        openPage("alerts")
        XCTAssertEqual(toggle("settings-alert-progress").value as? String, "0", "通知类型没有保存")
        element("me-done").exists ? element("me-done").tap() : app.swipeDown(velocity: .fast)
        app.terminate()

        app.launch()
        XCTAssertTrue(element("composer").waitForExistence(timeout: 15))
        element("composer").tap()
        element("composer").typeText("按回车发送\n")
        XCTAssertTrue(element("conversation-header").waitForExistence(timeout: 15), "回车没有发送")
        sleep(2)
        shot("settings-after-conversation")
    }

    private func pairDemoIfNeeded() {
        guard element("pair-code").waitForExistence(timeout: 5) else { return }
        app.buttons["改用配对码"].tap()
        element("pair-code").typeText("alcove-demo:v1:apple-review")
        element("pair-submit").tap()
        XCTAssertTrue(element("pair-confirm").waitForExistence(timeout: 10))
        element("pair-confirm").tap()
    }

    private func openSettings() {
        XCTAssertTrue(element("open-me").waitForExistence(timeout: 20))
        element("open-me").tap()
        let settings = element("me-settings")
        XCTAssertTrue(settings.waitForExistence(timeout: 10), "「我」里没有设置")
        for _ in 0..<5 where !settings.isHittable { app.swipeUp() }
        settings.tap()
        XCTAssertTrue(element("settings-page-appearance").waitForExistence(timeout: 10))
    }

    private func toggle(_ id: String) -> XCUIElement { app.switches.matching(identifier: id).firstMatch }

    private func openPage(_ page: String) {
        let row = element("settings-page-\(page)")
        XCTAssertTrue(row.waitForExistence(timeout: 10), "设置里没有 \(page)")
        for _ in 0..<5 where !row.isHittable { app.swipeUp() }
        row.tap()
        XCTAssertTrue(row.waitForNonExistence(timeout: 5))
    }

    func testBotWorkflow() throws {
        guard ProcessInfo.processInfo.environment["ALCOVE_BOT_UI"] == "1" else {
            throw XCTSkip("需要独立的演示模拟器")
        }
        out = ProcessInfo.processInfo.environment["ALCOVE_UI_OUT"].map { URL(fileURLWithPath: $0, isDirectory: true) }
        app = Self.installed(language: "zh-Hans")
        app.launchArguments.append("-BotWorkflowDemo")
        app.launch()
        pairDemoIfNeeded()
        let contacts = element("filter-agents")
        XCTAssertTrue(contacts.waitForExistence(timeout: 15))
        if !contacts.isSelected { contacts.tap() }
        let bot = element("bot-row-helper")
        for _ in 0..<3 {
            if bot.exists && bot.isHittable && bot.frame.maxY < element("composer").frame.minY - 30 { break }
            app.swipeUp()
        }
        XCTAssertTrue(bot.waitForExistence(timeout: 5))
        bot.tap()
        let table = element("markdown-table")
        let history = element("bot-history")
        XCTAssertTrue(history.waitForExistence(timeout: 10))
        XCTAssertFalse(table.exists)
        XCTAssertTrue(element("approval-allow").exists)
        shot("bot-clean")
        history.tap()
        XCTAssertTrue(table.waitForExistence(timeout: 10))
        XCTAssertTrue(element("approval-allow").exists)
        XCTAssertFalse(app.staticTexts["你想要哪种配色？"].exists)
        shot("bot-table")
        table.swipeLeft()
        shot("bot-table-scrolled")
        app.buttons["采用 A"].tap()
        XCTAssertTrue(app.staticTexts["采用 A"].waitForExistence(timeout: 5))
        app.buttons["确认方案"].tap()
        XCTAssertTrue(app.staticTexts["已确认方案"].waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["采用 B"].exists)
        history.tap()
        XCTAssertTrue(table.waitForNonExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["采用 A"].exists)
        element("approval-allow").tap()
        XCTAssertTrue(element("approval-allow").waitForNonExistence(timeout: 5))
        element("bot-open-task").tap()
        XCTAssertTrue(element("conversation-header").waitForExistence(timeout: 10))
        shot("bot-task")
    }

    func testDemoNavigation() throws {
        guard ProcessInfo.processInfo.environment["ALCOVE_DEMO_UI"] == "1" else {
            throw XCTSkip("需要独立的未配对模拟器")
        }
        app = Self.installed(language: "zh-Hans")
        out = ProcessInfo.processInfo.environment["ALCOVE_UI_OUT"].map { URL(fileURLWithPath: $0, isDirectory: true) }
        app.launch()
        XCTAssertTrue(element("pair-code").waitForExistence(timeout: 15))
        shot("pair")
        app.buttons["改用配对码"].tap()
        element("pair-code").typeText("alcove-demo:v1:apple-review")
        element("pair-submit").tap()
        XCTAssertTrue(element("pair-confirm").waitForExistence(timeout: 10))
        element("pair-confirm").tap()
        XCTAssertTrue(element("waiting-line").waitForExistence(timeout: 15))
        shot("home")
        element("agent-index").tap()
        element("conversation-options").tap()
        XCTAssertTrue(app.navigationBars["会话信息"].waitForExistence(timeout: 5))
        shot("options")
        element("info-done").tap()
        tab("消息")
        element("filter-recent").tap()
        XCTAssertTrue(element("filter-recent").isSelected)
        shot("recent")
        tab("待办")
        app.segmentedControls.buttons.element(boundBy: 2).tap()
        tab("消息")
        element("waiting-line").tap()
        XCTAssertTrue(app.segmentedControls.buttons.element(boundBy: 0).isSelected)
        tab("项目")
        element("project-menu-ws-sample").tap()
        shot("project-actions")
        app.buttons["在这里新会话"].tap()
        XCTAssertTrue(element("composer").waitForExistence(timeout: 5))
        shot("new-chat")
        let field = visible("composer")
        field.tap()
        field.typeText("Demo")
        XCTAssertTrue(element("composer-send").isEnabled)
        shot("composer-active")
    }

    func testPushSwitchLivesInPhoneSettings() throws {
        guard ProcessInfo.processInfo.environment["ALCOVE_DEMO_UI"] == "1" else {
            throw XCTSkip("需要独立的演示模拟器")
        }
        app = Self.installed(language: "zh-Hans")
        app.launch()
        if element("pair-code").waitForExistence(timeout: 5) {
            app.buttons["改用配对码"].tap()
            element("pair-code").typeText("alcove-demo:v1:apple-review")
            element("pair-submit").tap()
            XCTAssertTrue(element("pair-confirm").waitForExistence(timeout: 10))
            element("pair-confirm").tap()
        }
        tab("待办")
        app.segmentedControls.buttons["通知"].tap()
        XCTAssertFalse(element("settings-push-toggle").exists, "待办里的通知页只看历史")
        app.terminate()
        app.launch()
        openSettings()
        openPage("alerts")
        let push = toggle("settings-push-toggle")
        XCTAssertTrue(push.waitForExistence(timeout: 5), "手机设置里应有通知总开关")
        XCTAssertEqual(push.value as? String, "0", "默认不开启后台推送")
    }

    private func openSampleProject() throws {
        guard ProcessInfo.processInfo.environment["ALCOVE_VISUALS_UI"] == "1" else {
            throw XCTSkip("需要独立的演示模拟器")
        }
        out = ProcessInfo.processInfo.environment["ALCOVE_UI_OUT"].map { URL(fileURLWithPath: $0, isDirectory: true) }
        app = Self.installed(language: "zh-Hans")
        app.launch()
        if element("pair-code").waitForExistence(timeout: 3) {
            app.buttons["改用配对码"].tap()
            element("pair-code").typeText("alcove-demo:v1:apple-review")
            element("pair-submit").tap()
            XCTAssertTrue(element("pair-confirm").waitForExistence(timeout: 10))
            element("pair-confirm").tap()
        }
        tab("项目")
        XCTAssertTrue(app.buttons["示例项目"].waitForExistence(timeout: 10))
        app.buttons["示例项目"].tap()
    }

    func testDemoIntelligentUI() throws {
        try openSampleProject()
        let conversation = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "每周访问量交互报告")).firstMatch
        if !conversation.isHittable { app.swipeUp() }
        conversation.tap()
        let web = app.webViews
        let submit = web.buttons["继续分析"]
        XCTAssertTrue(submit.waitForExistence(timeout: 12))
        shot("ui-chart")
        web.descendants(matching: .any).matching(NSPredicate(format: "label == %@", "数据表")).firstMatch.tap()
        XCTAssertTrue(web.buttons["周次"].waitForExistence(timeout: 4))
        shot("ui-table")
        app.swipeUp()
        let field = web.textFields.firstMatch
        field.tap()
        field.typeText("week4")
        shot("ui-input")
        if !submit.isHittable { app.swipeUp() }
        submit.tap()
        shot("ui-followup")
        let draft = element("composer").value as? String ?? ""
        XCTAssertTrue(draft.contains("请继续分析每周访问量") && draft.contains("week4"), draft)
        app.buttons["查看源码"].firstMatch.tap()
        // The source is longer than the view and pushes the switch down.
        for _ in 0..<3 where !app.buttons["查看界面"].firstMatch.isHittable { app.swipeUp() }
        app.buttons["查看界面"].firstMatch.tap()
        XCTAssertTrue(field.waitForExistence(timeout: 8))
        XCTAssertEqual(field.value as? String, "week4")
        element("visual-menu").tap()
        app.buttons["智能界面"].tap()
        XCTAssertTrue((element("composer").value as? String)?.contains("/intelligent-ui") == true)
    }

    func testDemoVisuals() throws {
        try openSampleProject()
        element("project-overview").tap()
        XCTAssertTrue(app.staticTexts["近 7 天 · 按会话最后更新日"].waitForExistence(timeout: 4))
        shot("project")
        element("filter-待处理").tap()
        XCTAssertTrue(app.buttons["清除筛选"].waitForExistence(timeout: 3))
        app.buttons["清除筛选"].tap()
        element("day-今天").tap()
        shot("filtered")
        app.buttons["清除筛选"].tap()
        element("project-overview").tap()
        let conversation = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "查看访问量和发布流程")).firstMatch
        if !conversation.isHittable { app.swipeUp() }
        conversation.tap()
        XCTAssertTrue(element("preview-html").waitForExistence(timeout: 8))
        shot("figures")
        element("turn-activity").tap()
        XCTAssertTrue(element("filter-成功").waitForExistence(timeout: 5))
        element("filter-成功").tap()
        XCTAssertTrue(element("step-detail").waitForExistence(timeout: 3))
        app.buttons["收起步骤"].tap()
        XCTAssertFalse(element("step-detail").exists)
        XCTAssertFalse(app.keyboards.firstMatch.exists)
        element("flow-node-1").tap()
        XCTAssertTrue(app.buttons["显示全部"].waitForExistence(timeout: 3))
        XCTAssertTrue(element("flow-detail-1").label.contains("通过"))
        shot("interactive-flow")
        app.buttons["显示全部"].tap()
        element("preview-html").tap()
        let simulate = app.webViews.buttons["模拟发布"]
        XCTAssertTrue(simulate.waitForExistence(timeout: 8))
        simulate.tap()
        XCTAssertTrue(app.webViews.buttons["已发布"].waitForExistence(timeout: 5))
        shot("preview")
        app.buttons["完成"].tap()
        app.swipeDown()
        XCTAssertTrue(app.staticTexts["每周访问量"].waitForExistence(timeout: 5))
        app.buttons["查看源码"].firstMatch.tap()
        XCTAssertTrue(app.buttons["查看图形"].waitForExistence(timeout: 3))
        app.buttons["查看图形"].tap()
        shot("chart")
        element("chart-point-1").tap()
        element("mode-line").tap()
        XCTAssertTrue(element("chart-summary").label.contains("145"))
        shot("interactive-line")
        element("mode-pie").tap()
        element("pie-row-0").tap()
        shot("interactive-pie")
        XCTAssertTrue(element("chart-summary").label.contains("120"))
        element("mode-bar").tap()
        element("ask-chart").tap()
        XCTAssertTrue((element("composer").value as? String)?.contains("第一周") == true)
        element("visual-menu").tap()
        app.buttons["折线图"].tap()
        XCTAssertTrue((element("composer").value as? String)?.contains("line") == true)
        shot("visual-draft")
    }

    func testPairStartTaskApproveAndFollowUp() throws {
        let env = ProcessInfo.processInfo.environment
        guard let code = env["ALCOVE_PAIR_CODE"], !code.isEmpty else {
            throw XCTSkip("由 e2e/mobile_ui_test.go 启动电脑核心并提供配对码")
        }
        let workspace = env["ALCOVE_WORKSPACE"] ?? ""
        let prompt = env["ALCOVE_PROMPT"] ?? "在手机上发起的任务"
        let reply = env["ALCOVE_REPLY"] ?? "done after"
        out = env["ALCOVE_UI_OUT"].map { URL(fileURLWithPath: $0, isDirectory: true) }
        var observed: [String: Any] = [:]

        app = Self.installed(language: "zh-Hans")
        app.launch()

        // 1. Pair.
        let codeField = element("pair-code")
        XCTAssertTrue(codeField.waitForExistence(timeout: 30), "配对页没有出现")
        shot("0-pair")
        codeField.tap()
        codeField.typeText(code)
        element("pair-submit").tap()
        let safety = element("pair-safety")
        XCTAssertTrue(safety.waitForExistence(timeout: 30), "配对后没有显示安全码")
        observed["safetyNumber"] = safety.label
        shot("1-safety")
        element("pair-confirm").tap()

        // 2. After pairing the phone opens on 消息, ready to write to Index;
        // the desktop's workspace is a project in 项目.
        let composer = element("composer")
        XCTAssertTrue(composer.waitForExistence(timeout: 30), "配对后没有进入消息页")
        XCTAssertTrue(element("agent-index").waitForExistence(timeout: 15), "消息页没有 Index")
        shot("2-home")
        tab("待办")
        shot("3a-inbox")
        tab("项目")
        let project = app.buttons.matching(NSPredicate(format: "label == %@", workspace)).firstMatch
        XCTAssertTrue(project.waitForExistence(timeout: 30), "项目页里没有电脑上的项目「\(workspace)」")
        observed["homeShowsWorkspace"] = true
        shot("3-projects")

        // 3. A new conversation from the project's own page; its mode
        // behind the composer's options button.
        project.tap()
        XCTAssertTrue(element("contact-title").waitForLabel(containing: workspace, timeout: 15), "没有打开项目页")
        visible("new-options").tap()
        let picker = element("task-workspace")
        XCTAssertTrue(picker.waitForExistence(timeout: 15), "选项里没有「在哪里」")
        XCTAssertTrue(picker.waitForLabel(containing: workspace, timeout: 10), "项目页的新会话不在这个项目里：\(picker.label)")
        // Index's five modes, 确认每一步 picked.
        let modeChip = element("task-permission")
        XCTAssertTrue(modeChip.waitForExistence(timeout: 10), "选项里没有权限")
        modeChip.tap()
        for m in ["确认每一步", "自动接受编辑", "计划模式", "工作区内放行（默认）", "完全放行"] {
            XCTAssertTrue(app.buttons[m].firstMatch.waitForExistence(timeout: 5), "权限菜单里没有「\(m)」")
        }
        shot("3b-mode-menu")
        app.buttons["确认每一步"].firstMatch.tap()
        XCTAssertTrue(modeChip.waitForLabel(containing: "确认每一步", timeout: 10), "选的模式没显示在选项里")
        observed["modeNew"] = "ask"
        element("new-options-done").tap()
        visible("composer").tap()
        visible("composer").typeText(prompt)
        visible("composer-send").tap()

        let allow = element("approval-allow")
        XCTAssertTrue(allow.waitForExistence(timeout: 120), "审批没有到手机上")
        observed["approvalShown"] = true
        shot("4-approval")
        allow.tap()

        // 4. The reply after the command ran.
        let replies = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", reply))
        XCTAssertTrue(replies.firstMatch.waitForExistence(timeout: 120), "批准后没有看到回复")
        XCTAssertFalse(element("approval-allow").exists, "审批卡片没有消失")
        observed["replyShown"] = true
        XCTAssertFalse(element("task-alert").exists, "正在看的会话不应被本轮完成提醒遮住")
        shot("5-reply")

        // Attachments, voice, and visuals stay within one tap on a real link.
        visible("composer-tools").tap()
        XCTAssertTrue(visible("voice-button").isHittable)
        XCTAssertTrue(visible("visual-menu").isHittable)
        XCTAssertTrue(app.buttons["文件"].firstMatch.isHittable)
        shot("5a-tools")
        visible("composer-tools").tap()

        // 5. A follow-up from the composer gets a second reply. 对话's own
        // composer stays in the tree under the conversation: use the one on
        // screen.
        XCTAssertTrue(visible("composer").waitForExistence(timeout: 15))
        visible("composer").tap()
        visible("composer").typeText("谢谢，再确认一次")
        visible("composer-send").tap()
        let second = expectation(for: NSPredicate(format: "count >= 2"), evaluatedWith: replies)
        wait(for: [second], timeout: 120)
        observed["followUpReplies"] = replies.count
        shot("6-follow-up")

        // 5b. The conversation's mode, on its page under the header:
        // 完全放行 asks once more (cancelled here); 计划模式 stays on it.
        let modeButton = element("mode-button")
        openInfo(showing: modeButton)
        XCTAssertTrue(modeButton.waitForExistence(timeout: 15), "会话信息里没有权限")
        XCTAssertTrue(modeButton.waitForLabel(containing: "确认每一步", timeout: 10), "权限不是任务的模式：\(modeButton.label)")
        shot("6a-conversation-info")
        modeButton.tap()
        app.buttons["完全放行"].firstMatch.tap()
        XCTAssertTrue(element("mode-full-confirm").waitForExistence(timeout: 10), "选完全放行没有再确认")
        shot("6b-full-confirm")
        // Cancelled: an action sheet's 取消, or, where iOS shows the
        // confirmation as a popover by the button (iOS 26 on), which has no
        // cancel button, a tap outside it.
        if app.buttons["取消"].exists {
            app.buttons["取消"].firstMatch.tap()
        } else if app.buttons["Cancel"].exists {
            app.buttons["Cancel"].firstMatch.tap()
        } else {
            app.otherElements["PopoverDismissRegion"].firstMatch.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2)).tap()
        }
        // Over the conversation's info sheet the region may lie off the
        // sheet: tap the sheet's empty header instead.
        if !element("mode-full-confirm").waitForNonExistence(timeout: 3) {
            element("info-done").coordinate(withNormalizedOffset: CGVector(dx: -2.5, dy: 0.5)).tap()
        }
        XCTAssertTrue(element("mode-full-confirm").waitForNonExistence(timeout: 10), "再确认没有关掉")
        XCTAssertTrue(modeButton.waitForLabel(containing: "确认每一步", timeout: 5), "取消后模式变了：\(modeButton.label)")
        observed["fullAsked"] = true
        modeButton.tap()
        app.buttons["计划模式"].firstMatch.tap()
        XCTAssertTrue(modeButton.waitForLabel(containing: "计划模式", timeout: 10), "改成计划模式没生效：\(modeButton.label)")
        element("info-done").tap()
        // Reopened, the sheet still names the mode picked.
        func modeOnSheet(_ name: String) -> Bool {
            openInfo(showing: modeButton)
            let ok = modeButton.waitForExistence(timeout: 15) && modeButton.waitForLabel(containing: name, timeout: 30)
            element("info-done").tap()
            return ok
        }
        XCTAssertTrue(modeOnSheet("计划模式"), "会话信息里没显示计划模式：\(modeButton.label)")
        shot("6c-plan-mode")

        // 5c. In plan mode the plan comes as a question; approved, the
        // task goes on in 自动接受编辑.
        visible("composer").tap()
        visible("composer").typeText(env["ALCOVE_PLAN_PROMPT"] ?? "先出个方案")
        visible("composer-send").tap()
        let answer = app.buttons["回答"].firstMatch
        XCTAssertTrue(answer.waitForExistence(timeout: 120), "计划没有以问题到手机上")
        answer.tap()
        XCTAssertTrue(element("question-detail").waitForExistence(timeout: 15), "问题里没有计划")
        XCTAssertTrue(app.staticTexts["改动"].exists, "计划的标题没渲染")
        XCTAssertFalse(app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "## ")).firstMatch.exists, "计划按 Markdown 原文显示")
        XCTAssertTrue(app.staticTexts["提交计划"].exists, "对话里交计划的那一步没显示成「提交计划」")
        shot("6d-plan-question")
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "开始做，自动接受编辑")).firstMatch.tap()
        app.buttons["提交"].firstMatch.tap()
        let switched = element("mode-switch")
        XCTAssertTrue(switched.waitForExistence(timeout: 60), "批准后对话里没有切换的一行")
        observed["modeSwitchLine"] = switched.label
        shot("6e-plan-approved")
        XCTAssertTrue(modeOnSheet("自动接受编辑"), "批准后会话信息里的模式没跟着变：\(modeButton.label)")
        observed["modeAfterPlan"] = "accept-edits"

        // 5d. 待办 lists the conversation among what ended or runs; 消息
        // shows it as Index's latest.
        tab("待办")
        let filter = app.segmentedControls.firstMatch
        XCTAssertTrue(filter.waitForExistence(timeout: 10), "待办没有分类")
        // Still running after the plan, or ended by now.
        let listed = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", workspace)).firstMatch
        filter.buttons.element(boundBy: 2).tap()
        if !listed.waitForExistence(timeout: 5) { filter.buttons.element(boundBy: 1).tap() }
        XCTAssertTrue(listed.waitForExistence(timeout: 15), "待办里没有这个会话")
        shot("6f-inbox-ended")
        tab("消息")
        XCTAssertTrue(element("agent-index").waitForLabel(containing: workspace, timeout: 10), "消息页的 Index 没显示最新的会话")
        shot("6g-messages")

        // 6. A project in a new folder, next to the desktop's projects.
        let place = env["ALCOVE_PLACE"] ?? ""
        let newProject = env["ALCOVE_NEW_PROJECT"] ?? "手机建的项目"
        let renamed = env["ALCOVE_RENAMED"] ?? "改名后的项目"
        let removed = env["ALCOVE_REMOVE"] ?? "待移除的项目"
        tab("项目")
        element("projects-new-project").tap()
        let placeRow = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", place)).firstMatch
        XCTAssertTrue(placeRow.waitForExistence(timeout: 30), "新建项目里没有「常用位置」\(place)")
        shot("7-new-project")
        placeRow.tap()
        XCTAssertTrue(element("dir-phone-ws").waitForExistence(timeout: 15), "没有列出项目所在文件夹里的文件夹")
        element("project-new-folder").tap()
        // The field is found by its alert: iOS 27 drops identifiers set on
        // a text field inside an alert.
        let nameField = app.alerts["新建文件夹"].textFields.firstMatch
        XCTAssertTrue(nameField.waitForExistence(timeout: 10))
        nameField.typeText(newProject)
        app.alerts.buttons["新建"].tap()
        let made = app.buttons.matching(NSPredicate(format: "label == %@", newProject)).firstMatch
        XCTAssertTrue(made.waitForExistence(timeout: 30), "新建的项目没出现在项目页")
        observed["projectCreated"] = newProject
        shot("8-project-made")

        // 7. Rename the project the task ran in, from 项目.
        tab("项目")
        let row = app.buttons.matching(NSPredicate(format: "label == %@", workspace)).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 15))
        row.press(forDuration: 1.0)
        app.buttons["改名…"].tap()
        let renameField = app.alerts["给项目改名"].textFields.firstMatch
        XCTAssertTrue(renameField.waitForExistence(timeout: 10))
        renameField.clearAndType(renamed)
        // The keyboard can come up late and move the alert under the tap:
        // tap again while it is still there.
        let renameAlert = app.alerts["给项目改名"]
        for _ in 0..<3 where renameAlert.exists {
            renameAlert.buttons["保存"].tap()
            _ = renameAlert.waitForNonExistence(timeout: 3)
        }
        XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label == %@", renamed)).firstMatch.waitForExistence(timeout: 15), "改名没有显示")
        observed["projectRenamed"] = renamed

        // 8. How the desktop runs: model, effort and context over the
        // composer, compaction in 设置.
        let runModel = env["ALCOVE_RUN_MODEL"] ?? "deepseek-v4-pro"
        let runContext = Int(env["ALCOVE_RUN_CONTEXT"] ?? "") ?? 128000
        // Behind 消息's composer, as for any new conversation.
        tab("消息")
        visible("new-options").tap()
        let chip = element("run-chip")
        XCTAssertTrue(chip.waitForExistence(timeout: 15), "输入框下面没有模型")
        chip.tap()
        let modelRow = element("run-model-\(runModel)")
        XCTAssertTrue(modelRow.waitForExistence(timeout: 15), "模型面板里没有 \(runModel)")
        shot("9-run-sheet")
        modelRow.tap()
        app.segmentedControls.buttons["高"].tap()
        // Menus can expose picker entries as menu items on new iOS versions.
        let size = app.descendants(matching: .any).matching(NSPredicate(format: "label == %@", "\(runContext / 1000)K")).firstMatch
        let context = element("run-context")
        context.tap()
        if !size.waitForExistence(timeout: 3), context.isHittable { context.tap() }
        shot("9a-context-menu")
        XCTAssertTrue(size.waitForExistence(timeout: 5))
        size.tap()
        XCTAssertTrue(element("run-context").waitForLabel(containing: "\(runContext / 1000)K", timeout: 10))
        shot("10-run-picked")
        element("run-done").tap()
        XCTAssertTrue(chip.waitForLabel(containing: runModel, timeout: 10), "输入框下面的模型没有变")
        observed["model"] = runModel
        observed["effort"] = "high"
        observed["context"] = runContext
        element("new-options-done").tap()
        // 设置 is under 我.
        element("open-me").tap()
        XCTAssertTrue(element("me-settings").waitForExistence(timeout: 10), "「我」里没有设置")
        shot("10b-me")
        element("me-settings").tap()
        openPage("computer")
        let compaction = element("settings-compaction")
        XCTAssertTrue(compaction.waitForExistence(timeout: 10))
        compaction.switches.firstMatch.exists ? compaction.switches.firstMatch.tap() : compaction.tap()
        XCTAssertFalse(element("settings-threshold").waitForExistence(timeout: 3), "关掉自动压缩后还显示压缩时机")
        observed["compactionOff"] = true

        // 9. Remove a project from the settings page.
        app.navigationBars.buttons.element(boundBy: 0).tap()
        openPage("projects")
        let menu = element("project-menu-\(removed)")
        XCTAssertTrue(menu.waitForExistence(timeout: 10))
        menu.tap()
        app.buttons["移除项目"].firstMatch.tap()
        // The confirmation: an action sheet, or a popover from iOS 26 on.
        let confirm = element("project-remove-confirm")
        XCTAssertTrue(confirm.waitForExistence(timeout: 10), "移除项目没有再确认")
        confirm.tap()
        let gone = expectation(for: NSPredicate(format: "exists == false"), evaluatedWith: menu)
        wait(for: [gone], timeout: 30)
        observed["projectRemoved"] = removed
        shot("11-settings-after")

        try write(observed)
    }

    /// Goes to a tab, first back out of a conversation, where the tab bar
    /// steps aside.
    private func tab(_ name: String) {
        let button = app.tabBars.buttons[name]
        for _ in 0..<4 where !button.isHittable {
            let back = app.navigationBars.buttons.element(boundBy: 0)
            guard back.exists else { break }
            back.tap()
            _ = button.waitForExistence(timeout: 2)
        }
        XCTAssertTrue(button.waitForExistence(timeout: 10), "没有「\(name)」页签")
        button.tap()
    }

    /// The element with an identifier that is on screen, where a page
    /// under the one shown has one too.
    private func visible(_ id: String) -> XCUIElement {
        let all = app.descendants(matching: .any).matching(identifier: id)
        _ = all.firstMatch.waitForExistence(timeout: 10)
        return all.allElementsBoundByIndex.last { $0.isHittable } ?? all.firstMatch
    }

    private func element(_ id: String) -> XCUIElement {
        app.descendants(matching: .any).matching(identifier: id).firstMatch
    }

    private func shot(_ name: String) {
        let png = XCUIScreen.main.screenshot().pngRepresentation
        let a = XCTAttachment(data: png, uniformTypeIdentifier: "public.png")
        a.name = name
        a.lifetime = .keepAlways
        add(a)
        if let out { try? png.write(to: out.appendingPathComponent("\(name).png")) }
    }

    private func write(_ observed: [String: Any]) throws {
        guard let out else { return }
        let data = try JSONSerialization.data(withJSONObject: observed, options: [.prettyPrinted, .sortedKeys])
        try data.write(to: out.appendingPathComponent("observed.json"))
    }
}

private extension XCUIElement {
    func clearAndType(_ text: String) {
        tap()
        if let current = value as? String, !current.isEmpty {
            typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: current.count))
        }
        typeText(text)
    }

    func waitForLabel(containing text: String, timeout: TimeInterval) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if label.contains(text) { return true }
            RunLoop.current.run(until: Date().addingTimeInterval(0.2))
        }
        return false
    }
}
