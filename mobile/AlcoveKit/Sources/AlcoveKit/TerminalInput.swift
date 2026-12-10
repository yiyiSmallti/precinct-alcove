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

/// The bytes the keys of a terminal send that a phone keyboard has no key
/// for. Cursor keys are sent in their normal-mode form (CSI), which shells,
/// readline and the TUIs Alcove runs accept in either cursor mode.
public enum TerminalKey: String, CaseIterable, Sendable {
    case escape, tab, enter, backspace
    case up, down, left, right
    case home, end, pageUp, pageDown

    public var bytes: Data {
        switch self {
        case .escape: return Data([0x1b])
        case .tab: return Data([0x09])
        case .enter: return Data([0x0d])
        case .backspace: return Data([0x7f])
        case .up: return Data("\u{1b}[A".utf8)
        case .down: return Data("\u{1b}[B".utf8)
        case .right: return Data("\u{1b}[C".utf8)
        case .left: return Data("\u{1b}[D".utf8)
        case .home: return Data("\u{1b}[H".utf8)
        case .end: return Data("\u{1b}[F".utf8)
        case .pageUp: return Data("\u{1b}[5~".utf8)
        case .pageDown: return Data("\u{1b}[6~".utf8)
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

    /// Text typed on the phone as a terminal gets it: line breaks become
    /// Enter (CR), as a keyboard's Return key sends it.
    public static func text(_ s: String) -> Data {
        Data(s.replacingOccurrences(of: "\r\n", with: "\r").replacingOccurrences(of: "\n", with: "\r").utf8)
    }
}
