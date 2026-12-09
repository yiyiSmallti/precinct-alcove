import Foundation

/// Which saved transcript a conversation takes, when loads of it overlap
/// and snapshots are pushed meanwhile. Each load gets a token; the answer
/// of a load another started after it is dropped, whenever it comes (an
/// older answer coming last would put back what the newer one replaced).
/// A snapshot replaces what is shown only when it is at least as new (its
/// seq), except right after a reconnect, when the desktop may have
/// restarted and counts afresh.
public struct TranscriptLoadGate: Sendable {
    private var latest = 0
    private var forceNext = false

    public init() {}

    /// A load starts; keep the token for its answer.
    public mutating func begin() -> Int {
        latest += 1
        return latest
    }

    /// Whether the load of token is still the newest one.
    public func current(_ token: Int) -> Bool { token == latest }

    /// Reconnected: the next snapshot replaces what is shown whatever its seq.
    public mutating func resetForReload() { forceNext = true }

    /// The answer of the load of token, with a snapshot of seq (nil when
    /// none was saved), over what is shown up to shown: nil when another
    /// load superseded it, else whether the snapshot replaces what is shown.
    public mutating func answer(_ token: Int, seq: Int?, shown: Int) -> Bool? {
        guard current(token) else { return nil }
        return take(seq: seq, shown: shown)
    }

    /// A pushed snapshot of seq over what is shown up to shown (empty: nothing
    /// shown yet): whether it replaces what is shown.
    public mutating func pushed(seq: Int, shown: Int, empty: Bool) -> Bool {
        take(seq: seq, shown: shown) || empty
    }

    private mutating func take(seq: Int?, shown: Int) -> Bool {
        guard let seq else {
            forceNext = false
            return false
        }
        let force = forceNext
        forceNext = false
        return force || seq >= shown
    }
}
