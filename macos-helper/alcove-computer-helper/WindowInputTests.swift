// Build main.swift, WindowInput.swift and this file with -D COMPUTER_INPUT_TEST.
// This runner never queries the desktop, changes focus or posts events.
#if COMPUTER_INPUT_TEST
  import AppKit

  // The in-process side of the same attributes AXUIElement reads and writes.
  struct LocalText: EditableText {
    let object: NSObject
    var ignoresWrites = false
    func value(_ key: String) -> CFTypeRef? {
      let raw = object.accessibilityAttributeValue(.init(rawValue: key))
      if key == "AXSelectedTextRange", let range = (raw as? NSValue)?.rangeValue {
        var converted = CFRange(location: range.location, length: range.length)
        return AXValueCreate(.cfRange, &converted)
      }
      return raw as CFTypeRef?
    }
    func writable(_ key: String) -> Bool {
      object.accessibilityIsAttributeSettable(.init(rawValue: key))
    }
    func attributed(_ range: CFRange) -> NSAttributedString? {
      object.accessibilityAttributeValue(
        .init(rawValue: "AXAttributedStringForRange"),
        forParameter: NSValue(range: NSRange(location: range.location, length: range.length)))
        as? NSAttributedString
    }
    func write(_ key: String, _ value: CFTypeRef) -> Bool {
      if ignoresWrites { return true }
      var value: Any = value
      var range = CFRange()
      if key == "AXSelectedTextRange" {
        guard AXValueGetValue(value as! AXValue, .cfRange, &range) else { return false }
        value = NSValue(range: NSRange(location: range.location, length: range.length))
      }
      object.accessibilitySetValue(value, forAttribute: .init(rawValue: key))
      return true
    }
  }

  // Real controls in a window that is never ordered on screen.
  func testTextInsertion() throws {
    _ = NSApplication.shared
    let window = NSWindow(
      contentRect: NSRect(x: 0, y: 0, width: 400, height: 300), styleMask: [.titled],
      backing: .buffered, defer: false)
    func host(_ view: NSView) { window.contentView!.addSubview(view) }
    let bold = NSFont.boldSystemFont(ofSize: 20)
    let document = NSMutableAttributedString(
      string: "plain bold link ", attributes: [.font: NSFont.systemFont(ofSize: 12)])
    document.addAttribute(.font, value: bold, range: NSRange(location: 6, length: 4))
    document.addAttribute(
      .link, value: URL(string: "https://example.com")!, range: NSRange(location: 11, length: 4))
    let image = NSTextAttachment()
    image.image = NSImage(size: NSSize(width: 9, height: 9))
    document.append(NSAttributedString(attachment: image))
    let body = NSTextView(frame: NSRect(x: 0, y: 100, width: 400, height: 200))
    host(body)
    let storage = body.textStorage!
    storage.setAttributedString(document)
    body.setSelectedRange(NSRange(location: 2, length: 1))

    // Inserting in a rich document changes the selection and nothing else.
    try insertText("X🌳", into: LocalText(object: body)) {}
    precondition(body.string == "plX🌳in bold link \u{FFFC}")
    precondition(body.selectedRange() == NSRange(location: 5, length: 0))
    precondition(storage.attribute(.font, at: 9, effectiveRange: nil) as? NSFont == bold)
    precondition(storage.attribute(.link, at: 14, effectiveRange: nil) != nil)
    precondition(storage.attribute(.attachment, at: 18, effectiveRange: nil) as? NSTextAttachment === image)

    func rejected(_ field: LocalText, check: () throws -> Void = {}) -> Bool {
      do {
        try insertText("Y", into: field, check: check)
        return false
      } catch { return true }
    }
    let before = NSAttributedString(attributedString: storage)
    // A selection that moves while the element is checked is not edited.
    precondition(
      rejected(LocalText(object: body)) { body.setSelectedRange(NSRange(location: 0, length: 0)) })
    precondition(rejected(LocalText(object: body, ignoresWrites: true)))
    // Without selection writes a text area must not fall back to its value.
    struct NoSelection: EditableText {
      let base: LocalText
      func value(_ key: String) -> CFTypeRef? { base.value(key) }
      func writable(_ key: String) -> Bool { key != "AXSelectedText" && base.writable(key) }
      func attributed(_ range: CFRange) -> NSAttributedString? { base.attributed(range) }
      func write(_ key: String, _ value: CFTypeRef) -> Bool { preconditionFailure("wrote \(key)") }
    }
    precondition((try? insertText("Y", into: NoSelection(base: LocalText(object: body))) {}) == nil)
    body.isEditable = false
    precondition(rejected(LocalText(object: body)))
    precondition(storage.isEqual(to: before))

    // Unfocused single-line fields have no selection, so plain ones append.
    for field in [NSTextField(string: "a"), NSSearchField(string: "a"), NSComboBox()] {
      field.stringValue = "a"
      host(field)
      try insertText("b", into: LocalText(object: field.cell!)) {}
      precondition(field.stringValue == "ab")
    }
    let rich = NSTextField(string: "")
    rich.allowsEditingTextAttributes = true
    host(rich)
    let styles: [[NSAttributedString.Key: Any]] = [
      [.font: bold], [.link: URL(string: "https://example.com")!],
      [.underlineStyle: NSUnderlineStyle.single.rawValue],
    ]
    for style in styles {
      let content = NSMutableAttributedString(
        string: "plain rich", attributes: [.font: NSFont.systemFont(ofSize: 12)])
      content.addAttributes(style, range: NSRange(location: 6, length: 4))
      rich.attributedStringValue = content
      precondition(rejected(LocalText(object: rich.cell!)), "\(style)")
      precondition(rich.attributedStringValue.isEqual(to: content))
    }
  }

  func testWindowInput() throws {
    try testTextInsertion()
    let ids: [CGWindowID] = [1, 61, UInt32.max]
    for (value, expected) in [
      ("{}", 0), ("{\"windowIndex\":1}", 1), ("{\"windowId\":4294967295}", 2),
    ] {
      let args = try JSONSerialization.jsonObject(with: Data(value.utf8)) as! Object
      let index = try selectWindow(args, ids: ids)
      precondition(index == expected)
    }
    for value in ["true", "null", "4294967296", "1.5", "-1", "0", "999", "\"1\""] {
      let json = "{\"windowId\":\(value)}"
      let args = try JSONSerialization.jsonObject(with: Data(json.utf8)) as! Object
      precondition((try? selectWindow(args, ids: ids)) == nil)
    }
    precondition((try? selectWindow(["windowId": 1, "windowIndex": 1], ids: ids)) == nil)
    precondition(!safeChord(51, [.maskCommand, .maskAlternate, .maskShift]))
    precondition(!safeChord(9, [.maskCommand, .maskShift]))
    precondition(!safeChord(9, [.maskControl]))
    precondition(safeChord(51, []))
    let (edited, caret) = try textEdit(
      "甲🌳乙", selection: CFRange(location: 1, length: 2), inserting: "👋好")
    precondition(edited == "甲👋好乙" && caret.location == 4 && caret.length == 0)
    let (appended, _) = try textEdit("甲", selection: nil, inserting: "乙")
    precondition(appended == "甲乙")
    precondition(
      (try? textEdit("🌳", selection: CFRange(location: 1, length: 0), inserting: "x")) == nil)
    precondition(
      (try? textEdit("甲", selection: CFRange(location: 1, length: Int.max), inserting: "x")) == nil)
    precondition(
      (try? textEdit("🌳", selection: CFRange(location: 0, length: 1), inserting: "x")) == nil)
    let focus = keyWindowRecord(0x1234_5678, kind: 13, focus: 1)
    precondition(
      focus.count == 248 && focus[138] == 1 && focus[60...63] == [0x78, 0x56, 0x34, 0x12])
    precondition(keyWindowRecord(1, kind: 13, focus: 2)[138] == 2)
    for label in ["Paste", " paste and Match Style", "粘贴", "貼上"] { precondition(pasteLabel(label)) }
    for label in ["Pasteboard", "Copy", "不粘贴"] { precondition(!pasteLabel(label)) }
    // A real SIGTERM in mid-drag unwinds through the release and blocks the next press.
    var events = [String]()
    catchCancellation()
    do {
      try holding({ events.append("down") }, release: { events.append("up") }) {
        raise(SIGTERM)
        try checkCancelled()
        events.append("moved")
      }
      preconditionFailure("not cancelled")
    } catch {}
    precondition(events == ["down", "up"])
    try? holding({ events.append("down") }, release: { events.append("up") }) {}
    precondition(events == ["down", "up"])
  }
#endif
