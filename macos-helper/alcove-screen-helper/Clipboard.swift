import AppKit

// The clipboard as plain text, for the viewer who asked for it. Nothing here
// watches it, and its text is never logged.

/// As much text as goes over at once, in UTF-8 bytes.
let clipboardLimit = 256 << 10

struct ClipboardText {
    var text = ""
    var truncated = false
    /// A password manager asked for this not to be read or kept.
    var concealed = false
}

private let privateTypes: Set<String> = ["org.nspasteboard.ConcealedType", "org.nspasteboard.TransientType"]

func readClipboard(_ board: NSPasteboard) -> ClipboardText {
    let types = (board.types ?? []) + (board.pasteboardItems ?? []).flatMap(\.types)
    if types.contains(where: { privateTypes.contains($0.rawValue) }) {
        return ClipboardText(concealed: true)
    }
    guard let text = board.string(forType: .string) else { return ClipboardText() }
    let kept = clipped(text, to: clipboardLimit)
    return ClipboardText(text: kept, truncated: kept.utf8.count < text.utf8.count)
}

func writeClipboard(_ text: String, to board: NSPasteboard) -> Bool {
    board.clearContents()
    return board.setString(text, forType: .string)
}

/// The longest start of text within limit bytes that splits no code point.
func clipped(_ text: String, to limit: Int) -> String {
    let bytes = Array(text.utf8.prefix(limit + 1))
    if bytes.count <= limit { return text }
    var end = limit
    while end > 0, bytes[end] & 0xC0 == 0x80 { end -= 1 }
    return String(decoding: bytes[..<end], as: UTF8.self)
}
