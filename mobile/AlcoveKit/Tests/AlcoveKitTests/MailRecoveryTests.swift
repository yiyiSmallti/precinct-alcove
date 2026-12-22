import XCTest
@testable import AlcoveKit

final class MailRecoveryTests: XCTestCase {
    private var folder: URL!
    private var url: URL { folder.appendingPathComponent("messages.plist") }
    private let key = Data(repeating: 1, count: 32)

    override func setUp() {
        folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    }

    override func tearDown() { try? FileManager.default.removeItem(at: folder) }

    private func address(_ desktop: String, _ session: String) -> ChatAddress {
        ChatAddress(desktop: desktop, publicKey: key, workspace: "w", session: session)
    }

    private func record(_ id: UUID) -> URL { folder.appendingPathComponent(id.uuidString + ".mail") }

    private func saved() async throws -> MessageOutbox {
        let archive = MailArchive(url: url)
        var box = try await archive.load()
        box.enqueue(ChatDraft("first"), at: address("a", "1"), defaultPermission: Permission.ask)
        box.enqueue(ChatDraft("second"), at: address("a", "2"), defaultPermission: Permission.ask)
        box.save(ChatDraft("draft"), at: address("a", "3"))
        try await archive.write(box, revision: 1)
        return box
    }

    func testDamagedRecordCostsOnlyItself() async throws {
        let box = try await saved()
        try Data("damaged".utf8).write(to: record(box.queue[0].id))

        let archive = MailArchive(url: url)
        var restored = try await archive.load()
        var damaged = await archive.damaged
        XCTAssertTrue(damaged)
        XCTAssertEqual(restored.queue.map(\.draft.text), ["second"])
        XCTAssertEqual(restored.drafts, box.drafts)

        // Still usable, and the damaged file outlives the next write.
        restored.enqueue(ChatDraft("third"), at: address("a", "1"), defaultPermission: Permission.ask)
        try await archive.write(restored, revision: 1)
        let again = MailArchive(url: url)
        let reread = try await again.load()
        XCTAssertEqual(reread.queue.map(\.draft.text), ["second", "third"])
        damaged = await again.damaged
        XCTAssertTrue(damaged)

        try await again.discardDamaged()
        let clean = MailArchive(url: url)
        _ = try await clean.load()
        damaged = await clean.damaged
        XCTAssertFalse(damaged)
    }

    func testDamagedManifestKeepsMessages() async throws {
        let box = try await saved()
        try Data("damaged".utf8).write(to: url)
        let archive = MailArchive(url: url)
        let restored = try await archive.load()
        XCTAssertEqual(Set(restored.queue.map(\.id)), Set(box.queue.map(\.id)))
        XCTAssertTrue(restored.queue.allSatisfy(\.paused))
        let damaged = await archive.damaged
        XCTAssertTrue(damaged)
        try await archive.write(restored, revision: 1)
        let reread = try await MailArchive(url: url).load()
        XCTAssertEqual(Set(reread.queue.map(\.id)), Set(box.queue.map(\.id)))
    }

    /// A locked phone refuses the files. That is not damage.
    func testUnreachableRecordIsLeftAloneAndRetried() async throws {
        let box = try await saved()
        let file = record(box.queue[0].id)
        try FileManager.default.setAttributes([.posixPermissions: 0], ofItemAtPath: file.path)
        let archive = MailArchive(url: url)
        do { _ = try await archive.load(); XCTFail("unreadable file accepted") } catch {}
        let damaged = await archive.damaged
        XCTAssertFalse(damaged)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: file.path)
        let restored = try await archive.load()
        XCTAssertEqual(restored.queue.map(\.id), box.queue.map(\.id))
        XCTAssertEqual(restored.drafts, box.drafts)
    }

    func testLateDraftJoinsWhatWasTyped() {
        var box = MessageOutbox()
        let a = address("a", "1")
        let file = ChatFile(name: "a", data: Data([1]))
        XCTAssertEqual(box.draft(for: a, adding: ChatDraft("typed")), ChatDraft("typed"))
        box.save(ChatDraft("saved", files: [file]), at: a)
        XCTAssertEqual(box.draft(for: a, adding: ChatDraft()), ChatDraft("saved", files: [file]))
        XCTAssertEqual(box.draft(for: a, adding: ChatDraft("typed")), ChatDraft("saved\n\ntyped", files: [file]))
    }

    /// Pairing a second computer must not stop the first one's queue, and
    /// the question outlives the page (and the app) that asked it.
    func testPairingReviewHoldsOnlyItsComputerUntilAnswered() throws {
        let suite = "pairing-" + UUID().uuidString
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        var review = PairingReview(defaults: defaults)
        XCTAssertFalse(review.holds("a"))
        review.begin("b")
        XCTAssertTrue(review.holds("b"))
        XCTAssertFalse(review.holds("a"))
        review = PairingReview(defaults: defaults)
        XCTAssertTrue(review.holds("b"))
        review.forget("a")
        XCTAssertTrue(review.holds("b"))
        review.forget("b")
        XCTAssertNil(PairingReview(defaults: defaults).desktop)
        review.begin("b")
        review.finish()
        XCTAssertFalse(review.holds("b"))
        XCTAssertNil(PairingReview(defaults: defaults).desktop)
    }
}
