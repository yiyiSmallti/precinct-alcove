@_exported import AlcoveShared
import Foundation

/// Keeps the few items used last. One let go of can still be found while
/// something else holds it (a page on screen), so there is never a second
/// copy of it.
public struct RecentShelf<Item: AnyObject> {
    private final class Loose {
        weak var item: Item?
        init(_ item: Item) { self.item = item }
    }

    private let limit: Int
    private var recent: [(id: String, item: Item)] = []
    private var known: [String: Loose] = [:]

    public init(limit: Int) { self.limit = limit }

    public subscript(id: String) -> Item? { known[id]?.item }

    public var all: [Item] { known.values.compactMap(\.item) }

    /// Puts item first in line, or back there when used again.
    public mutating func use(_ item: Item, id: String) {
        recent.removeAll { $0.id == id }
        recent.append((id, item))
        known[id] = Loose(item)
    }

    /// Lets go of those used longest ago, down to the limit; never of one
    /// that must stay.
    public mutating func trim(keeping mustStay: (Item) -> Bool = { _ in false }) {
        var extra = recent.count - limit
        if extra > 0 {
            recent.removeAll { entry in
                guard extra > 0, !mustStay(entry.item) else { return false }
                extra -= 1
                return true
            }
        }
        known = known.filter { $0.value.item != nil }
    }

    public mutating func remove(where gone: (Item) -> Bool) {
        recent.removeAll { gone($0.item) }
        known = known.filter { $0.value.item.map { !gone($0) } ?? false }
    }

    public mutating func removeAll() {
        recent = []
        known = [:]
    }
}
