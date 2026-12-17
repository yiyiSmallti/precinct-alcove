import AppKit
import ApplicationServices
import CryptoKit
import ScreenCaptureKit

// One request per process. Never activate a target or fall back to capturing the desktop.
typealias Object = [String: Any]
struct Failure: Error {
  let message: String
  init(_ message: String) { self.message = message }
}
let denied = "请在系统设置 → 隐私与安全性 → 辅助功能中允许 Alcove 或电脑操作助手，然后重试"
let captureDenied = "请在系统设置 → 隐私与安全性 → 屏幕与系统录音中允许 Alcove 或电脑操作助手，然后重试"
let stale = Failure("窗口或元素已变化，请重新读取应用状态")
let focusError = Failure("请先将目标窗口置于前台，并确认输入焦点不在敏感字段")

func identify(_ app: NSRunningApplication) -> Object? {
  guard !app.isTerminated, app.processIdentifier > 0,
    let path = app.executableURL?.path, let name = app.localizedName,
    let start = app.launchDate
  else { return nil }
  return [
    "pid": Int(app.processIdentifier), "path": path, "name": name,
    "bundleId": app.bundleIdentifier ?? "", "start": String(start.timeIntervalSince1970.bitPattern),
  ]
}

func read(_ item: AXUIElement, _ key: String) -> CFTypeRef? {
  var result: CFTypeRef?
  guard AXUIElementCopyAttributeValue(item, key as CFString, &result) == .success else {
    return nil
  }
  return result
}
func text(_ item: AXUIElement, _ key: String) -> String {
  let raw = read(item, key)
  return (raw as? String) ?? (raw as? NSNumber)?.stringValue ?? ""
}
func element(_ item: AXUIElement, _ key: String) -> AXUIElement? {
  guard let raw = read(item, key), CFGetTypeID(raw) == AXUIElementGetTypeID() else { return nil }
  return (raw as! AXUIElement)
}
func owner(_ item: AXUIElement) -> pid_t {
  var pid: pid_t = 0
  AXUIElementGetPid(item, &pid)
  return pid
}
func frame(_ item: AXUIElement) -> CGRect? {
  var point = CGPoint.zero
  var size = CGSize.zero
  guard let p = read(item, "AXPosition"), let s = read(item, "AXSize"),
    CFGetTypeID(p) == AXValueGetTypeID(), CFGetTypeID(s) == AXValueGetTypeID(),
    AXValueGetValue(p as! AXValue, .cgPoint, &point),
    AXValueGetValue(s as! AXValue, .cgSize, &size),
    size.width > 0, size.height > 0
  else { return nil }
  return CGRect(origin: point, size: size)
}

// AXWindowNumber isn't advertised by every AppKit window.
typealias WindowLookup = @convention(c) (AXUIElement, UnsafeMutablePointer<CGWindowID>) -> AXError
func windowID(_ window: AXUIElement) -> CGWindowID? {
  if let n = read(window, "AXWindowNumber") as? NSNumber, n.uint32Value > 0 { return n.uint32Value }
  guard let fn = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "_AXUIElementGetWindow") else {
    return nil
  }
  var n: CGWindowID = 0
  guard unsafeBitCast(fn, to: WindowLookup.self)(window, &n) == .success, n != 0 else { return nil }
  return n
}
func sensitive(_ item: AXUIElement) -> Bool {
  let label = ["AXSubrole", "AXTitle", "AXDescription", "AXIdentifier", "AXPlaceholderValue"].map {
    text(item, $0)
  }.joined(separator: " ")
  return label.range(
    of: "securetext|password|passcode|verification code|one.time code|密码|验证码",
    options: [.regularExpression, .caseInsensitive]) != nil
}

func capture(_ id: CGWindowID, _ pid: pid_t, _ rect: CGRect) throws -> String {
  guard CGPreflightScreenCaptureAccess() else { throw Failure(captureDenied) }
  let scale = min(1, 1600 / max(rect.width, rect.height))
  let w = max(1, Int(rect.width * scale))
  let h = max(1, Int(rect.height * scale))
  var image: CGImage?
  if #available(macOS 14, *) {
    let complete = DispatchSemaphore(value: 0)
    SCShareableContent.getExcludingDesktopWindows(true, onScreenWindowsOnly: false) { content, _ in
      guard
        let window = content?.windows.first(where: {
          $0.windowID == id && $0.owningApplication?.processID == pid
        })
      else {
        complete.signal()
        return
      }
      let options = SCStreamConfiguration()
      options.width = w
      options.height = h
      options.showsCursor = false
      options.ignoreShadowsSingleWindow = true
      SCScreenshotManager.captureImage(
        contentFilter: SCContentFilter(desktopIndependentWindow: window),
        configuration: options
      ) { result, _ in
        image = result
        complete.signal()
      }
    }
    _ = complete.wait(timeout: .now() + 5)
  } else {
    let info = CGWindowListCopyWindowInfo(.optionIncludingWindow, id) as? [Object]
    guard info?.first?[kCGWindowOwnerPID as String] as? Int32 == pid else { throw stale }
    image = CGWindowListCreateImage(
      .null, .optionIncludingWindow, id, [.boundsIgnoreFraming, .nominalResolution])
  }
  guard let image,
    let canvas = CGContext(
      data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: 0,
      space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)
  else {
    throw Failure("窗口截图不可用，请检查屏幕录制权限和窗口状态")
  }
  canvas.draw(image, in: CGRect(x: 0, y: 0, width: w, height: h))
  guard let scaled = canvas.makeImage(),
    let data = NSBitmapImageRep(cgImage: scaled).representation(using: .png, properties: [:])
  else { throw stale }
  return data.base64EncodedString()
}

struct Target {
  let process: NSRunningApplication
  let app: AXUIElement
  let window: AXUIElement
  let id: CGWindowID
  let bounds: CGRect
  let args: Object
  var pid: pid_t { process.processIdentifier }

  func check(_ item: AXUIElement) throws {
    guard !process.isTerminated, owner(item) == pid, windowID(window) == id,
      CFEqual(window, item) || element(item, "AXWindow").map({ CFEqual($0, window) }) == true,
      read(item, "AXEnabled") as? Bool != false, !sensitive(item), !pasteCommand(item)
    else { throw stale }
  }

  func tree() throws -> ([Object], [String: AXUIElement], Bool) {
    let query = args["query"] as? String ?? ""
    let limit = args["maxElements"] as? Int ?? 500
    var items = [Object]()
    var refs = [String: AXUIElement]()
    var count = 0
    var truncated = false
    func visit(_ node: AXUIElement, _ depth: Int, _ path: String) {
      guard count < 500, items.count < limit, depth < 32 else {
        truncated = true
        return
      }
      count += 1
      guard owner(node) == pid else { return }
      let role = text(node, "AXRole")
      guard !role.isEmpty else { return }
      if sensitive(node) {
        items.append(["depth": depth, "role": role, "redacted": true])
        return
      }
      var title = text(node, "AXTitle")
      if title.isEmpty { title = text(node, "AXDescription") }
      let value = String(text(node, "AXValue").prefix(512))
      let identity = [
        String(pid), String(id), path, role, text(node, "AXIdentifier"), title,
        String(process.launchDate?.timeIntervalSince1970.bitPattern ?? 0), value,
      ]
      .joined(separator: "\u{0}")
      let ref = SHA256.hash(data: Data(identity.utf8)).prefix(12).map { String(format: "%02x", $0) }
        .joined()
      refs[ref] = node
      if query.isEmpty
        || [title, value, role].contains(where: { $0.localizedCaseInsensitiveContains(query) })
      {
        var row: Object = [
          "depth": depth, "ref": ref, "role": role, "name": String(title.prefix(256)),
          "value": value, "enabled": read(node, "AXEnabled") as? Bool ?? true,
          "focused": read(node, "AXFocused") as? Bool ?? false,
        ]
        if let r = frame(node) {
          row["frame"] = [
            "x": r.minX - bounds.minX, "y": r.minY - bounds.minY, "width": r.width,
            "height": r.height,
          ]
        }
        items.append(row)
      }
      if let children = read(node, "AXChildren") as? [AXUIElement] {
        for (index, child) in children.enumerated() {
          if count >= 500 || items.count >= limit {
            truncated = true
            break
          }
          visit(child, depth + 1, path + "." + String(index))
        }
      }
    }
    visit(window, 0, "0")
    if count == 1 && items.isEmpty && query.isEmpty { throw Failure(denied) }
    return (items, refs, truncated)
  }

  @discardableResult
  func foreground(at point: CGPoint? = nil) throws -> AXUIElement {
    guard process.isActive, !process.isTerminated, let focused = element(app, "AXFocusedWindow"),
      CFEqual(focused, window), windowID(focused) == id, frame(window) == bounds
    else { throw focusError }
    if let point {
      var hit: AXUIElement?
      guard bounds.contains(point),
        AXUIElementCopyElementAtPosition(
          AXUIElementCreateSystemWide(),
          Float(point.x), Float(point.y), &hit) == .success, let hit
      else { throw focusError }
      try check(hit)
      return hit
    }
    return window
  }

  func send(_ event: CGEvent?) throws {
    guard let event else { throw Failure("无法创建输入事件") }
    event.postToPid(pid)
  }

  func keyboard(_ tool: String) throws {
    try checkCancelled()
    let closing = ["escape", "esc"].contains((args["key"] as? String ?? "").lowercased())
    if !closing, pasteMenuOpen() {
      throw Failure("包含粘贴命令的菜单已打开，请先按 Escape 关闭")
    }
    guard let focus = element(app, "AXFocusedUIElement") else { throw focusError }
    try check(focus)
    if tool == "type_text", let input = args["text"] as? String {
      var settable = DarwinBoolean(false)
      if AXUIElementIsAttributeSettable(focus, "AXSelectedText" as CFString, &settable) == .success
        && settable.boolValue
      {
        guard
          AXUIElementSetAttributeValue(focus, "AXSelectedText" as CFString, input as CFString)
            == .success
        else { throw Failure("无法插入文字") }
        return
      }
      for scalar in input {
        try checkCancelled()
        if process.isActive { try foreground() }
        else if !onScreen() { throw focusError }
        guard let active = element(app, "AXFocusedUIElement"), CFEqual(active, focus) else {
          throw focusError
        }
        let chars = Array(String(scalar).utf16)
        for down in [true, false] {
          let event = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: down)
          event?.flags = []
          if down { event?.keyboardSetUnicodeString(stringLength: chars.count, unicodeString: chars) }
          try send(event)
        }
      }
      return
    }
    let keys: [String: CGKeyCode] = [
      "return": 36, "enter": 36, "tab": 48, "space": 49, "escape": 53, "esc": 53, "backspace": 51,
      "delete": 117,
      "left": 123, "right": 124, "down": 125, "up": 126, "home": 115, "end": 119, "pageup": 116,
      "pagedown": 121,
      "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11,
      "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
      "1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "9": 25, "7": 26, "8": 28, "0": 29,
      "o": 31, "u": 32, "i": 34, "p": 35,
      "l": 37, "j": 38, "k": 40, "n": 45, "m": 46,
    ]
    var parts = (args["key"] as? String ?? "").lowercased().components(separatedBy: "+")
    guard let key = keys[parts.removeLast()] else { throw Failure("不支持该按键") }
    var flags = CGEventFlags()
    for part in parts {
      switch part {
      case "cmd": flags.insert(.maskCommand)
      case "ctrl": flags.insert(.maskControl)
      case "alt": flags.insert(.maskAlternate)
      case "shift": flags.insert(.maskShift)
      default: throw Failure("不支持该修饰键")
      }
    }
    guard safeChord(key, flags) else { throw Failure("不支持此快捷键") }
    for down in [true, false] {
      let event = CGEvent(keyboardEventSource: nil, virtualKey: key, keyDown: down)
      event?.flags = flags
      try send(event)
    }
  }

  func action(_ tool: String) throws {
    let needsTree = args["ref"] != nil || args["fromRef"] != nil
    let refs = needsTree ? try tree().1 : [:]
    func lookup(_ key: String) throws -> AXUIElement? {
      guard let ref = args[key] as? String else { return nil }
      guard let item = refs[ref] else { throw stale }
      try check(item)
      return item
    }
    func point(_ item: AXUIElement?, _ x: String, _ y: String) throws -> CGPoint {
      let p: CGPoint
      if let item, let r = frame(item) {
        p = CGPoint(x: r.midX, y: r.midY)
      } else if let dx = args[x] as? Double, let dy = args[y] as? Double {
        p = CGPoint(x: bounds.minX + dx, y: bounds.minY + dy)
      } else {
        throw stale
      }
      try inputPoint(p)
      return p
    }
    let node = try lookup("ref")
    switch tool {
    case "set_value":
      guard let node, let value = args["value"] as? String else { throw stale }
      var newValue: CFTypeRef = value as CFString
      if read(node, "AXValue") is NSNumber {
        if let number = Double(value), number.isFinite {
          newValue = NSNumber(value: number)
        } else if let boolean = Bool(value) {
          newValue = NSNumber(value: boolean)
        } else {
          throw Failure("此元素需要数字或布尔值")
        }
      }
      guard AXUIElementSetAttributeValue(node, "AXValue" as CFString, newValue) == .success else {
        throw Failure("该元素不可设值")
      }
    case "type_text", "press_key":
      if tool == "type_text", let node, let input = args["text"] as? String {
        try insert(input, into: node)
      } else {
        try withKeyWindow { try keyboard(tool) }
      }
    case "click":
      let button = args["mouseButton"] as? String ?? "left"
      let count = args["clickCount"] as? Int ?? 1
      if let node, button == "left", count == 1 {
        let status = AXUIElementPerformAction(node, "AXPress" as CFString)
        if status == .success { return }
        if status != .actionUnsupported && status != .notImplemented {
          throw Failure("无障碍点击失败，请重新读取状态")
        }
      }
      let p = try point(node, "x", "y")
      let mouse: (CGMouseButton, CGEventType, CGEventType) =
        button == "right"
        ? (.right, .rightMouseDown, .rightMouseUp)
        : button == "middle"
          ? (.center, .otherMouseDown, .otherMouseUp) : (.left, .leftMouseDown, .leftMouseUp)
      func press() throws {
        for index in 1...count {
          try inputPoint(p)
          for kind in [mouse.1, mouse.2] {
            let event = CGEvent(
              mouseEventSource: nil, mouseType: kind, mouseCursorPosition: p, mouseButton: mouse.0)
            event?.setIntegerValueField(.mouseEventClickState, value: Int64(index))
            try pointer(event, at: p)
            usleep(28000)
          }
        }
      }
      if needsKeyWindow(try inputPoint(p)) {
        try withKeyWindow(press)
      } else {
        try press()
      }
    case "scroll":
      let p = try point(node, "x", "y")
      let direction = args["direction"] as? String
      let vertical = direction == "up" || direction == "down"
      let length = vertical ? bounds.height : bounds.width
      let delta =
        Int32(min(length * 0.8, 5000)) * (direction == "up" || direction == "left" ? 1 : -1)
      for _ in 0..<(args["pages"] as? Int ?? 1) {
        try inputPoint(p)
        let event = CGEvent(
          scrollWheelEvent2Source: nil, units: .pixel, wheelCount: 2,
          wheel1: vertical ? delta : 0, wheel2: vertical ? 0 : delta, wheel3: 0)
        try pointer(event, at: p)
        usleep(60000)
      }
    case "drag":
      var p = try point(lookup("fromRef"), "fromX", "fromY")
      let start = p
      let end = try point(lookup("toRef"), "toX", "toY")
      func mouse(_ kind: CGEventType) throws {
        try pointer(
          CGEvent(
            mouseEventSource: nil, mouseType: kind, mouseCursorPosition: p, mouseButton: .left), at: p)
      }
      try withKeyWindow {
        try inputPoint(start)
        try holding({ try mouse(.leftMouseDown) }, release: { try? mouse(.leftMouseUp) }) {
          for step in 1...20 {
            let f = CGFloat(step) / 20
            let next = CGPoint(
              x: start.x + (end.x - start.x) * f, y: start.y + (end.y - start.y) * f)
            try inputPoint(next)
            p = next
            try mouse(.leftMouseDragged)
            usleep(12000)
          }
        }
      }
    default: throw Failure("未知操作")
    }
  }
}

func run(_ request: Object) throws -> Object {
  guard let tool = request["tool"] as? String else { throw stale }
  // A process that can launch our signed helper must not inherit the user's
  // Accessibility grant. Only the enclosing Alcove app issues privileged calls.
  if tool != "list_apps" {
    guard let parent = NSRunningApplication(processIdentifier: getppid()),
      parent.bundleIdentifier == "com.precinct.alcove",
      let bundle = parent.bundleURL,
      let executable = Bundle.main.executableURL,
      executable.resolvingSymlinksInPath()
        == bundle.appendingPathComponent("Contents/Resources/runtime/alcove-computer-helper")
        .resolvingSymlinksInPath()
    else { throw Failure("请通过 Alcove 的电脑操作入口使用助手") }
  }
  if tool == "request_accessibility" {
    let key = kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String
    _ = AXIsProcessTrustedWithOptions([key: true] as CFDictionary)
    return [:]
  }
  if tool == "request_screenshots" {
    _ = CGRequestScreenCaptureAccess()
    return [:]
  }
  if tool == "list_apps" {
    let windows =
      CGWindowListCopyWindowInfo(.optionOnScreenOnly, kCGNullWindowID) as? [Object] ?? []
    let visible = Set(
      windows.filter { $0[kCGWindowLayer as String] as? Int == 0 }.compactMap {
        $0[kCGWindowOwnerPID as String] as? Int32
      })
    let apps = NSWorkspace.shared.runningApplications.filter {
      $0.activationPolicy == .regular
        || ($0.activationPolicy == .accessory && visible.contains($0.processIdentifier))
    }.compactMap(identify)
    return [
      "apps": apps, "accessibility": AXIsProcessTrusted(),
      "screenshots": CGPreflightScreenCaptureAccess(),
    ]
  }
  guard let target = request["target"] as? Object, let pid = target["pid"] as? Int32,
    let process = NSRunningApplication(processIdentifier: pid), let actual = identify(process),
    actual["path"] as? String == target["path"] as? String,
    actual["start"] as? String == target["start"] as? String,
    actual["bundleId"] as? String == (target["bundleId"] as? String ?? ""),
    actual["name"] as? String == target["name"] as? String,
    let args = request["args"] as? Object
  else { throw Failure("应用已退出或重启，请刷新授权") }
  guard AXIsProcessTrusted() else { throw Failure(denied) }
  let app = AXUIElementCreateApplication(pid)
  AXUIElementSetMessagingTimeout(app, 1)
  guard let raw = read(app, "AXWindows") as? [AXUIElement] else { throw Failure(denied) }
  var list = [Object]()
  var windows = [AXUIElement]()
  var ids = [CGWindowID]()
  for window in raw {
    guard owner(window) == pid, let id = windowID(window) else { continue }
    let minimized = read(window, "AXMinimized") as? Bool ?? false
    guard let r = frame(window) ?? (minimized ? CGRect.zero : nil) else { continue }
    let title = text(window, "AXTitle")
    if title.range(
      of: "1password|bitwarden|keepass|dashlane|lastpass|proton pass|password manager|密码管理",
      options: [.regularExpression, .caseInsensitive]) != nil
    {
      continue
    }
    list.append([
      "windowId": id, "windowIndex": list.count, "title": title, "width": r.width,
      "height": r.height,
      "minimized": minimized,
    ])
    ids.append(id)
    windows.append(window)
  }
  if tool == "list_windows" { return ["data": ["windows": list]] }
  let index = try selectWindow(args, ids: ids)
  let id = ids[index]
  let minimized = list[index]["minimized"] as? Bool == true
  guard windowID(windows[index]) == id,
    let frame = frame(windows[index]) ?? (minimized ? CGRect.zero : nil)
  else { throw stale }
  let targetWindow = Target(
    process: process, app: app, window: windows[index], id: id, bounds: frame, args: args)
  var data = list[index]
  var reply = Object()
  if tool == "get_app_state" {
    let (items, _, truncated) = try targetWindow.tree()
    data["elements"] = items
    data["truncated"] = truncated
  } else if tool != "screenshot" {
    catchCancellation()
    try targetWindow.action(tool)
    data["sent"] = true
    return ["data": data]
  }
  if args["noScreenshot"] as? Bool != true {
    do {
      guard !minimized else { throw Failure("窗口已最小化，可读取元素，截图前请还原窗口") }
      reply["image"] = try capture(id, pid, frame)
    } catch let failure as Failure {
      if tool == "screenshot" { throw failure }
      data["screenshotError"] = failure.message
    }
  }
  guard !process.isTerminated, windowID(windows[index]) == id else { throw stale }
  reply["data"] = data
  return reply
}

#if COMPUTER_INPUT_TEST
try testWindowInput()
#else
do {
  let raw = FileHandle.standardInput.readDataToEndOfFile()
  let request = try JSONSerialization.jsonObject(with: raw) as? Object ?? [:]
  let result = try run(request)
  FileHandle.standardOutput.write(try JSONSerialization.data(withJSONObject: result))
} catch {
  let msg = (error as? Failure)?.message ?? "无法处理电脑操作请求"
  FileHandle.standardOutput.write(try! JSONSerialization.data(withJSONObject: ["error": msg]))
}
#endif
