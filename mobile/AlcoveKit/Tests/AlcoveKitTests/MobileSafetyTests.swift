import XCTest
@testable import AlcoveKit

final class MobileSafetyTests: XCTestCase {
    private let key = Data(repeating: 1, count: 32)
    private let photo = ChatFile(name: "photo.jpg", data: Data([7, 8, 9]))

    private func address(_ runtime: String, _ permission: String? = nil) -> ChatAddress {
        ChatAddress(desktop: "mac", publicKey: key, workspace: "w", session: nil,
                    runtime: runtime, permission: permission)
    }

    func testChangingKeyCannotReceiveQueuedAttachmentsOrDraft() throws {
        var box = MessageOutbox()
        let a = address("a")
        let replacement = ChatAddress(desktop: a.desktop, publicKey: Data(repeating: 2, count: 32),
                                      workspace: "w", session: nil, runtime: "a")
        let secret = ChatDraft("private", files: [photo])
        box.enqueue(secret, at: a, defaultPermission: Permission.ask)
        box.save(secret, at: a)
        XCTAssertNil(box.next(for: "mac", publicKey: try XCTUnwrap(replacement.publicKey)))
        XCTAssertEqual(box.draft(for: replacement, switchingFrom: a, current: secret), ChatDraft())
        let message = try XCTUnwrap(box.next(for: "mac", publicKey: key))
        XCTAssertEqual(message.destination?.permission, Permission.ask)
        XCTAssertEqual(message.draft, secret)
        box.forget("mac")
        XCTAssertTrue(box.drafts.isEmpty)
        XCTAssertTrue(box.queue.isEmpty)
    }

    func testSwitchPreservesBothDraftsAndExplicitPermission() throws {
        var box = MessageOutbox()
        let a = address("a")
        let first = ChatDraft("A", files: [photo])
        let second = ChatDraft("B", files: [ChatFile(name: "B", data: Data([2]))])
        box.save(first, at: a)
        for b in [address("b"), address("a", Permission.readOnly)] {
            box.save(second, at: b)
            XCTAssertEqual(box.draft(for: a, switchingFrom: b, current: second), first)
            XCTAssertEqual(box.draft(for: b, switchingFrom: a, current: first), second)
        }
        box.enqueue(first, at: a, defaultPermission: Permission.ask)
        box.enqueue(second, at: address("a", Permission.readOnly), defaultPermission: Permission.full)
        let restored = try MessageOutbox.restore(from: PropertyListEncoder().encode(box))
        XCTAssertEqual(restored.queue.map { $0.destination?.permission }, [Permission.ask, Permission.readOnly])
    }

    func testArchiveKeepsQueuedFileAndRejectsOlderWrite() async throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: folder) }
        let url = folder.appendingPathComponent("messages.plist")
        let archive = MailArchive(url: url)
        var box = try await archive.load()
        let a = address("a")
        box.enqueue(ChatDraft("queued", files: [ChatFile(name: "large", data: Data(count: 8 << 20))]),
                    at: a, defaultPermission: Permission.ask)
        try await archive.write(box, revision: 1)
        let record = folder.appendingPathComponent(box.queue[0].id.uuidString + ".mail")
        let before = try FileManager.default.attributesOfItem(atPath: record.path)[.systemFileNumber] as? NSNumber
        XCTAssertNotNil(before)
        box.save(ChatDraft("latest", files: [photo]), at: a)
        try await archive.write(box, revision: 3)
        try await archive.write(MessageOutbox(), revision: 2)
        XCTAssertEqual(try FileManager.default.attributesOfItem(atPath: record.path)[.systemFileNumber] as? NSNumber, before)
        let restored = try await MailArchive(url: url).load()
        XCTAssertEqual(restored.drafts, box.drafts)
        XCTAssertEqual(restored.queue.first?.draft, box.queue.first?.draft)
        XCTAssertTrue(restored.queue[0].paused)
        box.forget(a.desktop)
        try await archive.write(box, revision: 4)
        XCTAssertFalse(FileManager.default.fileExists(atPath: record.path))
    }

    func testTerminalWaitAndRunningAreCountedOnce() throws {
        let json = #"""
        {"device":{"deviceId":"mac","deviceName":"Mac"},
        "runningRuntimes":[{"ID":"r","Running":["a"]}],
        "terminalSessions":[
        {"workspaceId":"w","sessionId":"a","program":"shell","alive":true,"ready":true,"status":"running"},
        {"workspaceId":"w","sessionId":"b","program":"shell","alive":true,"ready":true,"status":"running","needsTerminal":true}]}
        """#
        let snapshot = try JSONDecoder().decode(RemoteSnapshot.self, from: Data(json.utf8))
        XCTAssertEqual(DesktopSummary(snapshot).waiting, 1)
        XCTAssertEqual(DesktopSummary(snapshot).running, 2)
        XCTAssertEqual(DesktopSummary(snapshot, terminals: []).waiting, 0)
    }

    func testFailureReasonAndPathWithoutSecrets() {
        let timeout = ConnectionIssue(AlcoveError.timeout("secret"), phase: .dial, transport: .direct("secret"))
        let handshake = ConnectionIssue(AlcoveError.protocolError("secret"), phase: .handshake, transport: .punched("secret"))
        let closed = ConnectionIssue(AlcoveError.closed, phase: .connected, transport: .relay("secret"))
        XCTAssertEqual(timeout.reason, "网络超时")
        XCTAssertEqual(handshake.reason, "加密握手失败")
        XCTAssertEqual(closed.reason, "连接中断")
        XCTAssertEqual(Set([timeout.path, handshake.path, closed.path]).count, 3)
        for issue in [timeout, handshake, closed] { XCTAssertFalse(issue.message.contains("secret")) }
    }
}

extension MobileSafetyTests {
    func testLegacyArchiveIsReadableButCannotBeSentToCurrentKey() throws {
        let address: [String: Any] = ["desktop": "mac", "workspace": "w"]
        let draft: [String: Any] = ["text": "old", "files": [["name": "secret", "data": Data([42])]]]
        let id = UUID()
        let message: [String: Any] = ["id": id.uuidString, "address": address, "draft": draft, "paused": false]
        let data = try PropertyListSerialization.data(fromPropertyList: ["drafts": [address, draft], "queue": [message]],
                                                      format: .binary, options: 0)
        var box = try MessageOutbox.restore(from: data)
        XCTAssertEqual(box.drafts.values.first?.text, "old")
        XCTAssertEqual(box.queue.first?.draft.files.first?.data, Data([42]))
        box.pause(id, false)
        XCTAssertNil(box.next(for: "mac", publicKey: key))
        XCTAssertNil(box.queue.first?.destination)
    }

    func testEnglishConnectionAndForgetPrompts() throws {
        let mobile = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent()
        let file = mobile.appendingPathComponent("ios/AlcoveMobile/en.lproj/Localizable.strings")
        let english = try XCTUnwrap(try PropertyListSerialization.propertyList(from: Data(contentsOf: file), format: nil)
                                    as? [String: String])
        for key in ["正在连接远程桌面…", "无法建立远程桌面连接", "重试连接",
                    "高速中继不可用", "直连和打洞未成功，高速中继不可用。请检查电脑端配置后重试。",
                    "忘记「%@」？", "加密握手失败", "网络超时", "连接中断", "中继连接中断"] {
            let value = try XCTUnwrap(english[key], key)
            XCTAssertFalse(value.isEmpty)
            XCTAssertNotEqual(value, key)
        }
        let warning = try XCTUnwrap(english["这会删除手机上与这台电脑相关的项目列表、离线会话、草稿、待发送消息和附件，无法恢复。电脑仍会信任这部手机。"])
        for term in ["project list", "offline conversations", "drafts", "queued messages", "attachments", "trust"] { XCTAssertTrue(warning.contains(term)) }
    }
}
