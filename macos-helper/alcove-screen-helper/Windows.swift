import AppKit
import ApplicationServices
import CoreGraphics
import Foundation
import ScreenCaptureKit

// The Mac's windows: which there are, and moving them for the phone with
// everything put back afterwards. Moving needs the Accessibility permission.

struct WindowInfo: Codable {
    var id: UInt32
    var app: String
    var title: String
    var width: Int
    var height: Int
    var thumbnail: Data?
    var icon: Data?
}

struct SeenWindow {
    var id: CGWindowID
    var pid: pid_t
    var app: String
    var title: String
    var frame: CGRect
    var onScreen: Bool
    var shareable: Bool
}

private func seen(_ info: [String: Any]) -> SeenWindow? {
    guard let id = info[kCGWindowNumber as String] as? UInt32, let pid = info[kCGWindowOwnerPID as String] as? Int32,
          (info[kCGWindowLayer as String] as? Int) == 0, let b = info[kCGWindowBounds as String] as? NSDictionary,
          let frame = CGRect(dictionaryRepresentation: b) else { return nil }
    return SeenWindow(id: id, pid: pid, app: info[kCGWindowOwnerName as String] as? String ?? "",
                      title: info[kCGWindowName as String] as? String ?? "", frame: frame,
                      onScreen: info[kCGWindowIsOnscreen as String] as? Bool ?? false,
                      shareable: (info[kCGWindowSharingState as String] as? Int ?? 0) > 0)
}

/// Front to back, those a person would call windows.
func windowsOnScreen() -> [SeenWindow] {
    let all = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
    return all.filter { ($0[kCGWindowAlpha as String] as? Double ?? 1) > 0 }.compactMap(seen)
        .filter { $0.pid != getpid() && $0.frame.width >= 100 && $0.frame.height >= 60 }
}

/// An app button represents the foremost of its windows on the captured
/// display. The full picker keeps each window, including siblings.
func switchableWindows(_ all: [SeenWindow], in bounds: CGRect, apps: Bool) -> [SeenWindow] {
    var seen = Set<pid_t>()
    return all.filter { w in
        let overlap = bounds.intersection(w.frame)
        return w.onScreen && !overlap.isNull && overlap.width >= 30 && overlap.height >= 30
            && (!apps || seen.insert(w.pid).inserted)
    }
}

/// Render icons at a bounded size, independent of the app bundle's artwork.
@MainActor
private func bitmap(_ image: NSImage, width: Int, height: Int) -> Data? {
    guard width > 0, height > 0, width <= 128, height <= 128,
          let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: width, pixelsHigh: height,
              bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
              bytesPerRow: 0, bitsPerPixel: 0), let ctx = NSGraphicsContext(bitmapImageRep: rep) else { return nil }
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = ctx
    ctx.imageInterpolation = .high
    image.draw(in: CGRect(x: 0, y: 0, width: width, height: height), from: .zero, operation: .copy, fraction: 1)
    NSGraphicsContext.restoreGraphicsState()
    return rep.representation(using: .png, properties: [:])
}

@MainActor
func appIcons(_ windows: [SeenWindow]) -> [pid_t: Data] {
    var icons: [pid_t: Data] = [:]
    for w in windows.prefix(12) where icons[w.pid] == nil {
        if let image = NSRunningApplication(processIdentifier: w.pid)?.icon,
           let data = bitmap(image, width: 56, height: 56), data.count <= 12 * 1024 {
            icons[w.pid] = data
        }
    }
    return icons
}

struct PointerImage: Codable, Equatable {
    let png: Data
    let x, y: CGFloat

    @MainActor static func current() -> Self? {
        guard let cursor = NSCursor.currentSystem else { return nil }
        let image = cursor.image, size = image.size
        guard size.width > 0, size.height > 0, size.width <= 256, size.height <= 256 else { return nil }
        let scale = min(2, 128 / max(size.width, size.height))
        let width = Int(size.width * scale), height = Int(size.height * scale)
        guard let png = bitmap(image, width: width, height: height), png.count <= 32 * 1024 else { return nil }
        return Self(png: png, x: cursor.hotSpot.x * scale, y: cursor.hotSpot.y * scale)
    }
}

/// Send only a shortcut category. App identifiers never leave the helper.
func shortcutLayout(_ bundle: String?) -> String {
    switch bundle?.lowercased() {
    case "com.apple.safari", "com.apple.safaritechnologypreview", "com.google.chrome", "com.google.chrome.canary",
         "org.mozilla.firefox", "com.microsoft.edgemac", "com.brave.browser", "company.thebrowser.browser",
         "com.vivaldi.vivaldi", "org.chromium.chromium", "com.operasoftware.opera": return "browser"
    case "com.apple.terminal", "com.googlecode.iterm2", "com.mitchellh.ghostty", "dev.warp.warp-stable",
         "net.kovidgoyal.kitty", "org.alacritty", "com.github.wez.wezterm": return "terminal"
    default: return "general"
    }
}

/// Best effort. Only on-screen windows from the same process and inventory
/// entry are eligible. Never fall back to cropping a display behind them.
@available(macOS 14.0, *)
func windowThumbnails(_ list: [WindowInfo], seen: [SeenWindow]) async -> [WindowInfo] {
    let deadline = ProcessInfo.processInfo.systemUptime + 1.2
    guard let content = try? await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: true) else { return list }
    var result = list
    for i in list.indices.prefix(8) {
        if Task.isCancelled || ProcessInfo.processInfo.systemUptime >= deadline { break }
        let entry = seen[i]
        guard entry.onScreen, entry.shareable, let w = content.windows.first(where: {
            $0.windowID == entry.id && $0.isOnScreen && $0.owningApplication?.processID == entry.pid
        }) else { continue }
        let filter = SCContentFilter(desktopIndependentWindow: w)
        let config = SCStreamConfiguration()
        let ratio = min(192 / entry.frame.width, 120 / entry.frame.height, 1)
        config.width = max(2, Int(entry.frame.width * ratio))
        config.height = max(2, Int(entry.frame.height * ratio))
        config.showsCursor = false
        config.ignoreShadowsSingleWindow = true
        guard let image = try? await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config),
              image.width <= 192, image.height <= 120,
              let data = NSBitmapImageRep(cgImage: image).representation(using: .jpeg, properties: [.compressionFactor: 0.62]),
              data.count <= 16 * 1024 else { continue }
        result[i].thumbnail = data
    }
    return result
}

/// Asks the window server, so it is where the window is now.
func window(_ id: CGWindowID) -> SeenWindow? {
    (CGWindowListCopyWindowInfo([.optionIncludingWindow], id) as? [[String: Any]])?.first.flatMap(seen)
}

/// The display's area without the menu bar and the Dock, in global points.
@MainActor
func visibleFrame(of display: CGDirectDisplayID) -> CGRect {
    let whole = CGDisplayBounds(display)
    let key = NSDeviceDescriptionKey("NSScreenNumber")
    guard let screen = NSScreen.screens.first(where: { ($0.deviceDescription[key] as? UInt32) == display }) else {
        return CGRect(x: whole.minX, y: whole.minY + 30, width: whole.width, height: whole.height - 30)
    }
    // AppKit counts from the bottom, as offsets within the same screen.
    let f = screen.frame, v = screen.visibleFrame
    return CGRect(x: whole.minX + v.minX - f.minX, y: whole.minY + f.maxY - v.maxY, width: v.width, height: v.height)
}

func display(at p: CGPoint) -> CGDirectDisplayID {
    var id = CGMainDisplayID(), n: UInt32 = 0
    var found = CGDirectDisplayID()
    if CGGetDisplaysWithPoint(p, 1, &found, &n) == .success, n > 0 { id = found }
    return id
}

private typealias WindowIDOf = @convention(c) (AXUIElement, UnsafeMutablePointer<CGWindowID>) -> AXError
/// The one way from an accessibility element to the window the window
/// server knows. Not public; without it windows are just not moved.
private let windowIDOf: WindowIDOf? = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "_AXUIElementGetWindow")
    .map { unsafeBitCast($0, to: WindowIDOf.self) }

private func attribute(_ el: AXUIElement, _ name: String) -> CFTypeRef? {
    var v: CFTypeRef?
    return AXUIElementCopyAttributeValue(el, name as CFString, &v) == .success ? v : nil
}

private func elements(of pid: pid_t) -> [CGWindowID: AXUIElement] {
    guard let windowIDOf else { return [:] }
    let app = AXUIElementCreateApplication(pid)
    // An app that hangs must not hold up the others.
    AXUIElementSetMessagingTimeout(app, 0.5)
    var out: [CGWindowID: AXUIElement] = [:]
    for el in attribute(app, kAXWindowsAttribute) as? [AXUIElement] ?? [] {
        var id = CGWindowID()
        AXUIElementSetMessagingTimeout(el, 0.5)
        if windowIDOf(el, &id) == .success { out[id] = el }
    }
    return out
}

private func frame(of el: AXUIElement) -> CGRect? {
    guard let p = attribute(el, kAXPositionAttribute), let s = attribute(el, kAXSizeAttribute),
          CFGetTypeID(p) == AXValueGetTypeID(), CFGetTypeID(s) == AXValueGetTypeID() else { return nil }
    var at = CGPoint.zero, size = CGSize.zero
    AXValueGetValue(p as! AXValue, .cgPoint, &at)
    AXValueGetValue(s as! AXValue, .cgSize, &size)
    return CGRect(origin: at, size: size)
}

private func move(_ el: AXUIElement, to r: CGRect) {
    var at = r.origin, size = r.size
    guard let p = AXValueCreate(.cgPoint, &at), let s = AXValueCreate(.cgSize, &size) else { return }
    // Smaller first so it fits where it goes; again after, because the
    // display it came from may have limited the size.
    AXUIElementSetAttributeValue(el, kAXSizeAttribute as CFString, s)
    AXUIElementSetAttributeValue(el, kAXPositionAttribute as CFString, p)
    AXUIElementSetAttributeValue(el, kAXSizeAttribute as CFString, s)
}

private func fixed(_ el: AXUIElement) -> Bool {
    (attribute(el, "AXFullScreen") as? Bool) == true || (attribute(el, kAXMinimizedAttribute) as? Bool) == true
}

/// Brings a window to the front, where clicks reach it.
func raise(_ w: SeenWindow) {
    NSRunningApplication(processIdentifier: w.pid)?.activate(options: [.activateIgnoringOtherApps])
    // Since macOS 14 the above is only a request, and this process is never
    // the one in front.
    AXUIElementSetAttributeValue(AXUIElementCreateApplication(w.pid), kAXFrontmostAttribute as CFString, kCFBooleanTrue)
    if let el = elements(of: w.pid)[w.id] {
        AXUIElementSetAttributeValue(el, kAXMinimizedAttribute as CFString, kCFBooleanFalse)
        AXUIElementSetAttributeValue(el, kAXMainAttribute as CFString, kCFBooleanTrue)
        AXUIElementPerformAction(el, kAXRaiseAction as CFString)
    }
}

/// Windows moved for the phone, and where they belong.
final class BorrowedWindows {
    private struct Held {
        var pid: pid_t
        var home: CGRect
        var put: CGRect
    }
    private var held: [CGWindowID: Held] = [:]
    /// Where windows were before the phone's display came: macOS moves some
    /// as it comes.
    private var before: [CGWindowID: CGRect] = [:]
    var isEmpty: Bool { held.isEmpty }

    func remember() {
        before = Dictionary(uniqueKeysWithValues: windowsOnScreen().map { ($0.id, $0.frame) })
    }

    private func put(_ el: AXUIElement, _ w: SeenWindow, at r: CGRect) -> CGRect? {
        guard !fixed(el), let now = frame(of: el) else { return nil }
        move(el, to: r)
        let got = frame(of: el) ?? r
        held[w.id] = Held(pid: w.pid, home: held[w.id]?.home ?? before[w.id] ?? now, put: got)
        return got
    }

    /// One window at the phone's shape. nil: it does not let itself be moved.
    func fit(_ w: SeenWindow, to phone: CGSize, room: CGRect) -> CGRect? {
        guard let el = elements(of: w.pid)[w.id] else { return nil }
        let size = fitted(phone, into: room.size)
        return put(el, w, at: placed(CGRect(origin: w.frame.origin, size: size), in: room))
    }

    /// All windows on screen, onto the phone's display.
    func gather(into display: CGRect, room: CGRect) {
        let there = windowsOnScreen().filter { !display.contains(CGPoint(x: $0.frame.midX, y: $0.frame.midY)) }
        for (pid, windows) in Dictionary(grouping: there.prefix(60), by: \.pid) {
            let els = elements(of: pid)
            for w in windows {
                guard let el = els[w.id] else { continue }
                let size = CGSize(width: min(w.frame.width, room.width), height: min(w.frame.height, room.height))
                _ = put(el, w, at: CGRect(x: room.midX - size.width / 2, y: room.minY, width: size.width, height: size.height))
            }
        }
    }

    /// Puts them back, all but those someone has moved since. `leaving` is a
    /// display about to go: what is on it goes home wherever it was put.
    @discardableResult
    func giveBack(leaving: CGRect? = nil) -> [CGWindowID: CGRect] {
        var home: [CGWindowID: CGRect] = [:]
        for (pid, group) in Dictionary(grouping: held, by: \.value.pid) {
            let els = elements(of: pid)
            for (id, h) in group {
                guard let el = els[id], let now = frame(of: el) else { continue }
                let onIt = leaving?.contains(CGPoint(x: now.midX, y: now.midY)) ?? false
                if onIt || near(now, h.put) {
                    move(el, to: h.home)
                    home[id] = h.home
                }
            }
        }
        held = [:]
        before = [:]
        return home
    }
}

/// Windows to look after when a display goes, and where they belong: those
/// just sent `home`, and those that stick out over the edge of the desktop,
/// which macOS pushes onto the displays left.
func windowsToSettle(without gone: CGDirectDisplayID? = nil, home: [CGWindowID: CGRect] = [:]) -> [SeenWindow] {
    let displays = onlineDisplays().filter { $0 != gone }.map(CGDisplayBounds)
    return windowsOnScreen().compactMap { w in
        var w = w
        w.frame = home[w.id] ?? w.frame
        return home[w.id] != nil || !displays.contains { $0.contains(w.frame) } && displays.contains { $0.intersects(w.frame) } ? w : nil
    }
}

/// Moved again where it did not take: a window that was still on the phone's
/// display when it was sent home stays within that one's size.
func settle(_ windows: [SeenWindow]) async {
    var left = windows
    for _ in 0..<3 where !left.isEmpty {
        try? await Task.sleep(nanoseconds: 300_000_000)
        left = left.filter { w in window(w.id).map { !near($0.frame, w.frame) } ?? false }
        for (pid, group) in Dictionary(grouping: left, by: \.pid) {
            let els = elements(of: pid)
            for w in group {
                if let el = els[w.id], !fixed(el) { move(el, to: w.frame) }
            }
        }
    }
}
