import XCTest
@testable import AlcoveKit

/// The group chat's decoding and the @ picker, as a phone sees them.
final class RoomChatTests: XCTestCase {
    /// The decoder the RPC connection reads with (Go's RFC 3339 dates).
    private let decoder = GoJSON.decoder

    private func decode(_ json: String, as type: RoomListResponse.Type = RoomListResponse.self) throws -> RoomListResponse {
        try decoder.decode(type, from: Data(json.utf8))
    }

    func testListDecodesAllFieldsAndClipsNothing() throws {
        let list = try decode(#"""
        {"rooms":[{"id":"r1","name":"评审组","goal":"发出去","members":[{"id":"bot-a","name":"写手","avatar":"bloub:pebble/jade"},{"id":"index","name":"Index","avatar":"index"}],
          "last":{"sender":"写手","text":"第一行\n第二行","at":"2026-12-25T10:00:00Z"},
          "replying":true,"paused":true,"pauseReason":"里程碑「初稿」等待主人确认","waitingPoint":"初稿",
          "activeCards":2,"queuedCards":1,"doneCards":5,"totalCards":8}]}
        """#)
        XCTAssertEqual(list.rooms.count, 1)
        let r = list.rooms[0]
        XCTAssertEqual(r.id, "r1")
        XCTAssertEqual(r.roster.map(\.name), ["写手", "Index"])
        XCTAssertEqual(r.roster.first?.mention, "@写手")
        XCTAssertTrue(r.isReplying)
        XCTAssertTrue(r.isPaused)
        XCTAssertTrue(r.isWaiting)
        XCTAssertEqual(r.waitingPoint, "初稿")
        XCTAssertEqual(r.activeCards, 2)
        XCTAssertEqual(r.queuedCards, 1)
        XCTAssertEqual(r.doneCards, 5)
        XCTAssertEqual(r.goal, "发出去")
        // A reply under way is the preview, whatever was said last.
        XCTAssertEqual(r.preview("空"), "成员正在回复")
    }

    func testListToleratesEmptyAndMissingRooms() throws {
        // An empty desktop answers [] (never null); a broken one answers
        // nothing, and the phone shows no rooms rather than failing.
        XCTAssertEqual(try decode(#"{"rooms":[]}"#).rooms, [])
        XCTAssertEqual(try decode(#"{}"#).rooms, [])
        XCTAssertEqual(try decode(#"{"rooms":null}"#).rooms, [])
    }

    func testOlderDesktopFieldsAreOptional() throws {
        // A room from a desktop with only id and name decodes; nothing is
        // paused, replying, or waiting.
        let list = try decode(#"{"rooms":[{"id":"r","name":"老群"}]}"#)
        let r = list.rooms[0]
        XCTAssertFalse(r.isPaused)
        XCTAssertFalse(r.isReplying)
        XCTAssertFalse(r.isWaiting)
        XCTAssertEqual(r.roster, [])
        XCTAssertEqual(r.preview("还没有消息"), "还没有消息")
        XCTAssertEqual(r.preview(""), "")
    }

    func testPreviewFoldsLastMessageToOneLine() throws {
        let list = try decode(#"{"rooms":[{"id":"r","name":"g","last":{"sender":"审稿","text":"第一行\n第二行"}}]}"#)
        XCTAssertEqual(list.rooms[0].preview(""), "审稿：第一行")
        let failed = try decode(#"{"rooms":[{"id":"r","name":"g","last":{"sender":"写手","text":"回复失败：x","failed":true}}]}"#)
        XCTAssertEqual(failed.rooms[0].last?.failed, true)
    }

    func testHistoryDecodesAndNeverNilPosts() throws {
        let h = try decoder.decode(RoomHistoryResponse.self, from: Data(#"""
        {"roomId":"r1","room":{"id":"r1","name":"评审组","members":[{"id":"a","name":"写手"}]},
         "posts":[{"sender":"我","text":"大家好","at":"2026-12-25T10:00:00Z"},{"sender":"写手","text":"收到","at":"2026-12-25T10:00:01Z"}],"before":12}
        """#.utf8))
        XCTAssertEqual(h.roomId, "r1")
        XCTAssertEqual(h.room.name, "评审组")
        XCTAssertEqual(h.posts.count, 2)
        XCTAssertTrue(h.posts[0].isMine)
        XCTAssertFalse(h.posts[1].isMine)
        XCTAssertEqual(h.before, 12)
        // Rows are keyed apart even when two say the same thing.
        XCTAssertNotEqual(h.posts[0].id, h.posts[1].id)
        // Missing posts and room: an empty page, not a failure.
        let bare = try decoder.decode(RoomHistoryResponse.self, from: Data(#"{"roomId":"r"}"#.utf8))
        XCTAssertEqual(bare.posts, [])
        XCTAssertEqual(bare.room.id, "")
        XCTAssertNil(bare.before)
    }

    func testMethodNotFoundIsUnsupported() {
        XCTAssertTrue(RemoteSession.isUnsupported(AlcoveError.rpc(code: -32601, message: "unknown remote method")))
        XCTAssertFalse(RemoteSession.isUnsupported(AlcoveError.rpc(code: -32602, message: "没有这个群聊")))
        XCTAssertFalse(RemoteSession.isUnsupported(AlcoveError.closed))
    }

    // MARK: @ picker

    private let members = [
        RoomMember(id: "a", name: "写手", avatar: nil),
        RoomMember(id: "b", name: "审稿", avatar: nil),
        RoomMember(id: "c", name: "Mason", avatar: nil),
    ]

    func testMentionQueryAtCaret() {
        // A bare @ at the end, a partial name, and a whole one.
        XCTAssertEqual(RoomMention.query(in: "@", caret: 1)?.start, 0)
        XCTAssertEqual(RoomMention.query(in: "请 @写", caret: 4)?.word, "写")
        XCTAssertEqual(RoomMention.query(in: "请 @写手 看", caret: 5)?.word, "写手")
        // The caret past the space after a finished mention is out of it.
        XCTAssertNil(RoomMention.query(in: "请 @写手 看", caret: 6))
        // Not in a mention: no @, the caret after the space, or an @ in a word.
        XCTAssertNil(RoomMention.query(in: "你好", caret: 2))
        XCTAssertNil(RoomMention.query(in: "@写手 看", caret: 7))
        XCTAssertNil(RoomMention.query(in: "a@b.com", caret: 7))
        XCTAssertNil(RoomMention.query(in: "@写 手", caret: 3))
    }

    func testMentionMatchesByName() {
        XCTAssertEqual(RoomMention.matches("", in: members).map(\.name), ["写手", "审稿", "Mason", "所有人"])
        XCTAssertEqual(RoomMention.matches("写", in: members).map(\.name), ["写手"])
        XCTAssertEqual(RoomMention.matches("mason", in: members).map(\.name), ["Mason"])
        XCTAssertEqual(RoomMention.matches("所", in: members).map(\.name), ["所有人"])
        XCTAssertEqual(RoomMention.matches("zzz", in: members), [])
    }

    func testMentionInsertPutsTheNameInAndMovesTheCaret() {
        let text = "请 @写 看一下"
        let q = RoomMention.query(in: text, caret: 4)!
        let out = RoomMention.insert(text, start: q.start, caret: 4, member: members[0])
        XCTAssertEqual(out.text, "请 @写手  看一下")
        XCTAssertEqual(out.caret, 6)
        // The desktop's mention grammar keeps the trailing text whole.
        XCTAssertEqual(String(Array(out.text)[out.caret...]), " 看一下")
    }

    func testUnknownMentionsAreTheOnesTheDesktopRefuses() {
        XCTAssertEqual(RoomMention.unknownMentions(in: "@写手 @没有人 看", members: members), ["没有人"])
        XCTAssertEqual(RoomMention.unknownMentions(in: "@写手 @所有人 @Mason", members: members), [])
        XCTAssertEqual(RoomMention.unknownMentions(in: "邮件 a@b.com 不算", members: members), [])
    }
}

// MARK: - second review: header, composer and the point confirmed

extension RoomChatTests {
    private func room(waiting: String? = nil, id: String? = nil, paused: Bool? = nil, members: [RoomMember]? = nil) -> RoomSummary {
        RoomSummary(id: "r", name: "评审组", members: members, replying: false, paused: paused, pauseReason: paused == true ? "主人暂停了群" : nil,
                    waitingPoint: waiting, waitingPointId: id)
    }

    /// waitingPointId rides with waitingPoint and is left out when empty.
    func testWaitingPointIDDecodes() throws {
        let list = try decode(#"{"rooms":[{"id":"r","name":"g","waitingPoint":"初稿","waitingPointId":"ms-1","paused":true}]}"#)
        XCTAssertEqual(list.rooms[0].waitingPointId, "ms-1")
        XCTAssertEqual(RoomRules.pointToConfirm(in: list.rooms[0]), "ms-1")
        // Nothing waiting: no id, however the point was named.
        let done = try decode(#"{"rooms":[{"id":"r","name":"g","paused":true}]}"#)
        XCTAssertNil(done.rooms[0].waitingPointId)
        XCTAssertNil(RoomRules.pointToConfirm(in: done.rooms[0]))
        // An older desktop sends the name without the id: confirming still
        // asks for the waiting one, by nil.
        let older = try decode(#"{"rooms":[{"id":"r","name":"g","waitingPoint":"初稿"}]}"#)
        XCTAssertNil(RoomRules.pointToConfirm(in: older.rooms[0]))
    }

    /// The header: a key point waits for 看过了，继续; the owner's pause for
    /// 继续; both together offer both; nothing offers none.
    func testWaitingHeader() {
        XCTAssertNil(RoomRules.waiting(room()))
        let point = RoomRules.waiting(room(waiting: "初稿", id: "ms-1"))
        XCTAssertEqual(point?.title, "关键节点「初稿」等你看过")
        XCTAssertEqual(point?.confirm, true)
        XCTAssertEqual(point?.resume, false)
        let pause = RoomRules.waiting(room(paused: true))
        XCTAssertEqual(pause?.title, "群已暂停")
        XCTAssertEqual(pause?.confirm, false)
        XCTAssertEqual(pause?.resume, true)
        let both = RoomRules.waiting(room(waiting: "初稿", id: "ms-1", paused: true))
        XCTAssertEqual(both?.confirm, true)
        XCTAssertEqual(both?.resume, true)
    }

    /// A refused send keeps its words in the composer; one that failed on
    /// the way hands them to a retrying bubble and frees the composer.
    func testAfterFailure() {
        let refused = RoomRules.afterFailure(refused: true)
        XCTAssertTrue(refused.composerKeeps)
        XCTAssertFalse(refused.bubbleHolds)
        let lost = RoomRules.afterFailure(refused: false)
        XCTAssertFalse(lost.composerKeeps)
        XCTAssertTrue(lost.bubbleHolds)
    }

    /// The @ picker offers everyone, as the desktop's does, beside the room.
    func testMentionChoicesIncludeEveryone() {
        let r = room(members: [RoomMember(id: "a", name: "写手"), RoomMember(id: "b", name: "审稿")])
        XCTAssertEqual(RoomRules.mentionChoices("", in: r).map(\.name), ["写手", "审稿", "所有人"])
        XCTAssertEqual(RoomRules.mentionChoices("所", in: r).map(\.name), ["所有人"])
        XCTAssertEqual(RoomRules.mentionChoices("写", in: r).map(\.mention), ["@写手"])
    }
}
