import XCTest
@testable import AlcoveKit

final class StoneFaceTests: XCTestCase {
    func testParseStoneAndLegacy() {
        XCTAssertEqual(StoneFace.parse("stone:crystal/amethyst"), StoneFace(shape: .crystal, colour: .amethyst))
        XCTAssertEqual(StoneFace.parse("builtin:mason"), StoneFace(shape: .block, colour: .granite))
        XCTAssertEqual(StoneFace.parse("builtin:loom"), StoneFace(shape: .crystal, colour: .amethyst))
        XCTAssertEqual(StoneFace.parse("mason"), StoneFace(shape: .block, colour: .granite))
        XCTAssertNil(StoneFace.parse("stone:unknown/amber"))
        XCTAssertNil(StoneFace.parse(""))
        XCTAssertNil(StoneFace.parse(nil))
    }

    func testForIDMatchesDesktop() {
        XCTAssertEqual(StoneFace.forID("code"), StoneFace(shape: .block, colour: .granite))
        XCTAssertEqual(StoneFace.forID("org:code"), StoneFace(shape: .block, colour: .granite))
        XCTAssertEqual(StoneFace.forID("maker"), StoneFace(shape: .crystal, colour: .amethyst))
        XCTAssertEqual(StoneFace.forID("org:maker"), StoneFace(shape: .crystal, colour: .amethyst))

        // Deterministic across calls for custom bot ids.
        let a = StoneFace.forID("daily-helper")
        let b = StoneFace.forID("daily-helper")
        XCTAssertEqual(a, b)
    }

    func testResolvePrefersAvatarThenID() {
        XCTAssertEqual(StoneFace.resolve(avatar: "builtin:mason", id: "code"), StoneFace(shape: .block, colour: .granite))
        XCTAssertEqual(StoneFace.resolve(avatar: "stone:drop/jade", id: "code"), StoneFace(shape: .drop, colour: .jade))
        XCTAssertEqual(StoneFace.resolve(avatar: nil, id: "org:maker"), StoneFace(shape: .crystal, colour: .amethyst))
        XCTAssertEqual(StoneFace.resolve(avatar: nil, id: "index"), StoneFace.index)
    }
}
