import Foundation

/// A terminal cell color: default, ANSI 16/256 palette index, or 24-bit RGB.
public enum TerminalColor: Equatable, Sendable, Hashable {
    case `default`
    case indexed(UInt8)
    case rgb(UInt8, UInt8, UInt8)
}

/// Visual attributes of one terminal cell (SGR).
public struct TerminalStyle: Equatable, Sendable, Hashable {
    public var fg: TerminalColor = .default
    public var bg: TerminalColor = .default
    public var bold = false
    public var faint = false
    public var italic = false
    public var underline = false
    public var inverse = false
    public var strikethrough = false

    public static let plain = TerminalStyle()

    public init() {}
}

/// How the terminal's cursor is drawn on the phone.
public enum TerminalCursor: String, CaseIterable, Sendable {
    case hidden, block, underline
}

/// A contiguous run of text sharing one TerminalStyle on a row.
public struct TerminalSpan: Equatable, Sendable {
    public var text: String
    public var style: TerminalStyle

    public init(text: String, style: TerminalStyle) {
        self.text = text
        self.style = style
    }
}

/// One rendered row (scrollback or active screen), already grouped into styled spans.
public struct TerminalLine: Equatable, Sendable {
    public var spans: [TerminalSpan]
    public var text: String

    public init(spans: [TerminalSpan], text: String) {
        self.spans = spans
        self.text = text
    }
}

/// A read-only VT100/ANSI screen and scrollback emulator for MyGo terminal.Mirror
/// frames and saved history.vt scrollback (ADR 0014 phase 3).
/// Not thread-safe: feed frames from one thread/actor.
public final class TerminalScreen {
    private struct Cell: Equatable {
        var text: String = " "
        var style: TerminalStyle = .plain
        var continuation = false
    }

    private enum ParseState {
        case ground
        case escape
        case escapeIntermediate
        case csi
        case osc
        case oscEscape
        case stringSkip       // APC / DCS / PM / SOS
        case stringSkipEscape
    }

    public private(set) var cols: Int
    public private(set) var rows: Int
    public private(set) var cursorRow = 0
    public private(set) var cursorCol = 0
    public private(set) var cursorVisible = true
    public private(set) var inAltScreen = false
    /// The modes the program set that change what keys send: DECCKM
    /// (cursor keys in application mode), bracketed paste (2004) and the
    /// Kitty keyboard protocol's flags.
    public var keyModes: TerminalKeyModes {
        TerminalKeyModes(appCursorKeys: appCursorKeys, bracketedPaste: bracketedPaste, kittyFlags: kittyFlags)
    }
    private var appCursorKeys = false
    private var bracketedPaste = false
    private var kittyFlags = 0
    private var kittyStack: [Int] = []

    private var grid: [[Cell]]
    private var scrollback: [[Cell]] = []
    private let maxScrollback: Int

    private var savedMainGrid: [[Cell]]?
    private var savedMainCursor: (row: Int, col: Int, style: TerminalStyle, pendingWrap: Bool)?
    private var savedCursor: (row: Int, col: Int, style: TerminalStyle)?

    private var style: TerminalStyle = .plain
    private var pendingWrap = false
    private var autoWrap = true
    private var scrollTop = 0
    private var scrollBottom: Int

    private var state: ParseState = .ground
    private var csiBuf: [UInt8] = []
    private var utf8Buf: [UInt8] = []
    private var utf8Expected = 0

    public init(cols: Int = 80, rows: Int = 24, maxScrollback: Int = 2000) {
        let c = max(cols, 1)
        let r = max(rows, 1)
        self.cols = c
        self.rows = r
        self.maxScrollback = maxScrollback
        self.scrollBottom = r - 1
        self.grid = Self.makeGrid(cols: c, rows: r)
    }

    private static func makeRow(cols: Int) -> [Cell] {
        Array(repeating: Cell(), count: cols)
    }

    private static func makeGrid(cols: Int, rows: Int) -> [[Cell]] {
        Array(repeating: makeRow(cols: cols), count: rows)
    }

    /// Resizes the active viewport (Mirror restarts the screen on resize).
    public func resize(cols newCols: Int, rows newRows: Int) {
        let c = max(newCols, 1)
        let r = max(newRows, 1)
        guard c != cols || r != rows else { return }
        cols = c
        rows = r
        scrollTop = 0
        scrollBottom = r - 1
        pendingWrap = false
        var next = Self.makeGrid(cols: c, rows: r)
        for y in 0..<min(r, grid.count) {
            for x in 0..<min(c, grid[y].count) {
                next[y][x] = grid[y][x]
            }
        }
        grid = next
        cursorRow = min(cursorRow, r - 1)
        cursorCol = min(cursorCol, c - 1)
    }

    /// Feeds raw VT bytes (an incremental Mirror frame or history.vt).
    public func feed(_ data: Data) {
        for byte in data {
            feedByte(byte)
        }
    }

    /// All visible lines: scrollback + screen on the main buffer, or the
    /// active screen on the alternate buffer.
    public var lines: [TerminalLine] {
        let rawRows = inAltScreen ? grid : (scrollback + grid)
        return rawRows.map { Self.renderLine($0) }
    }

    /// The same with the cursor drawn where the program has it, unless the
    /// program hid it.
    public func lines(cursor: TerminalCursor) -> [TerminalLine] {
        var out = lines
        guard cursor != .hidden, cursorVisible, cursorRow < grid.count else { return out }
        var row = grid[cursorRow]
        var x = min(cursorCol, row.count - 1)
        if x > 0, row[x].continuation { x -= 1 }
        if cursor == .block { row[x].style.inverse.toggle() } else { row[x].style.underline = true }
        out[out.count - grid.count + cursorRow] = Self.renderLine(row)
        return out
    }

    /// Active screen lines only (without scrollback).
    public var screenLines: [TerminalLine] {
        grid.map { Self.renderLine($0) }
    }

    /// Plain text of scrollback + screen, trailing empty lines trimmed.
    public var plainText: String {
        var ls = lines.map(\.text)
        while let last = ls.last, last.isEmpty { ls.removeLast() }
        return ls.joined(separator: "\n")
    }

    /// Plain text of the active screen only, trailing empty lines trimmed.
    public var screenText: String {
        var ls = screenLines.map(\.text)
        while let last = ls.last, last.isEmpty { ls.removeLast() }
        return ls.joined(separator: "\n")
    }

    // MARK: - Byte & Escape Parser

    private func feedByte(_ b: UInt8) {
        if state == .ground, utf8Expected > 0 {
            if b & 0xC0 == 0x80 {
                utf8Buf.append(b)
                if utf8Buf.count == utf8Expected {
                    let s = String(decoding: utf8Buf, as: UTF8.self)
                    utf8Buf.removeAll(keepingCapacity: true)
                    utf8Expected = 0
                    for scalar in s.unicodeScalars { putScalar(scalar) }
                }
                return
            } else {
                // Broken UTF-8 sequence: flush replacement and handle this byte.
                utf8Buf.removeAll(keepingCapacity: true)
                utf8Expected = 0
            }
        }

        switch state {
        case .ground:
            switch b {
            case 0x1B: // ESC
                state = .escape
            case 0x0D: // CR
                cursorCol = 0
                pendingWrap = false
            case 0x0A, 0x0B, 0x0C: // LF / VT / FF
                lineFeed()
            case 0x08: // BS
                pendingWrap = false
                if cursorCol > 0 { cursorCol -= 1 }
            case 0x09: // TAB
                pendingWrap = false
                let nextTab = ((cursorCol / 8) + 1) * 8
                cursorCol = min(nextTab, cols - 1)
            case 0x07, 0x00, 0x0E, 0x0F: // BEL, NUL, SO, SI
                break
            case 0x20...0x7E:
                putScalar(UnicodeScalar(b))
            case 0xC0...0xDF:
                utf8Buf = [b]; utf8Expected = 2
            case 0xE0...0xEF:
                utf8Buf = [b]; utf8Expected = 3
            case 0xF0...0xF7:
                utf8Buf = [b]; utf8Expected = 4
            default:
                break
            }

        case .escape:
            switch b {
            case 0x5B: // '[' CSI
                csiBuf.removeAll(keepingCapacity: true)
                state = .csi
            case 0x5D: // ']' OSC
                state = .osc
            case 0x5F, 0x50, 0x5E, 0x58: // '_' APC, 'P' DCS, '^' PM, 'X' SOS
                state = .stringSkip
            case 0x20...0x2F: // Intermediate bytes like '(' for charset
                state = .escapeIntermediate
            case 0x37: // '7' DECSC
                savedCursor = (cursorRow, cursorCol, style)
                state = .ground
            case 0x38: // '8' DECRC
                if let s = savedCursor {
                    cursorRow = min(s.row, rows - 1)
                    cursorCol = min(s.col, cols - 1)
                    style = s.style
                    pendingWrap = false
                }
                state = .ground
            case 0x44: // 'D' IND
                lineFeed()
                state = .ground
            case 0x45: // 'E' NEL
                cursorCol = 0
                lineFeed()
                state = .ground
            case 0x4D: // 'M' RI
                reverseIndex()
                state = .ground
            case 0x63: // 'c' RIS (full reset)
                fullReset()
                state = .ground
            default:
                state = .ground
            }

        case .escapeIntermediate:
            if b >= 0x30 { state = .ground }

        case .csi:
            if b == 0x1B {
                state = .escape
            } else if b >= 0x40 && b <= 0x7E {
                let raw = String(decoding: csiBuf, as: UTF8.self)
                csiBuf.removeAll(keepingCapacity: true)
                state = .ground
                handleCSI(raw, final: b)
            } else if b >= 0x20 && b <= 0x3F {
                if csiBuf.count < 256 { csiBuf.append(b) }
            }

        case .osc:
            if b == 0x07 { // BEL
                state = .ground
            } else if b == 0x1B {
                state = .oscEscape
            }

        case .oscEscape:
            if b == 0x5C { // '\' ST
                state = .ground
            } else if b == 0x1B {
                state = .oscEscape
            } else {
                state = .osc
            }

        case .stringSkip:
            if b == 0x1B { state = .stringSkipEscape }

        case .stringSkipEscape:
            if b == 0x5C { // '\' ST
                state = .ground
            } else if b == 0x1B {
                state = .stringSkipEscape
            } else {
                state = .stringSkip
            }
        }
    }

    // MARK: - Character Placement

    private func putScalar(_ scalar: UnicodeScalar) {
        let w = Self.displayWidth(scalar)
        if w == 0 {
            // Combining mark / variation selector / ZWJ: attach to previous cell.
            let targetCol: Int
            if pendingWrap {
                targetCol = cols - 1
            } else if cursorCol > 0 {
                targetCol = cursorCol - 1
            } else {
                return
            }
            var c = targetCol
            if grid[cursorRow][c].continuation, c > 0 { c -= 1 }
            grid[cursorRow][c].text.unicodeScalars.append(scalar)
            return
        }

        if pendingWrap {
            if autoWrap {
                cursorCol = 0
                lineFeed()
            }
            pendingWrap = false
        }

        if w == 2, cursorCol == cols - 1 {
            if autoWrap {
                // Wide character doesn't fit in the last column: blank it and wrap.
                grid[cursorRow][cursorCol] = Cell(text: " ", style: style, continuation: false)
                cursorCol = 0
                lineFeed()
            } else {
                return
            }
        }

        // Overwriting the second half of an existing wide cell clears its head.
        if grid[cursorRow][cursorCol].continuation, cursorCol > 0 {
            grid[cursorRow][cursorCol - 1] = Cell(text: " ", style: grid[cursorRow][cursorCol - 1].style, continuation: false)
        }
        // Overwriting the head of an existing wide cell clears its continuation.
        if cursorCol + 1 < cols, grid[cursorRow][cursorCol + 1].continuation {
            grid[cursorRow][cursorCol + 1] = Cell(text: " ", style: grid[cursorRow][cursorCol + 1].style, continuation: false)
        }

        grid[cursorRow][cursorCol] = Cell(text: String(scalar), style: style, continuation: false)
        if w == 2, cursorCol + 1 < cols {
            if cursorCol + 2 < cols, grid[cursorRow][cursorCol + 2].continuation {
                grid[cursorRow][cursorCol + 2] = Cell(text: " ", style: grid[cursorRow][cursorCol + 2].style, continuation: false)
            }
            grid[cursorRow][cursorCol + 1] = Cell(text: "", style: style, continuation: true)
            if cursorCol + 2 >= cols {
                cursorCol = cols - 1
                pendingWrap = true
            } else {
                cursorCol += 2
            }
        } else {
            if cursorCol + 1 >= cols {
                pendingWrap = true
            } else {
                cursorCol += 1
            }
        }
    }

    // MARK: - Scrolling & Screen Operations

    private func lineFeed() {
        pendingWrap = false
        if cursorRow == scrollBottom {
            scrollUp(1)
        } else if cursorRow < rows - 1 {
            cursorRow += 1
        }
    }

    private func reverseIndex() {
        pendingWrap = false
        if cursorRow == scrollTop {
            scrollDown(1)
        } else if cursorRow > 0 {
            cursorRow -= 1
        }
    }

    private func scrollUp(_ count: Int) {
        let n = max(1, min(count, scrollBottom - scrollTop + 1))
        for _ in 0..<n {
            let popped = grid.remove(at: scrollTop)
            if !inAltScreen && scrollTop == 0 && scrollBottom == rows - 1 {
                scrollback.append(popped)
                if scrollback.count > maxScrollback {
                    scrollback.removeFirst(scrollback.count - maxScrollback)
                }
            }
            grid.insert(Self.makeRow(cols: cols), at: scrollBottom)
        }
    }

    private func scrollDown(_ count: Int) {
        let n = max(1, min(count, scrollBottom - scrollTop + 1))
        for _ in 0..<n {
            grid.remove(at: scrollBottom)
            grid.insert(Self.makeRow(cols: cols), at: scrollTop)
        }
    }

    private func enterAltScreen() {
        guard !inAltScreen else { return }
        savedMainGrid = grid
        savedMainCursor = (cursorRow, cursorCol, style, pendingWrap)
        inAltScreen = true
        grid = Self.makeGrid(cols: cols, rows: rows)
        cursorRow = 0
        cursorCol = 0
        pendingWrap = false
        scrollTop = 0
        scrollBottom = rows - 1
    }

    private func leaveAltScreen() {
        guard inAltScreen else { return }
        inAltScreen = false
        if let saved = savedMainGrid {
            grid = Self.makeGrid(cols: cols, rows: rows)
            for y in 0..<min(rows, saved.count) {
                for x in 0..<min(cols, saved[y].count) {
                    grid[y][x] = saved[y][x]
                }
            }
            savedMainGrid = nil
        }
        if let cur = savedMainCursor {
            cursorRow = min(cur.row, rows - 1)
            cursorCol = min(cur.col, cols - 1)
            style = cur.style
            pendingWrap = cur.pendingWrap
            savedMainCursor = nil
        }
        scrollTop = 0
        scrollBottom = rows - 1
    }

    private func fullReset() {
        inAltScreen = false
        savedMainGrid = nil
        savedMainCursor = nil
        savedCursor = nil
        grid = Self.makeGrid(cols: cols, rows: rows)
        scrollback = []
        cursorRow = 0
        cursorCol = 0
        style = .plain
        pendingWrap = false
        autoWrap = true
        cursorVisible = true
        scrollTop = 0
        scrollBottom = rows - 1
        appCursorKeys = false
        bracketedPaste = false
        kittyFlags = 0
        kittyStack = []
    }

    private func kittyKeyboard(_ op: Character, _ args: String) {
        let ps = args.split(separator: ";", omittingEmptySubsequences: false).map { Int($0) }
        let a = ps.first.flatMap { $0 }
        switch op {
        case "=":
            let flags = a ?? 0
            switch ps.count > 1 ? (ps[1] ?? 1) : 1 {
            case 2: kittyFlags |= flags
            case 3: kittyFlags &= ~flags
            default: kittyFlags = flags
            }
        case ">":
            if kittyStack.count < 64 { kittyStack.append(kittyFlags) }
            kittyFlags = a ?? 0
        case "<":
            for _ in 0..<max(1, a ?? 1) {
                guard let f = kittyStack.popLast() else { kittyFlags = 0; break }
                kittyFlags = f
            }
        default:
            break
        }
    }

    // MARK: - CSI Dispatch

    private func handleCSI(_ raw: String, final: UInt8) {
        let priv = raw.hasPrefix("?")
        let clean = priv ? String(raw.dropFirst()) : raw
        // Prefixed CSI ('>' '<' '='): only the Kitty keyboard protocol's
        // flags are kept (CSI = flags ; how u, CSI > flags u, CSI < n u);
        // the rest (DA2, modifyOtherKeys, ...) is ignored.
        if !priv, let first = clean.first, first == ">" || first == "<" || first == "=" {
            if final == 0x75 { kittyKeyboard(first, String(clean.dropFirst())) }
            return
        }
        let parts = clean.isEmpty ? [] : clean.split(separator: ";", omittingEmptySubsequences: false).map(String.init)
        func param(_ i: Int, default def: Int) -> Int {
            guard i < parts.count, !parts[i].isEmpty else { return def }
            let head = parts[i].split(separator: ":").first.map(String.init) ?? ""
            return Int(head) ?? def
        }

        if priv {
            let set = final == 0x68 // 'h'
            let reset = final == 0x6C // 'l'
            guard set || reset else { return }
            for p in parts {
                guard let code = Int(p) else { continue }
                switch code {
                case 1049, 47, 1047:
                    if set { enterAltScreen() } else { leaveAltScreen() }
                case 25:
                    cursorVisible = set
                case 1:
                    appCursorKeys = set
                case 2004:
                    bracketedPaste = set
                case 7:
                    autoWrap = set
                default:
                    break
                }
            }
            return
        }

        switch final {
        case 0x48, 0x66: // 'H', 'f' CUP
            let r = max(1, param(0, default: 1)) - 1
            let c = max(1, param(1, default: 1)) - 1
            cursorRow = min(r, rows - 1)
            cursorCol = min(c, cols - 1)
            pendingWrap = false

        case 0x41: // 'A' CUU
            cursorRow = max(0, cursorRow - max(1, param(0, default: 1)))
            pendingWrap = false
        case 0x42: // 'B' CUD
            cursorRow = min(rows - 1, cursorRow + max(1, param(0, default: 1)))
            pendingWrap = false
        case 0x43: // 'C' CUF
            cursorCol = min(cols - 1, cursorCol + max(1, param(0, default: 1)))
            pendingWrap = false
        case 0x44: // 'D' CUB
            cursorCol = max(0, cursorCol - max(1, param(0, default: 1)))
            pendingWrap = false
        case 0x45: // 'E' CNL
            cursorRow = min(rows - 1, cursorRow + max(1, param(0, default: 1)))
            cursorCol = 0
            pendingWrap = false
        case 0x46: // 'F' CPL
            cursorRow = max(0, cursorRow - max(1, param(0, default: 1)))
            cursorCol = 0
            pendingWrap = false
        case 0x47: // 'G' CHA
            cursorCol = min(cols - 1, max(0, param(0, default: 1) - 1))
            pendingWrap = false
        case 0x64: // 'd' VPA
            cursorRow = min(rows - 1, max(0, param(0, default: 1) - 1))
            pendingWrap = false

        case 0x4A: // 'J' ED
            let mode = param(0, default: 0)
            let blank = Cell(text: " ", style: style, continuation: false)
            switch mode {
            case 0: // cursor to end
                for x in cursorCol..<cols { grid[cursorRow][x] = blank }
                for y in (cursorRow + 1)..<rows { grid[y] = Array(repeating: blank, count: cols) }
            case 1: // start to cursor
                for y in 0..<cursorRow { grid[y] = Array(repeating: blank, count: cols) }
                for x in 0...cursorCol { grid[cursorRow][x] = blank }
            case 2: // entire screen
                for y in 0..<rows { grid[y] = Array(repeating: blank, count: cols) }
            case 3: // clear scrollback
                scrollback.removeAll(keepingCapacity: false)
            default:
                break
            }

        case 0x4B: // 'K' EL
            let mode = param(0, default: 0)
            let blank = Cell(text: " ", style: style, continuation: false)
            switch mode {
            case 0:
                for x in cursorCol..<cols { grid[cursorRow][x] = blank }
            case 1:
                for x in 0...cursorCol { grid[cursorRow][x] = blank }
            case 2:
                grid[cursorRow] = Array(repeating: blank, count: cols)
            default:
                break
            }

        case 0x4C: // 'L' IL (insert lines)
            let n = max(1, min(param(0, default: 1), scrollBottom - cursorRow + 1))
            if cursorRow >= scrollTop && cursorRow <= scrollBottom {
                for _ in 0..<n {
                    grid.remove(at: scrollBottom)
                    grid.insert(Self.makeRow(cols: cols), at: cursorRow)
                }
            }
        case 0x4D: // 'M' DL (delete lines)
            let n = max(1, min(param(0, default: 1), scrollBottom - cursorRow + 1))
            if cursorRow >= scrollTop && cursorRow <= scrollBottom {
                for _ in 0..<n {
                    grid.remove(at: cursorRow)
                    grid.insert(Self.makeRow(cols: cols), at: scrollBottom)
                }
            }
        case 0x50: // 'P' DCH (delete chars)
            let n = max(1, min(param(0, default: 1), cols - cursorCol))
            grid[cursorRow].removeSubrange(cursorCol..<(cursorCol + n))
            grid[cursorRow].append(contentsOf: Array(repeating: Cell(), count: n))
        case 0x40: // '@' ICH (insert chars)
            let n = max(1, min(param(0, default: 1), cols - cursorCol))
            grid[cursorRow].insert(contentsOf: Array(repeating: Cell(), count: n), at: cursorCol)
            grid[cursorRow].removeLast(n)
        case 0x58: // 'X' ECH (erase chars)
            let n = max(1, min(param(0, default: 1), cols - cursorCol))
            let blank = Cell(text: " ", style: style, continuation: false)
            for x in cursorCol..<(cursorCol + n) { grid[cursorRow][x] = blank }
        case 0x53: // 'S' SU
            scrollUp(max(1, param(0, default: 1)))
        case 0x54: // 'T' SD
            scrollDown(max(1, param(0, default: 1)))
        case 0x72: // 'r' DECSTBM
            let top = max(1, param(0, default: 1)) - 1
            let bot = min(rows, param(1, default: rows)) - 1
            if top < bot {
                scrollTop = top
                scrollBottom = bot
                cursorRow = 0
                cursorCol = 0
                pendingWrap = false
            }
        case 0x73: // 's' SCOSC
            savedCursor = (cursorRow, cursorCol, style)
        case 0x75: // 'u' SCORC
            if let s = savedCursor {
                cursorRow = min(s.row, rows - 1)
                cursorCol = min(s.col, cols - 1)
                style = s.style
                pendingWrap = false
            }
        case 0x6D: // 'm' SGR
            applySGR(parts)
        default:
            break
        }
    }

    private func applySGR(_ parts: [String]) {
        if parts.isEmpty {
            style = .plain
            return
        }
        var i = 0
        while i < parts.count {
            let token = parts[i]
            if token.contains(":") {
                // Colon-separated subparameters (e.g. 38:2::r:g:b, 38:5:n, 4:3, 4:0).
                let subs = token.split(separator: ":", omittingEmptySubsequences: false).map { Int($0) }
                let head = subs.first ?? 0
                switch head {
                case 4:
                    let sub = subs.count > 1 ? (subs[1] ?? 1) : 1
                    style.underline = sub != 0
                case 38, 48:
                    let isFG = head == 38
                    let mode = subs.count > 1 ? (subs[1] ?? -1) : -1
                    if mode == 5, subs.count >= 3, let idx = subs[2] {
                        let c = TerminalColor.indexed(UInt8(clamping: idx))
                        if isFG { style.fg = c } else { style.bg = c }
                    } else if mode == 2 {
                        // Either 38:2:r:g:b (5 parts) or 38:2:colorspace:r:g:b (6+ parts).
                        let base = subs.count >= 6 ? 3 : 2
                        if subs.count >= base + 3, let r = subs[base], let g = subs[base + 1], let b = subs[base + 2] {
                            let c = TerminalColor.rgb(UInt8(clamping: r), UInt8(clamping: g), UInt8(clamping: b))
                            if isFG { style.fg = c } else { style.bg = c }
                        }
                    }
                default:
                    break
                }
                i += 1
                continue
            }

            let code = Int(token) ?? 0
            switch code {
            case 0: style = .plain
            case 1: style.bold = true
            case 2: style.faint = true
            case 3: style.italic = true
            case 4: style.underline = true
            case 7: style.inverse = true
            case 9: style.strikethrough = true
            case 22: style.bold = false; style.faint = false
            case 23: style.italic = false
            case 24: style.underline = false
            case 27: style.inverse = false
            case 29: style.strikethrough = false
            case 30...37: style.fg = .indexed(UInt8(code - 30))
            case 39: style.fg = .default
            case 40...47: style.bg = .indexed(UInt8(code - 40))
            case 49: style.bg = .default
            case 90...97: style.fg = .indexed(UInt8(code - 90 + 8))
            case 100...107: style.bg = .indexed(UInt8(code - 100 + 8))
            case 38, 48:
                let isFG = code == 38
                if i + 1 < parts.count, let mode = Int(parts[i + 1]) {
                    if mode == 5, i + 2 < parts.count, let idx = Int(parts[i + 2]) {
                        let c = TerminalColor.indexed(UInt8(clamping: idx))
                        if isFG { style.fg = c } else { style.bg = c }
                        i += 2
                    } else if mode == 2, i + 4 < parts.count,
                              let r = Int(parts[i + 2]), let g = Int(parts[i + 3]), let b = Int(parts[i + 4]) {
                        let c = TerminalColor.rgb(UInt8(clamping: r), UInt8(clamping: g), UInt8(clamping: b))
                        if isFG { style.fg = c } else { style.bg = c }
                        i += 4
                    }
                }
            default:
                break
            }
            i += 1
        }
    }

    // MARK: - Line Rendering & Unicode Width

    private static func renderLine(_ row: [Cell]) -> TerminalLine {
        // Trim trailing plain spaces (keep cells that carry a background or inverse style).
        var end = row.count
        while end > 0 {
            let cell = row[end - 1]
            if cell.continuation { break }
            if cell.text == " ", cell.style.bg == .default, !cell.style.inverse, !cell.style.underline, !cell.style.strikethrough {
                end -= 1
            } else {
                break
            }
        }
        var spans: [TerminalSpan] = []
        var plain = ""
        var curText = ""
        var curStyle: TerminalStyle?
        for x in 0..<end {
            let cell = row[x]
            if cell.continuation { continue }
            plain += cell.text
            if let st = curStyle, st == cell.style {
                curText += cell.text
            } else {
                if let st = curStyle, !curText.isEmpty {
                    spans.append(TerminalSpan(text: curText, style: st))
                }
                curText = cell.text
                curStyle = cell.style
            }
        }
        if let st = curStyle, !curText.isEmpty {
            spans.append(TerminalSpan(text: curText, style: st))
        }
        // Trim plain text's trailing whitespace too (styled background spaces aren't text).
        while plain.last == " " { plain.removeLast() }
        return TerminalLine(spans: spans, text: plain)
    }

    private static func displayWidth(_ s: UnicodeScalar) -> Int {
        let v = s.value
        if v < 0x20 || (v >= 0x7F && v < 0xA0) { return 0 }
        // Combining marks, ZWJ, variation selectors.
        if (0x0300...0x036F).contains(v) || (0x1AB0...0x1AFF).contains(v) || (0x1DC0...0x1DFF).contains(v)
            || (0x20D0...0x20FF).contains(v) || (0xFE00...0xFE0F).contains(v) || (0xFE20...0xFE2F).contains(v)
            || v == 0x200D || v == 0x200B || (0xE0100...0xE01EF).contains(v) {
            return 0
        }
        // East Asian Wide / Fullwidth and common emoji blocks.
        if (0x1100...0x115F).contains(v) || v == 0x2329 || v == 0x232A
            || (0x2E80...0x303E).contains(v) || (0x3040...0xA4CF).contains(v)
            || (0xAC00...0xD7A3).contains(v) || (0xF900...0xFAFF).contains(v)
            || (0xFE10...0xFE19).contains(v) || (0xFE30...0xFE6F).contains(v)
            || (0xFF00...0xFF60).contains(v) || (0xFFE0...0xFFE6).contains(v)
            || (0x1F300...0x1FAFF).contains(v) || (0x20000...0x3FFFD).contains(v) {
            return 2
        }
        return 1
    }
}
