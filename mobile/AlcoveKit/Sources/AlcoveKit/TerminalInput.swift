import Foundation

/// Sends one terminal session's input in the order it was typed. The desktop
/// answers each request on its own, so two inputs in flight at once could
/// reach the program swapped; this sends one at a time, and whatever is
/// typed while one is on its way goes next, joined into a single send.
public actor TerminalInputQueue {
    public typealias Send = @Sendable (Data) async throws -> Void

    private let send: Send
    private var pending = Data()
    private var running = false
    /// Called with the error of a send that failed; the bytes it carried
    /// and those queued behind it are dropped, as keys typed into a
    /// terminal that went away are.
    private let onError: @Sendable (Error) -> Void

    public init(send: @escaping Send, onError: @escaping @Sendable (Error) -> Void = { _ in }) {
        self.send = send
        self.onError = onError
    }

    /// Queues data to be sent after everything queued before it.
    public func enqueue(_ data: Data) {
        guard !data.isEmpty else { return }
        pending.append(data)
        guard !running else { return }
        running = true
        Task { await drain() }
    }

    /// Waits until everything queued so far has been sent (or dropped).
    public func flush() async {
        guard running else { return }
        await withCheckedContinuation { idle.append($0) }
    }

    private var idle: [CheckedContinuation<Void, Never>] = []

    private func drain() async {
        while !pending.isEmpty {
            let batch = pending
            pending = Data()
            do {
                try await send(batch)
            } catch {
                pending = Data()
                onError(error)
            }
        }
        running = false
        let waiting = idle
        idle = []
        for c in waiting { c.resume() }
    }
}

/// What the program running in a terminal asked keys to send, as the
/// phone's copy of the screen learns it from the desktop's frames.
public struct TerminalKeyModes: Equatable, Sendable {
    /// DECCKM: cursor keys send ESC O A rather than ESC [ A.
    public var appCursorKeys = false
    /// Mode 2004: pasted text comes between ESC [200~ and ESC [201~.
    public var bracketedPaste = false
    /// The Kitty keyboard protocol's flags; 1 (disambiguate) makes Esc and
    /// keys with Ctrl or Alt send CSI ... u.
    public var kittyFlags = 0

    public init(appCursorKeys: Bool = false, bracketedPaste: Bool = false, kittyFlags: Int = 0) {
        self.appCursorKeys = appCursorKeys
        self.bracketedPaste = bracketedPaste
        self.kittyFlags = kittyFlags
    }

    var disambiguate: Bool { kittyFlags & 1 != 0 }
}

/// Modifier keys held with a key, as xterm numbers them (1 + the sum).
public struct TerminalModifiers: OptionSet, Sendable, Hashable {
    public let rawValue: Int
    public init(rawValue: Int) { self.rawValue = rawValue }
    public static let shift = TerminalModifiers(rawValue: 1)
    public static let alt = TerminalModifiers(rawValue: 2)
    public static let ctrl = TerminalModifiers(rawValue: 4)

    var param: Int { 1 + rawValue }
}

/// The keys of a terminal that a phone keyboard has no key for.
public enum TerminalKey: String, CaseIterable, Sendable {
    case escape, tab, enter, backspace
    case up, down, left, right
    case home, end, pageUp, pageDown

    /// What the key sends with no modifier and the modes a terminal starts in.
    public var bytes: Data { encode() }

    /// What the key sends with mods held, under modes.
    public func encode(_ mods: TerminalModifiers = [], _ modes: TerminalKeyModes = TerminalKeyModes()) -> Data {
        let esc = "\u{1b}"
        func csiKey(_ final: String) -> Data {
            if mods.isEmpty {
                return Data((modes.appCursorKeys ? esc + "O" : esc + "[").appending(final).utf8)
            }
            return Data("\(esc)[1;\(mods.param)\(final)".utf8)
        }
        func tilde(_ n: Int) -> Data {
            Data((mods.isEmpty ? "\(esc)[\(n)~" : "\(esc)[\(n);\(mods.param)~").utf8)
        }
        func kitty(_ code: Int) -> Data {
            Data((mods.isEmpty ? "\(esc)[\(code)u" : "\(esc)[\(code);\(mods.param)u").utf8)
        }
        let altPrefix = mods.contains(.alt) ? Data([0x1b]) : Data()
        switch self {
        case .up: return csiKey("A")
        case .down: return csiKey("B")
        case .right: return csiKey("C")
        case .left: return csiKey("D")
        case .home: return csiKey("H")
        case .end: return csiKey("F")
        case .pageUp: return tilde(5)
        case .pageDown: return tilde(6)
        case .escape:
            return modes.disambiguate ? kitty(27) : altPrefix + Data([0x1b])
        case .tab:
            if modes.disambiguate, !mods.subtracting(.shift).isEmpty { return kitty(9) }
            return mods.contains(.shift) ? Data("\(esc)[Z".utf8) : altPrefix + Data([0x09])
        case .enter:
            if modes.disambiguate, !mods.isEmpty { return kitty(13) }
            return altPrefix + Data([0x0d])
        case .backspace:
            if modes.disambiguate, !mods.isEmpty { return kitty(127) }
            return altPrefix + Data([mods.contains(.ctrl) ? 0x08 : 0x7f])
        }
    }

    /// The byte Ctrl and a letter (or one of @[\]^_ and ?) send: ^C is
    /// 0x03. nil for anything else.
    public static func control(_ c: Character) -> Data? {
        guard let a = c.uppercased().unicodeScalars.first, c.unicodeScalars.count == 1 else { return nil }
        switch a.value {
        case 0x40...0x5f: return Data([UInt8(a.value - 0x40)])
        case 0x3f: return Data([0x7f])
        default: return nil
        }
    }

    /// Text typed as a terminal gets it: line breaks become Enter (CR), as
    /// a keyboard's Return key sends it.
    public static func text(_ s: String) -> Data {
        Data(s.replacingOccurrences(of: "\r\n", with: "\r").replacingOccurrences(of: "\n", with: "\r").utf8)
    }

    /// Typed text with mods held: they apply to its first character (a
    /// sticky Ctrl or Alt is for the next key), the rest goes as typed.
    public static func typed(_ s: String, _ mods: TerminalModifiers = [], _ modes: TerminalKeyModes = TerminalKeyModes()) -> Data {
        guard let first = s.first, !mods.subtracting(.shift).isEmpty else { return text(s) }
        var out = character(first, mods, modes)
        out.append(text(String(s.dropFirst())))
        return out
    }

    /// One character with mods held. Ctrl turns a letter into its control
    /// byte, Alt puts ESC before it; under the Kitty protocol's
    /// disambiguate flag both send CSI code ; mods u instead.
    public static func character(_ c: Character, _ mods: TerminalModifiers, _ modes: TerminalKeyModes = TerminalKeyModes()) -> Data {
        let m = mods.subtracting(.shift)
        if c == "\r" || c == "\n" { return TerminalKey.enter.encode(m, modes) }
        guard !m.isEmpty else { return Data(String(c).utf8) }
        if modes.disambiguate, let u = c.lowercased().unicodeScalars.first, String(c).unicodeScalars.count == 1 {
            return Data("\u{1b}[\(u.value);\(m.param)u".utf8)
        }
        var out = m.contains(.alt) ? Data([0x1b]) : Data()
        if m.contains(.ctrl), let b = control(c) {
            out.append(b)
        } else {
            out.append(Data(String(c).utf8))
        }
        return out
    }

    /// Pasted text: bracketed when the program asked (so a shell does not
    /// run each line as it arrives), else as typed. ESC in it is dropped,
    /// so it cannot end the bracket early or send keys of its own.
    public static func paste(_ s: String, _ modes: TerminalKeyModes = TerminalKeyModes()) -> Data {
        let clean = s.replacingOccurrences(of: "\u{1b}", with: "")
        guard modes.bracketedPaste else { return text(clean) }
        var out = Data("\u{1b}[200~".utf8)
        out.append(text(clean))
        out.append(Data("\u{1b}[201~".utf8))
        return out
    }
}
