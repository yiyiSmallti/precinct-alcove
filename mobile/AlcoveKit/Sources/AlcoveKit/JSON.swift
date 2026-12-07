import Foundation

/// Any JSON value, for payloads whose shape depends on their type field
/// (runtime events) and for passing raw JSON through.
public enum JSONValue: Codable, Equatable, Sendable {
    case null
    case bool(Bool)
    case number(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    public init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if c.decodeNil() { self = .null }
        else if let b = try? c.decode(Bool.self) { self = .bool(b) }
        else if let n = try? c.decode(Double.self) { self = .number(n) }
        else if let s = try? c.decode(String.self) { self = .string(s) }
        else if let a = try? c.decode([JSONValue].self) { self = .array(a) }
        else { self = .object(try c.decode([String: JSONValue].self)) }
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .null: try c.encodeNil()
        case .bool(let b): try c.encode(b)
        case .number(let n): try c.encode(n)
        case .string(let s): try c.encode(s)
        case .array(let a): try c.encode(a)
        case .object(let o): try c.encode(o)
        }
    }

    /// Parses JSON bytes with JSONSerialization, which keeps booleans and
    /// numbers apart (CFBoolean), unlike a generic Decodable guess.
    public static func parse(_ data: Data) -> JSONValue? {
        guard let any = try? JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed]) else { return nil }
        return JSONValue(any: any)
    }

    public init(any: Any) {
        switch any {
        case is NSNull: self = .null
        case let n as NSNumber:
            if CFGetTypeID(n) == CFBooleanGetTypeID() { self = .bool(n.boolValue) } else { self = .number(n.doubleValue) }
        case let s as String: self = .string(s)
        case let a as [Any]: self = .array(a.map { JSONValue(any: $0) })
        case let o as [String: Any]: self = .object(o.mapValues { JSONValue(any: $0) })
        default: self = .null
        }
    }

    public subscript(key: String) -> JSONValue {
        if case .object(let o) = self { return o[key] ?? .null }
        return .null
    }

    public var string: String { if case .string(let s) = self { return s }; return "" }
    public var stringValue: String? { if case .string(let s) = self { return s }; return nil }
    public var double: Double? { if case .number(let n) = self { return n }; return nil }
    public var int: Int { if case .number(let n) = self { return Int(n) }; return 0 }
    public var bool: Bool { if case .bool(let b) = self { return b }; return false }
    public var array: [JSONValue] { if case .array(let a) = self { return a }; return [] }
    public var isNull: Bool { if case .null = self { return true }; return false }
    public var isObject: Bool { if case .object = self { return true }; return false }
}

/// Decoding and encoding the way Alcove's Go side writes JSON: RFC 3339
/// timestamps with optional fractional seconds; Go's zero time decodes too.
enum GoJSON {
    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.dateDecodingStrategy = .custom { dec in
            let s = try dec.singleValueContainer().decode(String.self)
            if let date = parseDate(s) { return date }
            throw DecodingError.dataCorrupted(.init(codingPath: dec.codingPath, debugDescription: "bad date \(s)"))
        }
        return d
    }()

    static let encoder: JSONEncoder = {
        let e = JSONEncoder()
        e.dateEncodingStrategy = .custom { date, enc in
            var c = enc.singleValueContainer()
            try c.encode(formatter(fractional: true).string(from: date))
        }
        return e
    }()

    static func formatter(fractional: Bool) -> ISO8601DateFormatter {
        let f = ISO8601DateFormatter()
        f.formatOptions = fractional ? [.withInternetDateTime, .withFractionalSeconds] : [.withInternetDateTime]
        return f
    }

    static func parseDate(_ s: String) -> Date? {
        if let d = formatter(fractional: false).date(from: s) { return d }
        // Go writes up to nine fractional digits; ISO8601DateFormatter reads
        // at most three, so trim the rest.
        var t = s
        if let dot = t.firstIndex(of: ".") {
            var end = t.index(after: dot)
            while end < t.endIndex, t[end].isNumber { end = t.index(after: end) }
            let digits = t[t.index(after: dot)..<end]
            if digits.count > 3 {
                t.replaceSubrange(t.index(after: dot)..<end, with: digits.prefix(3))
            }
        }
        return formatter(fractional: true).date(from: t)
    }
}

extension Date {
    /// Go's zero time.Time (year 1), which Go writes for unset timestamps.
    public var isGoZero: Bool { timeIntervalSince1970 < -62_000_000_000 }
}
