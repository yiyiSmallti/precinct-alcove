import Foundation

/// Pipe tables within a Markdown block. Call only outside fenced code.
public struct MarkdownTable: Equatable, Sendable {
    public let rows: [[String]]

    public init?(lines: [Substring], start: Int) {
        guard lines.indices.contains(start), start + 1 < lines.count,
              lines[start].contains("|"), lines[start + 1].contains("|") else { return nil }
        let header = Self.cells(lines[start])
        let divider = Self.cells(lines[start + 1])
        guard !header.isEmpty, header.count == divider.count,
              divider.allSatisfy({ cell in
                  var rule = cell[...]
                  if rule.first == ":" { rule = rule.dropFirst() }
                  if rule.last == ":" { rule = rule.dropLast() }
                  return !rule.isEmpty && rule.allSatisfy { $0 == "-" }
              }) else { return nil }
        var result = [header]
        for line in lines.dropFirst(start + 2) {
            guard line.contains("|"), !line.trimmingCharacters(in: .whitespaces).hasPrefix("```") else { break }
            let fields = Self.cells(line)
            guard fields.count == header.count else { break }
            result.append(fields)
        }
        rows = result
    }

    private static func cells(_ line: Substring) -> [String] {
        var s = line.trimmingCharacters(in: .whitespaces)[...]
        if s.first == "|" { s = s.dropFirst() }
        var fields: [String] = []
        var field = ""
        var ticks = 0
        while let ch = s.popFirst() {
            if ch == "\\", let next = s.popFirst() {
                if next != "|" { field.append(ch) }
                field.append(next)
            } else if ch == "`" {
                let count = 1 + s.prefix(while: { $0 == ch }).count
                s = s.dropFirst(count - 1)
                if ticks == 0 { ticks = count } else if ticks == count { ticks = 0 }
                field += String(repeating: ch, count: count)
            } else if ch == "|" && ticks == 0 {
                fields.append(field.trimmingCharacters(in: .whitespaces))
                field = ""
            } else {
                field.append(ch)
            }
        }
        if !field.isEmpty { fields.append(field.trimmingCharacters(in: .whitespaces)) }
        return fields
    }
}
