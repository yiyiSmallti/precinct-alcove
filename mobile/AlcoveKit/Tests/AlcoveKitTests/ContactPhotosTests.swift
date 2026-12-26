import XCTest
@testable import AlcoveKit

final class ContactPhotosTests: XCTestCase {
    private func bot(_ id: String, _ avatar: String? = nil, source: String = "self") -> BotSummary {
        BotSummary(id: id, name: "Contact", avatar: avatar, source: source, home: "desktop", status: "online")
    }

    func testDesktopPortraitAndProgramBadge() {
        XCTAssertEqual(bot("index").portraitKey, "id:index")
        XCTAssertEqual(bot("org:maker").portraitKey, "plush:amethyst")
        XCTAssertEqual(bot("code", "builtin:loom").portraitKey, "plush:amethyst")
        XCTAssertEqual(bot("helper", "stone:peak/rose").portraitKey, "plush:rose")
        XCTAssertEqual(bot("helper", "bloub:plush/nexo").portraitKey, "bloub:plush/nexo")
        XCTAssertEqual(bot("helper", "invalid").portraitKey, "plush:" + StoneFace.forID("helper").colour.rawValue)
        let agent = bot("claude", "flat:drop/jade", source: "local-agent")
        XCTAssertEqual(agent.portraitKey, "flat:drop/jade")
        XCTAssertEqual(agent.localAgentID, "claude")
        XCTAssertEqual(bot("alternate", "agent:codex", source: "local-agent").portraitKey, "agent:codex")
        XCTAssertNil(bot("codex", "agent:codex").localAgentID)
    }

    func testThumbnailLifetime() throws {
        var saved = bot("helper")
        saved.avatarTag = "first"
        saved.avatarPNG = "AQID"
        var tooLarge = bot("oversized")
        tooLarge.avatarTag = "big"
        tooLarge.avatarPNG = String(repeating: "x", count: 56_001)
        let photos = ContactPhotos([saved, tooLarge])
        XCTAssertEqual(photos.tags, ["helper": "first"])

        var next = [bot("helper"), bot("helper"), bot("helper"), bot("other"), bot("helper")]
        next[0].avatarTag = "first"
        next[1].avatarTag = "first"
        next[1].home = "another"
        next[2].avatarTag = "second"
        next[3].avatarTag = "first"
        photos.restore(into: &next)
        XCTAssertEqual(next.map(\.avatarPNG), ["AQID", nil, nil, nil, nil])
        XCTAssertEqual(try JSONDecoder().decode(BotSummary.self, from: JSONEncoder().encode(saved)), saved)
        XCTAssertEqual(try JSONDecoder().decode(BotSummary.self, from: JSONEncoder().encode(bot("helper"))).avatarPNG, nil)
    }
}
