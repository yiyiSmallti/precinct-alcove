import AppKit
import ApplicationServices

// Presence and conversion are separate checks. In particular NSNumber will
// happily truncate large values through uint32Value or coerce true to 1.
func selectWindow(_ args: Object, ids: [CGWindowID]) throws -> Int {
  func number(_ key: String) throws -> NSNumber {
    guard let n = args[key] as? NSNumber, CFGetTypeID(n) != CFBooleanGetTypeID() else {
      throw stale
    }
    return n
  }
  if args["windowId"] != nil {
    guard args["windowIndex"] == nil,
      let id = CGWindowID(exactly: try number("windowId")), id > 0,
      let index = ids.firstIndex(of: id)
    else { throw stale }
    return index
  }
  let index = args["windowIndex"] == nil ? 0 : Int(exactly: try number("windowIndex"))
  guard let index, ids.indices.contains(index) else { throw stale }
  return index
}

func textEdit(_ current: String, selection: CFRange?, inserting input: String) throws -> (
  String, CFRange
) {
  let units = current.utf16
  let length = units.count
  // Foundation can bridge a zero-length NSRange inside a surrogate pair.
  // Validate both UTF-16 boundaries before converting to String indices.
  func boundary(_ offset: Int) -> Bool {
    offset == length
      || !UTF16.isTrailSurrogate(units[units.index(units.startIndex, offsetBy: offset)])
  }
  let selected = selection ?? CFRange(location: length, length: 0)
  guard selected.location >= 0, selected.location <= length,
    selected.length >= 0, selected.length <= length - selected.location,
    boundary(selected.location), boundary(selected.location + selected.length),
    let range = Range(NSRange(location: selected.location, length: selected.length), in: current)
  else { throw stale }
  let updated = current.replacingCharacters(in: range, with: input)
  return (updated, CFRange(location: selected.location + input.utf16.count, length: 0))
}

func pasteLabel(_ label: String) -> Bool {
  label.range(
    of: #"^\s*(paste\b|粘贴|黏贴|貼上)"#, options: [.regularExpression, .caseInsensitive]) != nil
}

// A hit test can land on the label or icon inside the command.
func pasteCommand(_ item: AXUIElement) -> Bool {
  var next: AXUIElement? = item
  for _ in 0..<6 {
    guard let node = next else { return false }
    let role = text(node, "AXRole")
    if role == "AXWindow" { return false }
    if ["AXButton", "AXMenuButton", "AXMenuItem"].contains(role),
      ["AXTitle", "AXDescription"].contains(where: { pasteLabel(text(node, $0)) })
    {
      return true
    }
    next = element(node, "AXParent")
  }
  return false
}

// Set by SIGTERM when the grant is revoked or the task is cancelled. Input
// loops stop at the next step, so their cleanup still releases the button.
var interrupted: sig_atomic_t = 0
func catchCancellation() { signal(SIGTERM) { _ in interrupted = 1 } }
func checkCancelled() throws {
  if interrupted != 0 { throw Failure("操作已取消") }
}
func holding(
  _ press: () throws -> Void, release: () -> Void, _ perform: () throws -> Void
) throws {
  try checkCancelled()
  try press()
  defer { release() }
  try perform()
}

func safeChord(_ code: CGKeyCode, _ flags: CGEventFlags) -> Bool {
  if code == 9 && !flags.intersection([.maskCommand, .maskControl]).isEmpty { return false }
  if code == 51 || code == 117 { return !flags.contains(.maskCommand) }
  return true
}

// What an insertion needs from a text element. Tests implement it over
// AppKit's own accessibility methods, without querying the desktop.
protocol EditableText {
  func value(_ key: String) -> CFTypeRef?
  func writable(_ key: String) -> Bool
  func attributed(_ range: CFRange) -> NSAttributedString?
  func write(_ key: String, _ value: CFTypeRef) -> Bool
}

extension AXUIElement: EditableText {
  func value(_ key: String) -> CFTypeRef? { read(self, key) }
  func writable(_ key: String) -> Bool {
    var result = DarwinBoolean(false)
    return AXUIElementIsAttributeSettable(self, key as CFString, &result) == .success
      && result.boolValue
  }
  func attributed(_ range: CFRange) -> NSAttributedString? {
    var range = range
    var result: CFTypeRef?
    guard let parameter = AXValueCreate(.cfRange, &range),
      AXUIElementCopyParameterizedAttributeValue(
        self, "AXAttributedStringForRange" as CFString, parameter, &result) == .success
    else { return nil }
    return result as? NSAttributedString
  }
  func write(_ key: String, _ value: CFTypeRef) -> Bool {
    AXUIElementSetAttributeValue(self, key as CFString, value) == .success
  }
}

func selectedRange(_ field: EditableText) throws -> CFRange? {
  guard let raw = field.value("AXSelectedTextRange") else { return nil }
  var range = CFRange()
  guard CFGetTypeID(raw) == AXValueGetTypeID(), AXValueGetValue(raw as! AXValue, .cfRange, &range)
  else { throw stale }
  return range
}

// Replacing a whole value flattens styles and drops links and images. Only a
// single-line field without any of those can be rewritten. A text area may
// carry formatting that accessibility does not report, so it never qualifies.
func replaceable(_ field: EditableText, _ current: String) -> Bool {
  guard let role = field.value("AXRole") as? String,
    ["AXTextField", "AXComboBox", "AXSearchField"].contains(role),
    field.writable("AXValue"), !current.contains("\u{FFFC}")
  else { return false }
  let length = current.utf16.count
  guard length > 0, let styled = field.attributed(CFRange(location: 0, length: length)) else {
    return true
  }
  let decorations = [
    "AXLink", "AXAttachment", "AXUnderline", "AXStrikethrough", "AXSuperscript", "AXShadow",
  ]
  let uniform = ["AXFont", "AXForegroundColor", "AXBackgroundColor"]
  var first: NSDictionary?
  var plain = true
  styled.enumerateAttributes(in: NSRange(location: 0, length: styled.length)) { all, _, stop in
    let names = Dictionary(uniqueKeysWithValues: all.map { ($0.key.rawValue, $0.value) })
    let style = names.filter { uniform.contains($0.key) } as NSDictionary
    if decorations.contains(where: { names[$0] != nil }) || first.map({ $0 != style }) == true {
      plain = false
      stop.pointee = true
    }
    first = style
  }
  return plain
}

let unsupported = Failure("此文本框不支持按引用插入，未写入任何内容。请先点击文本框定位光标，再不带 ref 输入")

func insertText(_ input: String, into field: EditableText, check: () throws -> Void) throws {
  guard let role = field.value("AXRole") as? String,
    ["AXTextArea", "AXTextField", "AXComboBox", "AXSearchField"].contains(role),
    let current = field.value("AXValue") as? String
  else { throw unsupported }
  let selected = try selectedRange(field)
  var (next, caret) = try textEdit(current, selection: selected, inserting: input)
  // Prefer an edit at the selection: it leaves the rest of a document alone.
  let inPlace = selected != nil && field.writable("AXSelectedText")
  guard inPlace || replaceable(field, current) else { throw unsupported }
  try check()
  let latest = try selectedRange(field)
  guard field.value("AXValue") as? String == current, latest?.location == selected?.location,
    latest?.length == selected?.length
  else { throw stale }
  let unconfirmed = Failure("无法确认文字是否写入，请重新读取状态后再操作")
  // Never follow a failed or unconfirmed write with another kind of write.
  guard
    field.write(inPlace ? "AXSelectedText" : "AXValue", (inPlace ? input : next) as CFString)
  else { throw unconfirmed }
  // Out-of-process trees can report the old value for a moment.
  var after = field.value("AXValue") as? String
  for _ in 0..<10 where after == current && next != current {
    usleep(50000)
    after = field.value("AXValue") as? String
  }
  if after == current && next != current { throw unconfirmed }
  if !inPlace, after == next, let value = AXValueCreate(.cfRange, &caret) {
    _ = field.write("AXSelectedTextRange", value)
  }
}

extension Target {
  // Address the element directly. Never set focus or retry an ambiguous
  // write by typing into whichever field happens to be active.
  func insert(_ input: String, into node: AXUIElement) throws {
    try check(node)
    var names: CFArray?
    guard AXUIElementCopyAttributeNames(node, &names) == .success,
      let attributes = names as? [String], !attributes.contains("ChromeAXNodeId")
    else { throw unsupported }
    try insertText(input, into: node) { try check(node) }
  }

  // A covered window is reachable through its own AX application, not
  // through the global hit test (which sees the covering application).
  @discardableResult
  func inputPoint(_ point: CGPoint) throws -> AXUIElement {
    try checkCancelled()
    if process.isActive { return try foreground(at: point) }
    var hit: AXUIElement?
    guard onScreen(), bounds.contains(point),
      AXUIElementCopyElementAtPosition(app, Float(point.x), Float(point.y), &hit) == .success,
      let hit
    else { throw focusError }
    try check(hit)
    return hit
  }

  // WebKit drops clicks into a window that is not key. Chromium accepts them.
  func needsKeyWindow(_ hit: AXUIElement) -> Bool {
    var next: AXUIElement? = hit
    for _ in 0..<48 {
      guard let node = next, text(node, "AXRole") != "AXWindow" else { return false }
      if text(node, "AXRole") == "AXWebArea" {
        var names: CFArray?
        guard AXUIElementCopyAttributeNames(node, &names) == .success,
          let attributes = names as? [String]
        else { return false }
        return !attributes.contains("ChromeAXNodeId")
      }
      next = element(node, "AXParent")
    }
    return false
  }

  // Keys go to an open menu before the focused field, where an arrow, a
  // typed prefix and Return could choose Paste. Popup lists stay usable.
  func pasteMenuOpen() -> Bool {
    guard let all = CGWindowListCopyWindowInfo(.optionOnScreenOnly, kCGNullWindowID) as? [Object]
    else { return true }
    let level = Int(CGWindowLevelForKey(.popUpMenuWindow))
    for info in all
    where info[kCGWindowOwnerPID as String] as? Int32 == pid
      && info[kCGWindowLayer as String] as? Int == level
    {
      var hit: AXUIElement?
      guard let raw = info[kCGWindowBounds as String] as? NSDictionary,
        let area = CGRect(dictionaryRepresentation: raw),
        AXUIElementCopyElementAtPosition(app, Float(area.midX), Float(area.midY), &hit) == .success
      else { return true }
      for _ in 0..<6 {
        guard let node = hit else { break }
        if text(node, "AXRole") == "AXMenu" {
          guard let items = read(node, "AXChildren") as? [AXUIElement] else { return true }
          if items.contains(where: pasteCommand) { return true }
          break
        }
        hit = element(node, "AXParent")
      }
    }
    return false
  }

  func onScreen() -> Bool {
    guard !process.isTerminated, !process.isHidden, windowID(window) == id,
      read(window, "AXMinimized") as? Bool != true, frame(window) == bounds,
      let info = (CGWindowListCopyWindowInfo(.optionIncludingWindow, id) as? [Object])?.first
    else { return false }
    return info[kCGWindowOwnerPID as String] as? Int32 == pid
      && info[kCGWindowIsOnscreen as String] as? Bool == true
  }

  func pointer(_ event: CGEvent?, at point: CGPoint) throws {
    guard let event else { throw stale }
    event.flags = []
    event.location = point
    if let symbol = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "CGEventSetWindowLocation"),
      let field = CGEventField(rawValue: 51)
    {
      typealias SetLocation = @convention(c) (CGEvent, CGPoint) -> Void
      event.setIntegerValueField(field, value: Int64(id))
      let relative = CGPoint(x: point.x - bounds.minX, y: point.y - bounds.minY)
      unsafeBitCast(symbol, to: SetLocation.self)(event, relative)
    } else if ![.leftMouseUp, .rightMouseUp, .otherMouseUp].contains(event.type) {
      // Always deliver a release, even when the window has just lost focus.
      try foreground(at: point)
    }
    try send(event)
  }

  // AppKit routes keyboard events and drag tracking to its key window.
  // Use a temporary process-local key window without activating or raising
  // the app. Never redirect focus within the user's active application.
  func withKeyWindow(_ perform: () throws -> Void) throws {
    if process.isActive {
      try foreground()
      return try perform()
    }
    let unavailable = Failure("当前窗口无法接收后台输入，请改用元素引用或将窗口置于前台")
    guard onScreen(),
      let lookup = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "GetProcessForPID"),
      let post = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "SLPSPostEventRecordTo")
    else { throw unavailable }
    typealias Lookup = @convention(c) (pid_t, UnsafeMutablePointer<ProcessSerialNumber>) -> OSStatus
    typealias Post =
      @convention(c) (UnsafeMutablePointer<ProcessSerialNumber>, UnsafeMutablePointer<UInt8>) ->
      OSStatus
    var serial = ProcessSerialNumber()
    guard unsafeBitCast(lookup, to: Lookup.self)(pid, &serial) == noErr else { throw unavailable }
    let deliver = unsafeBitCast(post, to: Post.self)
    func record(_ kind: UInt8, focus: UInt8 = 0) throws {
      var bytes = keyWindowRecord(id, kind: kind, focus: focus)
      guard deliver(&serial, &bytes) == noErr else { throw unavailable }
    }
    try record(13, focus: 1)
    defer {
      usleep(50000)
      if !process.isActive { try? record(13, focus: 2) }
    }
    usleep(20000)
    guard !process.isActive else { throw unavailable }
    try record(1)
    try record(2)
    usleep(50000)
    guard onScreen() else { throw unavailable }
    if process.isActive { try foreground() }
    try perform()
  }
}

// SkyLight's process-local event record carries a little-endian window ID.
func keyWindowRecord(_ id: CGWindowID, kind: UInt8, focus: UInt8) -> [UInt8] {
  var bytes = [UInt8](repeating: 0, count: 248)
  bytes[4] = UInt8(bytes.count)
  bytes[8] = kind
  withUnsafeBytes(of: id.littleEndian) { bytes.replaceSubrange(60..<64, with: $0) }
  if kind == 13 {
    bytes[138] = focus
  } else {
    bytes[58] = 16
    bytes.replaceSubrange(32..<48, with: repeatElement(UInt8.max, count: 16))
  }
  return bytes
}
