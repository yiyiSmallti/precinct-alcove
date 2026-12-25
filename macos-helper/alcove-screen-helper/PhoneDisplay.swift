import AppKit
import CoreGraphics
import Foundation
import IOKit.pwr_mgt

// A display of the phone's shape, for 适配手机屏幕. macOS has no public way to
// make one; CGVirtualDisplay is CoreGraphics' own class for it, looked up by
// name and asked for every selector first, so a macOS without it only means
// the phone sees the Mac's own display and is told why.
//
// The display lives in a process of its own, this binary run with
// --phone-display: once its mode was changed macOS lets go of it only when
// the process that made it ends. That process ends with its stdin, so also
// when the helper or Alcove crashes. It changes no display but its own.
//
// Learned from yetone/alma (MIT), which found out the hard way.

let phoneDisplayArgument = "--phone-display"
private let vendor: UInt32 = 0xA1C0, product: UInt32 = 0x0010, serial: UInt32 = 0x414C_4356
/// The display macOS makes up when a Mac has none.
private let madeUp: UInt32 = 0x756E_6B6E

func isPhoneDisplay(_ id: CGDirectDisplayID) -> Bool { CGDisplayVendorNumber(id) == vendor }

func onlineDisplays() -> [CGDirectDisplayID] {
    var ids = [CGDirectDisplayID](repeating: 0, count: 32), n: UInt32 = 0
    guard CGGetOnlineDisplayList(32, &ids, &n) == .success else { return [] }
    return Array(ids.prefix(Int(n)))
}

private let classes = ["CGVirtualDisplay", "CGVirtualDisplayDescriptor", "CGVirtualDisplaySettings", "CGVirtualDisplayMode"]
private let needs: [(String, [String])] = [
    (classes[0], ["initWithDescriptor:", "applySettings:", "displayID"]),
    (classes[1], ["setName:", "setMaxPixelsWide:", "setMaxPixelsHigh:", "setSizeInMillimeters:", "setVendorID:", "setProductID:", "setSerialNum:"]),
    (classes[2], ["setHiDPI:", "setModes:"]),
    (classes[3], ["initWithWidth:height:refreshRate:"]),
]

func phoneDisplaysAvailable() -> Bool {
    needs.allSatisfy { name, selectors in
        guard let c = NSClassFromString(name) else { return false }
        return selectors.allSatisfy { class_getInstanceMethod(c, NSSelectorFromString($0)) != nil }
    }
}

struct PhoneDisplayError: Error { var words: String }

// MARK: - In the process of its own

private enum Maker {
    static var display: NSObject?

    static func allocate(_ name: String) -> (AnyObject, AnyClass)? {
        guard let c = NSClassFromString(name),
              let raw = (c as AnyObject).perform(NSSelectorFromString("alloc"))?.takeUnretainedValue() else { return nil }
        return (raw, c)
    }

    static func implementation(_ c: AnyClass, _ sel: Selector) -> IMP? { class_getMethodImplementation(c, sel) }

    static func plain(_ name: String) -> NSObject? { (NSClassFromString(name) as? NSObject.Type)?.init() }

    static func mode(_ size: CGSize) -> AnyObject? {
        typealias Init = @convention(c) (AnyObject, Selector, UInt, UInt, Double) -> Unmanaged<AnyObject>?
        let sel = NSSelectorFromString("initWithWidth:height:refreshRate:")
        guard let (raw, c) = allocate(classes[3]), let imp = implementation(c, sel) else { return nil }
        return unsafeBitCast(imp, to: Init.self)(raw, sel, UInt(size.width), UInt(size.height), 60)?.takeRetainedValue()
    }

    static func make(_ size: CGSize, slot: UInt32) throws -> CGDirectDisplayID {
        guard phoneDisplaysAvailable(), let d = plain(classes[1]), let settings = plain(classes[2]) else {
            throw PhoneDisplayError(words: "这个版本的 macOS 不支持虚拟显示器")
        }
        let queue = d.responds(to: NSSelectorFromString("setDispatchQueue:")) ? "dispatchQueue" : "queue"
        if d.responds(to: NSSelectorFromString(queue == "queue" ? "setQueue:" : "setDispatchQueue:")) {
            d.setValue(DispatchQueue.main, forKey: queue)
        }
        let side = max(size.width, size.height) * 2
        d.setValue("Alcove 手机屏幕", forKey: "name")
        d.setValue(UInt32(side), forKey: "maxPixelsWide")
        d.setValue(UInt32(side), forKey: "maxPixelsHigh")
        // As dense as a phone, so that macOS offers the 2× modes.
        let mm = (side / 2 / 150 * 25.4).rounded()
        d.setValue(NSValue(size: NSSize(width: mm, height: mm)), forKey: "sizeInMillimeters")
        d.setValue(vendor, forKey: "vendorID")
        d.setValue(product, forKey: "productID")
        d.setValue(serial + slot, forKey: "serialNum")

        typealias Init = @convention(c) (AnyObject, Selector, AnyObject) -> Unmanaged<AnyObject>?
        let sel = NSSelectorFromString("initWithDescriptor:")
        guard let (raw, c) = allocate(classes[0]), let imp = implementation(c, sel),
              let made = unsafeBitCast(imp, to: Init.self)(raw, sel, d)?.takeRetainedValue() as? NSObject,
              let id = made.value(forKey: "displayID") as? UInt32, id != 0 else {
            throw PhoneDisplayError(words: "macOS 没有建出虚拟显示器")
        }
        display = made
        guard let m = mode(size) else { throw PhoneDisplayError(words: "macOS 没有接受手机的屏幕尺寸") }
        settings.setValue(UInt32(1), forKey: "hiDPI")
        settings.setValue([m], forKey: "modes")
        typealias Apply = @convention(c) (AnyObject, Selector, AnyObject) -> Bool
        let apply = NSSelectorFromString("applySettings:")
        guard let imp = implementation(type(of: made), apply), unsafeBitCast(imp, to: Apply.self)(made, apply, settings) else {
            throw PhoneDisplayError(words: "macOS 没有接受手机的屏幕尺寸")
        }
        return id
    }

    /// Lets the main thread hear what macOS does to the displays.
    static func pump(_ seconds: TimeInterval) {
        let end = Date().addingTimeInterval(seconds)
        repeat {
            if CFRunLoopRunInMode(.defaultMode, 0.05, false) == .finished { usleep(20_000) }
        } while Date() < end
    }

    static func sharpMode(_ id: CGDirectDisplayID, _ size: CGSize) -> CGDisplayMode? {
        let all = CGDisplayCopyAllDisplayModes(id, [kCGDisplayShowDuplicateLowResolutionModes: true] as CFDictionary) as? [CGDisplayMode] ?? []
        return all.first { $0.width == Int(size.width) && $0.height == Int(size.height) && $0.pixelWidth == 2 * $0.width }
    }

    static func shows(_ id: CGDirectDisplayID, _ size: CGSize) -> Bool {
        guard let m = CGDisplayCopyDisplayMode(id) else { return false }
        return CGDisplayBounds(id).size == size && m.pixelWidth == 2 * Int(size.width)
    }

    /// Names this display and no other, whatever the arrangement.
    static func place(_ id: CGDirectDisplayID, _ size: CGSize, alone: Bool) {
        guard isPhoneDisplay(id) else { return }
        var cfg: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&cfg) == .success else { return }
        if let m = sharpMode(id, size) { CGConfigureDisplayWithDisplayMode(cfg, id, m, nil) }
        if !alone {
            let at = besideOrigin(size, others: onlineDisplays().filter { $0 != id }.map(CGDisplayBounds))
            CGConfigureDisplayOrigin(cfg, id, Int32(at.x), Int32(at.y))
        }
        CGCompleteDisplayConfiguration(cfg, .forAppOnly)
    }

    static func run(_ size: CGSize, slot: UInt32) throws -> CGDirectDisplayID {
        let main = CGMainDisplayID()
        let alone = onlineDisplays().allSatisfy { [madeUp, vendor].contains(CGDisplayVendorNumber($0)) }
        let id = try make(size, slot: slot)
        var asked = Date.distantPast
        let end = Date().addingTimeInterval(5)
        while !shows(id, size) {
            guard Date() < end else { throw PhoneDisplayError(words: "macOS 没有换到手机的屏幕尺寸") }
            if Date().timeIntervalSince(asked) > 1, let m = sharpMode(id, size) {
                asked = Date()
                CGDisplaySetDisplayMode(id, m, nil)
            }
            pump(0.05)
        }
        place(id, size, alone: alone)
        guard !alone else { return id }
        // A second or two after it came macOS may make it the main one.
        var fixes = 0, since = Date()
        while Date().timeIntervalSince(since) < 1.5 {
            pump(0.2)
            guard CGMainDisplayID() != main, onlineDisplays().contains(main) else { continue }
            fixes += 1
            // Something keeps moving it. Not a fight to be had with the
            // person's desktop flickering between the two.
            guard fixes <= 3 else { throw PhoneDisplayError(words: "macOS 总把手机屏幕设成主显示器，已撤掉") }
            place(id, size, alone: false)
            since = Date()
        }
        guard shows(id, size) else { throw PhoneDisplayError(words: "macOS 没有换到手机的屏幕尺寸") }
        return id
    }
}

/// Ends with the process that started it.
func phoneDisplayMain(_ args: [String]) -> Never {
    guard args.count == 3, let w = Double(args[0]), let h = Double(args[1]), let slot = UInt32(args[2]),
          let size = phoneDisplaySize(w, h) else { exit(2) }
    // No NSApplication here: on macOS 27 a process that has one is told of no
    // modes for a display it makes itself.
    func wake() {
        // A display taken away while they sleep stays until they wake.
        var id = IOPMAssertionID(0)
        IOPMAssertionDeclareUserActivity("Alcove phone display" as CFString, kIOPMUserActiveLocal, &id)
    }
    Thread.detachNewThread {
        while readLine() != nil {}
        wake()
        exit(0)
    }
    var awake = IOPMAssertionID(0)
    IOPMAssertionCreateWithName(kIOPMAssertPreventUserIdleDisplaySleep as CFString, IOPMAssertionLevel(kIOPMAssertionLevelOn),
                                "Alcove phone display" as CFString, &awake)
    wake()
    do {
        let id = try Maker.run(size, slot: slot)
        print("ok \(id)")
        fflush(stdout)
    } catch {
        print("error \((error as? PhoneDisplayError)?.words ?? error.localizedDescription)")
        fflush(stdout)
        exit(1)
    }
    while true { Maker.pump(3600) }
}

// MARK: - In the helper

/// The phone's display while there is one.
final class PhoneDisplay {
    let id: CGDirectDisplayID
    let size: CGSize
    let slot: UInt32
    private let process: Process
    private let line: Pipe

    private init(id: CGDirectDisplayID, size: CGSize, slot: UInt32, process: Process, line: Pipe) {
        (self.id, self.size, self.slot, self.process, self.line) = (id, size, slot, process, line)
    }

    var isThere: Bool { process.isRunning && onlineDisplays().contains(id) }

    static func make(_ size: CGSize, slot: UInt32) async throws -> PhoneDisplay {
        guard let me = Bundle.main.executableURL else { throw PhoneDisplayError(words: "找不到屏幕共享组件") }
        let p = Process(), input = Pipe(), output = Pipe()
        p.executableURL = me
        p.arguments = [phoneDisplayArgument, "\(Int(size.width))", "\(Int(size.height))", "\(slot)"]
        p.standardInput = input
        p.standardOutput = output
        do { try p.run() } catch { throw PhoneDisplayError(words: error.localizedDescription) }
        // The child alone holds the other ends, so either one's end is seen.
        let answer: String = await withCheckedContinuation { done in
            DispatchQueue.global().async {
                let late = DispatchWorkItem { p.terminate() }
                DispatchQueue.global().asyncAfter(deadline: .now() + 14, execute: late)
                let data = output.fileHandleForReading.availableData
                late.cancel()
                done.resume(returning: String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines))
            }
        }
        if answer.hasPrefix("ok "), let id = UInt32(answer.dropFirst(3)) {
            return PhoneDisplay(id: id, size: size, slot: slot, process: p, line: input)
        }
        try? input.fileHandleForWriting.close()
        throw PhoneDisplayError(words: answer.hasPrefix("error ") ? String(answer.dropFirst(6)) : "建立虚拟显示器超时")
    }

    func close() {
        try? line.fileHandleForWriting.close()
        let p = process
        DispatchQueue.global().asyncAfter(deadline: .now() + 2) { if p.isRunning { p.terminate() } }
    }
}
