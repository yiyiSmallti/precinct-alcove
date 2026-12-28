#if DEBUG
import AlcoveKit
import SwiftUI
import UIKit
import VideoToolbox

/// The stage without a computer, for looking at it in the simulator:
/// `-remoteDesktopDemo streaming`. The picture is drawn and encoded here and
/// takes the real way through the decoder. Not in release builds.
enum RemoteDesktopDemo: String {
    case streaming, slow, still, keys, info, reconnecting, viewonly, trackpad, stalled
    case waiting, connecting, browser, terminal
    case norecording, offline, outdated, nopath, nonetwork, unsupported, refused, replaced, broken

    static var requested: RemoteDesktopDemo? {
        UserDefaults.standard.string(forKey: "remoteDesktopDemo").flatMap(Self.init)
    }

    @MainActor
    func run(_ ctrl: RemoteDesktopController, info: Binding<Bool>, gesturesSeen: Binding<Bool>) {
        gesturesSeen.wrappedValue = true
        if let failure {
            ctrl.demoFail(ScreenFailure(failure))
            return
        }
        guard self != .connecting else { ctrl.state = .connecting; return }
        ctrl.transportLabel = String(localized: "局域网直连")
        ctrl.displays = try! JSONDecoder().decode([ScreenDisplay].self, from: Data(
            #"[{"id":1,"name":"主显示器","width":1512,"height":982,"main":true},{"id":2,"name":"显示器 2","width":2560,"height":1440}]"#.utf8))
        // Exercise both a laptop panel and a 16:9 external display whose
        // encoded video is smaller than the desktop's logical coordinates.
        let pad = [.trackpad, .stalled, .browser, .terminal].contains(self)
        ctrl.activeDisplayID = pad ? 2 : 1
        (ctrl.videoWidth, ctrl.videoHeight) = pad ? (1920, 1080) : (1512, 982)
        let size = CGSize(width: ctrl.videoWidth, height: ctrl.videoHeight)
        ctrl.clipboard = true
        if pad {
            ctrl.canWindow = true
            ctrl.canFocus = true
            let samples: [(String, String, UIColor, String)] = [
                ("Notes", "note.text", .systemYellow, "Workspace"), ("TextEdit", "doc.text.fill", .systemBlue, "Untitled.txt"),
                ("Calendar", "calendar", .systemRed, "Today"), ("Terminal", "terminal.fill", .darkGray, "Shell"),
                ("Finder", "folder.fill", .systemTeal, "Downloads"), ("Mail", "envelope.fill", .systemBlue, "Inbox")
            ]
            let format = UIGraphicsImageRendererFormat()
            format.scale = 1
            let rows: [[String: Any]] = samples.enumerated().map { i, sample in
                let art = UIGraphicsImageRenderer(size: CGSize(width: 56, height: 56), format: format).image { _ in
                    sample.2.setFill()
                    UIBezierPath(roundedRect: CGRect(x: 4, y: 4, width: 48, height: 48), cornerRadius: 11).fill()
                    UIImage(systemName: sample.1)?.withTintColor(.white, renderingMode: .alwaysOriginal)
                        .draw(in: CGRect(x: 12, y: 12, width: 32, height: 32))
                }
                return ["id": i + 1, "app": sample.0, "title": sample.3, "width": 760, "height": 560,
                        "icon": art.pngData()!.base64EncodedString()]
            }
            ctrl.demoWindows = try? JSONDecoder().decode([ScreenWindow].self, from: JSONSerialization.data(withJSONObject: rows))
        }
        ctrl.permissions.accessibility = self != .viewonly
        ctrl.state = .streaming
        ctrl.demo(trackpad: pad, stalled: self == .stalled, layout: ScreenKeyLayout(rawValue: rawValue) ?? .general) { ctrl, gen in
            guard self != .waiting else { return }
            let frames = DemoFrames(size: size)
            Task { @MainActor in
                var seq = 0
                let start = ProcessInfo.processInfo.systemUptime
                while ctrl.state == .streaming, let image = frames.desktop(tick: seq, cursor: !ctrl.localCursor) {
                    let at = ProcessInfo.processInfo.systemUptime - start
                    if let push = await frames.push(image, seq: seq + 1, at: at, roundTrip: self == .slow ? 380 : 28) {
                        ctrl.receive(push, generation: gen)
                    }
                    seq += 1
                    if self == .still, seq > 3 { return }
                    if self == .reconnecting, seq == 12 { ctrl.state = .reconnecting; return }
                    if self == .keys, seq == 8 { ctrl.canvas?.toggleKeyboard() }
                    if self == .info || self == .slow, seq == 8 { info.wrappedValue = true }
                    try? await Task.sleep(for: .milliseconds(66))
                }
            }
        }
    }

    private var failure: ScreenFailure.Kind? {
        switch self {
        case .norecording: .screenRecording
        case .offline: .offline
        case .outdated: .outdated
        case .nopath: .noPath
        case .nonetwork: .noNetwork
        case .unsupported: .unsupported
        case .refused: .refused
        case .replaced: .replaced
        case .broken: .other
        default: nil
        }
    }
}

/// Draws a small Mac desktop and encodes it as the Mac does.
private final class DemoFrames: @unchecked Sendable {
    private var session: VTCompressionSession?
    private let size: CGSize

    init(size: CGSize) {
        self.size = size
        VTCompressionSessionCreate(allocator: nil, width: Int32(size.width), height: Int32(size.height), codecType: kCMVideoCodecType_H264,
                                   encoderSpecification: nil, imageBufferAttributes: nil, compressedDataAllocator: nil,
                                   outputCallback: nil, refcon: nil, compressionSessionOut: &session)
        guard let session else { return }
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate, value: 8_000_000 as CFNumber)
    }

    @MainActor
    func desktop(tick: Int, cursor: Bool) -> CGImage? {
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        format.opaque = true
        return UIGraphicsImageRenderer(size: size, format: format).image { c in
            let g = CGGradient(colorsSpace: nil, colors: [UIColor(red: 0.16, green: 0.32, blue: 0.5, alpha: 1).cgColor,
                                                          UIColor(red: 0.85, green: 0.6, blue: 0.5, alpha: 1).cgColor] as CFArray, locations: nil)!
            c.cgContext.drawLinearGradient(g, start: .zero, end: CGPoint(x: size.width, y: size.height), options: [])
            func text(_ s: String, _ x: CGFloat, _ y: CGFloat, _ points: CGFloat, _ color: UIColor, _ weight: UIFont.Weight = .regular) {
                (s as NSString).draw(at: CGPoint(x: x, y: y), withAttributes: [.font: UIFont.systemFont(ofSize: points, weight: weight), .foregroundColor: color])
            }
            UIColor(white: 1, alpha: 0.55).setFill()
            c.fill(CGRect(x: 0, y: 0, width: size.width, height: 30))
            text("Finder   File   Edit   View   Go   Window   Help", 44, 6, 14, .black, .medium)
            text("21:4\(tick / 15 % 10)", size.width - 72, 6, 14, .black)
            c.cgContext.translateBy(x: (size.width - 1512) / 2, y: (size.height - 982) / 2)
            for (x, y, w, h, name) in [(120.0, 90.0, 760.0, 560.0, "Notes"), (640.0, 260.0, 740.0, 560.0, "Untitled.txt")] {
                UIColor.white.setFill()
                UIBezierPath(roundedRect: CGRect(x: x, y: y, width: w, height: h), cornerRadius: 12).fill()
                UIColor(white: 0.93, alpha: 1).setFill()
                UIBezierPath(roundedRect: CGRect(x: x, y: y, width: w, height: 44), cornerRadius: 12).fill()
                for (i, color) in [UIColor.systemRed, .systemYellow, .systemGreen].enumerated() {
                    color.setFill()
                    c.cgContext.fillEllipse(in: CGRect(x: x + 16 + Double(i) * 22, y: y + 15, width: 14, height: 14))
                }
                text(name, x + 100, y + 12, 16, .darkGray, .semibold)
                for line in 0..<14 { text("Line \(line + 1)  The quick brown fox jumps over the lazy dog", x + 28, y + 64 + Double(line) * 34, 18, .black) }
            }
            c.cgContext.translateBy(x: 0, y: (size.height - 982) / 2)
            UIColor(white: 1, alpha: 0.4).setFill()
            UIBezierPath(roundedRect: CGRect(x: 456, y: 896, width: 600, height: 72), cornerRadius: 20).fill()
            for i in 0..<9 {
                UIColor(hue: CGFloat(i) / 9, saturation: 0.6, brightness: 0.9, alpha: 1).setFill()
                UIBezierPath(roundedRect: CGRect(x: 472 + i * 64, y: 906, width: 52, height: 52), cornerRadius: 12).fill()
            }
            if cursor {
                UIColor.black.setFill()
                c.cgContext.fillEllipse(in: CGRect(x: 760 + 120 * cos(Double(tick) / 12), y: 480 + 90 * sin(Double(tick) / 12), width: 14, height: 14))
            }
        }.cgImage
    }

    func push(_ image: CGImage, seq: Int, at: TimeInterval, roundTrip: Int) async -> ScreenVideoPush? {
        guard let session else { return nil }
        var made: CVPixelBuffer?
        let attrs = [kCVPixelBufferCGBitmapContextCompatibilityKey: true, kCVPixelBufferIOSurfacePropertiesKey: [:] as CFDictionary] as CFDictionary
        CVPixelBufferCreate(nil, Int(size.width), Int(size.height), kCVPixelFormatType_32BGRA, attrs, &made)
        guard let made else { return nil }
        CVPixelBufferLockBaseAddress(made, [])
        CGContext(data: CVPixelBufferGetBaseAddress(made), width: Int(size.width), height: Int(size.height), bitsPerComponent: 8,
                  bytesPerRow: CVPixelBufferGetBytesPerRow(made), space: CGColorSpaceCreateDeviceRGB(),
                  bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue)?
            .draw(image, in: CGRect(origin: .zero, size: size))
        CVPixelBufferUnlockBaseAddress(made, [])
        return await withCheckedContinuation { done in
            let status = VTCompressionSessionEncodeFrame(session, imageBuffer: made, presentationTimeStamp: CMTime(seconds: at, preferredTimescale: 1_000_000),
                                                         duration: .invalid, frameProperties: nil, infoFlagsOut: nil) { status, _, sample in
                done.resume(returning: status == noErr ? sample.flatMap { Self.wire($0, seq: seq, at: at, roundTrip: roundTrip, size: self.size) } : nil)
            }
            if status != noErr { done.resume(returning: nil) }
            // This encoder holds frames back until told not to.
            VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: .invalid)
        }
    }

    /// As the desktop puts it on the wire.
    private static func wire(_ sample: CMSampleBuffer, seq: Int, at: TimeInterval, roundTrip: Int, size: CGSize) -> ScreenVideoPush? {
        guard let block = CMSampleBufferGetDataBuffer(sample) else { return nil }
        var bytes = Data(count: CMBlockBufferGetDataLength(block))
        let length = bytes.count
        _ = bytes.withUnsafeMutableBytes { CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: length, destination: $0.baseAddress!) }
        let first = (CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[CFString: Any]])?.first
        let key = !((first?[kCMSampleAttachmentKey_NotSync] as? Bool) ?? false)
        var json: [String: Any] = ["seq": seq, "ptsUs": Int64(at * 1_000_000), "keyframe": key, "roundTripMs": roundTrip,
                                   "width": Int(size.width), "height": Int(size.height), "data": bytes.base64EncodedString()]
        if key, let format = CMSampleBufferGetFormatDescription(sample) {
            for (i, name) in ["sps", "pps"].enumerated() {
                var p: UnsafePointer<UInt8>?, n = 0
                CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, parameterSetIndex: i, parameterSetPointerOut: &p, parameterSetSizeOut: &n,
                                                                   parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil)
                if let p { json[name] = Data(bytes: p, count: n).base64EncodedString() }
            }
        }
        return (try? JSONSerialization.data(withJSONObject: json)).flatMap { try? JSONDecoder().decode(ScreenVideoPush.self, from: $0) }
    }
}
#endif
