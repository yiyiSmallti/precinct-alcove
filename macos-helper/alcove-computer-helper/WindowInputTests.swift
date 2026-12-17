// Build main.swift, WindowInput.swift and this file with -D COMPUTER_INPUT_TEST.
// This runner never queries the desktop, changes focus or posts events.
#if COMPUTER_INPUT_TEST
  import AppKit

  func testWindowInput() throws {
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
