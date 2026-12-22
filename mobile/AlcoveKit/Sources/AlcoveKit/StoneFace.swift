import Foundation

/// A bot's stone avatar specification, matching desktop's `internal/core/stoneface`.
/// `bot.json`'s `avatar` field names one as `"stone:<shape>/<colour>"` or a legacy
/// `"builtin:<name>"`; bots without one get a deterministic stone from their id.
public struct StoneFace: Equatable, Hashable, Sendable {
    public static let prefix = "stone:"
    /// The same stone, drawn flat in the desktop window.
    public static let flatPrefix = "flat:"

    public enum Shape: String, CaseIterable, Sendable {
        case pebble
        case boulder
        case block
        case crystal
        case peak
        case drop

        public var eyeY: Double {
            switch self {
            case .pebble: return 0.56
            case .boulder: return 0.55
            case .block: return 0.56
            case .crystal: return 0.52
            case .peak: return 0.62
            case .drop: return 0.62
            }
        }
    }

    public enum Colour: String, CaseIterable, Sendable {
        case granite
        case obsidian
        case jade
        case aqua
        case lapis
        case amethyst
        case rose
        case amber
        case ochre

        public var rgb: (r: UInt8, g: UInt8, b: UInt8) {
            switch self {
            case .granite:  return (0x9a, 0xa1, 0xab)
            case .obsidian: return (0x45, 0x4a, 0x5a)
            case .jade:     return (0x3f, 0xb3, 0x82)
            case .aqua:     return (0x42, 0xb4, 0xdc)
            case .lapis:    return (0x45, 0x63, 0xd6)
            case .amethyst: return (0x9a, 0x6c, 0xdb)
            case .rose:     return (0xf0, 0x8a, 0xa8)
            case .amber:    return (0xf2, 0xa6, 0x33)
            case .ochre:    return (0xd4, 0x6a, 0x43)
            }
        }
    }

    public var shape: Shape
    public var colour: Colour

    public init(shape: Shape, colour: Colour) {
        self.shape = shape
        self.colour = colour
    }

    public static let index = StoneFace(shape: .pebble, colour: .amber)

    private static let legacy: [String: StoneFace] = [
        "mason": StoneFace(shape: .block, colour: .granite),
        "loom":  StoneFace(shape: .crystal, colour: .amethyst),
        "sky":   StoneFace(shape: .pebble, colour: .aqua),
        "sage":  StoneFace(shape: .boulder, colour: .jade),
        "ink":   StoneFace(shape: .peak, colour: .obsidian),
        "amber": StoneFace(shape: .drop, colour: .amber),
        "rose":  StoneFace(shape: .pebble, colour: .rose),
        "night": StoneFace(shape: .crystal, colour: .lapis),
    ]

    /// Parses `"stone:<shape>/<colour>"` or legacy `"builtin:<name>"` / `"<name>"`.
    public static func parse(_ avatar: String?) -> StoneFace? {
        guard let raw = avatar?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return nil
        }
        if let named = [prefix, flatPrefix].first(where: { raw.hasPrefix($0) }) {
            let rest = raw.dropFirst(named.count)
            let parts = rest.split(separator: "/", maxSplits: 1)
            guard parts.count == 2,
                  let sh = Shape(rawValue: String(parts[0])),
                  let co = Colour(rawValue: String(parts[1])) else {
                return nil
            }
            return StoneFace(shape: sh, colour: co)
        }
        let key = raw.hasPrefix("builtin:") ? String(raw.dropFirst("builtin:".count)) : raw
        return legacy[key]
    }

    /// Deterministic stone for a bot id, identical to Go's `stoneface.ForID`.
    public static func forID(_ id: String) -> StoneFace {
        let stripped = id.hasPrefix("org:") ? String(id.dropFirst("org:".count)) : id
        if stripped == "code" { return legacy["mason"]! }
        if stripped == "maker" { return legacy["loom"]! }
        let n = fnv1a32(id)
        let shapes = Shape.allCases
        let colours = Colour.allCases
        let sh = shapes[Int(n % UInt32(shapes.count))]
        let co = colours[Int((n / 7) % UInt32(colours.count))]
        return StoneFace(shape: sh, colour: co)
    }

    /// Resolves a bot's stone face: parsed `avatar` if recognized, else `forID(id)`.
    public static func resolve(avatar: String?, id: String) -> StoneFace {
        if let f = parse(avatar) { return f }
        if id == "index" { return .index }
        return forID(id)
    }

    private static func fnv1a32(_ s: String) -> UInt32 {
        var h: UInt32 = 2166136261
        for b in s.utf8 {
            h ^= UInt32(b)
            h = h &* 16777619
        }
        return h
    }
}
