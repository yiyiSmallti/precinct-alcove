import Foundation

/// The computer whose safety number the user has yet to compare. It is kept
/// on disk, so the question comes back however its page went away, and it
/// holds back the mail of that computer only.
public struct PairingReview {
    private static let key = "pairing.review"
    private let defaults: UserDefaults
    public private(set) var desktop: String?

    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        desktop = defaults.string(forKey: Self.key)
    }

    public mutating func begin(_ id: String) { set(id) }
    public mutating func finish() { set(nil) }
    public mutating func forget(_ id: String) { if desktop == id { set(nil) } }
    public func holds(_ id: String) -> Bool { desktop == id }

    private mutating func set(_ id: String?) {
        desktop = id
        defaults.set(id, forKey: Self.key)
    }
}
