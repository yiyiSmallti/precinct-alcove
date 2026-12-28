import AppKit
import ApplicationServices
import AudioToolbox
import AVFoundation
import CoreGraphics
import CoreMedia
import Foundation
import ScreenCaptureKit
import VideoToolbox

// alcove-screen-helper: macOS 13+ ScreenCaptureKit + VideoToolbox H.264 +
// AudioToolbox AAC-LC + CGEvent mouse/keyboard helper for Alcove Remote Desktop.
//
// Phone display: see PhoneDisplay.swift.
//
// Wire framing on stdout:
//   [type: 1B][length: 4B big-endian][payload: length bytes]
//   type 0x01: UTF-8 JSON control/status message
//   type 0x02: Video H.264 frame:
//              [ptsUs:8B BE][flags:1B (bit0=keyframe)][w:2B BE][h:2B BE]
//              [spsLen:2B BE][ppsLen:2B BE][sps][pps][avccData]
//   type 0x03: Audio AAC-LC frame:
//              [ptsUs:8B BE][sampleRate:4B BE][channels:1B][aacData]
//
// Commands on stdin: newline-delimited JSON objects.

let stdoutLock = NSLock()

func writeFrame(type: UInt8, payload: Data) {
    stdoutLock.lock()
    defer { stdoutLock.unlock() }
    var header = Data(capacity: 5)
    header.append(type)
    var lenBE = UInt32(payload.count).bigEndian
    withUnsafeBytes(of: &lenBE) { header.append(contentsOf: $0) }
    writeAll(fd: STDOUT_FILENO, data: header)
    writeAll(fd: STDOUT_FILENO, data: payload)
}

func writeAll(fd: Int32, data: Data) {
    data.withUnsafeBytes { raw in
        guard let base = raw.baseAddress else { return }
        var sent = 0
        while sent < data.count {
            let n = Darwin.write(fd, base.advanced(by: sent), data.count - sent)
            if n <= 0 {
                if errno == EINTR { continue }
                break
            }
            sent += n
        }
    }
}

func sendJSON<T: Encodable>(_ obj: T) {
    if let data = try? JSONEncoder().encode(obj) {
        writeFrame(type: 0x01, payload: data)
    }
}

struct PermissionsInfo: Codable {
    var screenRecording: Bool
    var accessibility: Bool
}

struct DisplayInfo: Codable {
    var id: UInt32
    var name: String
    var width: Int
    var height: Int
    var main: Bool
}

struct ControlReply: Codable {
    var type: String // "list", "windows", "started", "changed", "state", "stopped", "clipboard", "error"
    var displays: [DisplayInfo]?
    var permissions: PermissionsInfo?
    var displayId: UInt32?
    var width: Int?
    var height: Int?
    var fps: Int?
    var videoCodec: String?
    var audioCodec: String?
    var sampleRate: Int?
    var channels: Int?
    var clipboard: Bool? // clipboardGet and clipboardSet are known
    var canWindow: Bool? // "windows" and windowId are known
    var canFocus: Bool?
    var canPhoneDisplay: Bool?
    var localCursor: Bool?
    var inputFeedback: Bool?
    var inputAck: UInt64?
    var keyLayout: String?
    var cursor: PointerImage?
    // What "started" and "changed" show.
    var pointWidth: Int?
    var pointHeight: Int?
    var windowId: UInt32?
    var phoneDisplay: Bool?
    var note: String? // for the person: why it is not what was asked for
    var windows: [WindowInfo]?
    // "state", when it changes, and at least once a second as a sign of life.
    var asleep: Bool?
    var holding: Bool? // windows or a display to put back: do not kill
    // "clipboard" answers the command with the same id.
    var id: UInt64?
    var text: String?
    var truncated: Bool?
    var concealed: Bool?
    var error: String?
}

struct StdinCommand: Decodable {
    var cmd: String // "list", "windows", "start", "stop", "keyframe", "input", "clipboardGet", "clipboardSet"
    var id: UInt64? // clipboard commands
    var displayId: UInt32?
    var windowId: UInt32?
    var fitWidth: Double? // the phone's room for the picture, in points
    var fitHeight: Double?
    var maxWidth: Int?
    var fps: Int?
    var bitrateKbps: Int?
    var audio: Bool?
    var preview: Bool?
    var localCursor: Bool?
    var thumbnails: Bool?
    var scope: String?
    var previous: Bool?
    var inputID: UInt64?
    // Input fields
    var kind: String?
    var x: Double?
    var y: Double?
    var deltaX: Double?
    var deltaY: Double?
    var keyCode: UInt16?
    var modifiers: UInt32?
    var text: String?
}

func currentPermissions() -> PermissionsInfo {
    PermissionsInfo(
        screenRecording: CGPreflightScreenCaptureAccess(),
        accessibility: AXIsProcessTrusted()
    )
}

func requestPermission(_ kind: String) -> PermissionsInfo {
    switch kind {
    case "screenRecording":
        _ = CGRequestScreenCaptureAccess()
    case "accessibility":
        let opts = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary
        _ = AXIsProcessTrustedWithOptions(opts)
    default:
        break
    }
    return currentPermissions()
}

// MARK: - H.264 Hardware Encoder (VideoToolbox)

final class H264Encoder {
    private var session: VTCompressionSession?
    private let width: Int32
    private let height: Int32
    private var forceKeyframe = false
    private let lock = NSLock()
    private let clock: StreamClock
    private var last: CVImageBuffer?
    private var lastPTS = CMTime.invalid

    init(width: Int, height: Int, fps: Int, bitrateKbps: Int, clock: StreamClock) throws {
        self.clock = clock
        self.width = Int32(width)
        self.height = Int32(height)

        var s: VTCompressionSession?
        let encoderSpec: [CFString: Any] = [
            kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: true
        ]
        let status = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            width: self.width,
            height: self.height,
            codecType: kCMVideoCodecType_H264,
            encoderSpecification: encoderSpec as CFDictionary,
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: { refcon, _, status, _, sampleBuffer in
                guard status == noErr, let refcon, let sb = sampleBuffer else { return }
                let enc = Unmanaged<H264Encoder>.fromOpaque(refcon).takeUnretainedValue()
                enc.handleEncoded(sb)
            },
            refcon: Unmanaged.passUnretained(self).toOpaque(),
            compressionSessionOut: &s
        )
        guard status == noErr, let session = s else {
            throw NSError(domain: "H264Encoder", code: Int(status), userInfo: [NSLocalizedDescriptionKey: "VTCompressionSessionCreate failed (\(status))"])
        }
        self.session = session

        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_Main_AutoLevel)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: NSNumber(value: fps))
        // The host also requests an IDR after a dropped frame.
        let seconds = 2
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_MaxKeyFrameInterval, value: NSNumber(value: fps * seconds))
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, value: NSNumber(value: Double(seconds)))
        setBitrate(kbps: bitrateKbps > 0 ? bitrateKbps : 8000)
        VTCompressionSessionPrepareToEncodeFrames(session)
    }

    /// Dynamically updates target bitrate on the running VideoToolbox session.
    func setBitrate(kbps: Int) {
        guard let session else { return }
        let clampedKbps = max(160, kbps)
        let bps = Int64(clampedKbps) * 1000
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate, value: NSNumber(value: bps))
        let peak = max(Int64(64_000), bps / 8) * 2
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_DataRateLimits, value: [NSNumber(value: peak), NSNumber(value: 1)] as CFArray)
    }

    func requestKeyframe() {
        lock.lock()
        forceKeyframe = true
        lock.unlock()
    }

    // The three below run on the capture's video queue only.

    func encode(sampleBuffer: CMSampleBuffer) {
        guard let image = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        encode(image, pts: CMSampleBufferGetPresentationTimeStamp(sampleBuffer), duration: CMSampleBufferGetDuration(sampleBuffer))
    }

    /// A still screen sends no frame that could become the keyframe asked
    /// for, so the last one is sent again.
    func repeatForKeyframe() {
        lock.lock()
        let due = forceKeyframe
        lock.unlock()
        guard due, let last else { return }
        encode(last, pts: CMClockGetTime(CMClockGetHostTimeClock()), duration: .invalid)
    }

    private func encode(_ image: CVImageBuffer, pts: CMTime, duration: CMTime) {
        guard let session else { return }
        last = image
        // A repeated frame may be stamped later than the one that follows it.
        var pts = pts
        if lastPTS.isValid, pts <= lastPTS { pts = CMTimeAdd(lastPTS, CMTime(value: 1, timescale: 1_000_000)) }
        lastPTS = pts
        lock.lock()
        let kf = forceKeyframe
        forceKeyframe = false
        lock.unlock()

        var props: CFDictionary?
        if kf {
            props = [kVTEncodeFrameOptionKey_ForceKeyFrame: kCFBooleanTrue] as CFDictionary
        }
        VTCompressionSessionEncodeFrame(
            session,
            imageBuffer: image,
            presentationTimeStamp: pts,
            duration: duration,
            frameProperties: props,
            sourceFrameRefcon: nil,
            infoFlagsOut: nil
        )
    }

    private func handleEncoded(_ sb: CMSampleBuffer) {
        guard CMSampleBufferDataIsReady(sb) else { return }
        guard let dataBuffer = CMSampleBufferGetDataBuffer(sb) else { return }

        var isKeyframe = false
        if let attachments = CMSampleBufferGetSampleAttachmentsArray(sb, createIfNecessary: false) as? [[CFString: Any]],
           let first = attachments.first {
            let notSync = (first[kCMSampleAttachmentKey_NotSync] as? Bool) ?? false
            isKeyframe = !notSync
        }

        var spsData = Data()
        var ppsData = Data()
        if isKeyframe, let fmt = CMSampleBufferGetFormatDescription(sb) {
            var spsPtr: UnsafePointer<UInt8>?
            var spsLen = 0
            var ppsPtr: UnsafePointer<UInt8>?
            var ppsLen = 0
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, parameterSetIndex: 0, parameterSetPointerOut: &spsPtr, parameterSetSizeOut: &spsLen, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let p = spsPtr {
                spsData = Data(bytes: p, count: spsLen)
            }
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, parameterSetIndex: 1, parameterSetPointerOut: &ppsPtr, parameterSetSizeOut: &ppsLen, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let p = ppsPtr {
                ppsData = Data(bytes: p, count: ppsLen)
            }
        }

        let totalLen = CMBlockBufferGetDataLength(dataBuffer)
        guard totalLen > 0 else { return }
        var frameBytes = Data(count: totalLen)
        let copyStatus = frameBytes.withUnsafeMutableBytes { raw -> OSStatus in
            guard let base = raw.baseAddress else { return OSStatus(-1) }
            return CMBlockBufferCopyDataBytes(dataBuffer, atOffset: 0, dataLength: totalLen, destination: base)
        }
        guard copyStatus == kCMBlockBufferNoErr else { return }

        let pts = CMSampleBufferGetPresentationTimeStamp(sb)
        let ptsUs = clock.microseconds(pts)

        var payload = Data(capacity: 17 + spsData.count + ppsData.count + totalLen)
        var ptsBE = ptsUs.bigEndian
        withUnsafeBytes(of: &ptsBE) { payload.append(contentsOf: $0) }
        payload.append(isKeyframe ? 1 : 0)
        var wBE = UInt16(width).bigEndian
        var hBE = UInt16(height).bigEndian
        var spsBE = UInt16(spsData.count).bigEndian
        var ppsBE = UInt16(ppsData.count).bigEndian
        withUnsafeBytes(of: &wBE) { payload.append(contentsOf: $0) }
        withUnsafeBytes(of: &hBE) { payload.append(contentsOf: $0) }
        withUnsafeBytes(of: &spsBE) { payload.append(contentsOf: $0) }
        withUnsafeBytes(of: &ppsBE) { payload.append(contentsOf: $0) }
        payload.append(spsData)
        payload.append(ppsData)
        payload.append(frameBytes)

        writeFrame(type: 0x02, payload: payload)
    }

    func close() {
        if let s = session {
            VTCompressionSessionCompleteFrames(s, untilPresentationTimeStamp: .invalid)
            VTCompressionSessionInvalidate(s)
            session = nil
        }
        last = nil
    }
}

/// Counts from the first frame of a start and goes on through the restarts
/// in between, which the phone need not notice.
final class StreamClock {
    private let lock = NSLock()
    private var start: CMTime?

    func microseconds(_ pts: CMTime) -> Int64 {
        lock.lock()
        defer { lock.unlock() }
        if start == nil { start = pts }
        return Int64(CMTimeGetSeconds(CMTimeSubtract(pts, start!)) * 1_000_000.0)
    }
}

// MARK: - AAC-LC Audio Encoder (AVAudioConverter)

final class AACEncoder {
    private var converter: AVAudioConverter?
    private var inFormat: AVAudioFormat?
    private let outFormat: AVAudioFormat
    private var pcmRing = Data()
    private let sampleRate: Double
    private let channels: UInt32
    private let clock: StreamClock
    private let bitrate: Int

    init(sampleRate: Int = 48000, channels: Int = 2, bitrate: Int = 128000, clock: StreamClock) throws {
        self.clock = clock
        self.sampleRate = Double(sampleRate)
        self.channels = UInt32(channels)
        var outDesc = AudioStreamBasicDescription(
            mSampleRate: self.sampleRate,
            mFormatID: kAudioFormatMPEG4AAC,
            mFormatFlags: 0,
            mBytesPerPacket: 0,
            mFramesPerPacket: 1024,
            mBytesPerFrame: 0,
            mChannelsPerFrame: self.channels,
            mBitsPerChannel: 0,
            mReserved: 0
        )
        guard let outFmt = AVAudioFormat(streamDescription: &outDesc) else {
            throw NSError(domain: "AACEncoder", code: -1, userInfo: [NSLocalizedDescriptionKey: "Failed to create AAC format"])
        }
        self.outFormat = outFmt
        // Note: converter is initialized lazily from the first incoming SCStream audio ASBD.
        self.bitrate = bitrate
    }

    func encode(sampleBuffer: CMSampleBuffer) {
        guard let fmtDesc = CMSampleBufferGetFormatDescription(sampleBuffer),
              let asbdPtr = CMAudioFormatDescriptionGetStreamBasicDescription(fmtDesc) else { return }

        if converter == nil {
            guard let srcFmt = AVAudioFormat(streamDescription: asbdPtr),
                  let conv = AVAudioConverter(from: srcFmt, to: outFormat) else { return }
            conv.bitRate = bitrate
            self.inFormat = srcFmt
            self.converter = conv
        }
        guard let converter, let inFormat else { return }

        let numSamples = CMSampleBufferGetNumSamples(sampleBuffer)
        guard numSamples > 0 else { return }

        guard let pcmBuf = AVAudioPCMBuffer(pcmFormat: inFormat, frameCapacity: AVAudioFrameCount(numSamples)) else { return }
        pcmBuf.frameLength = AVAudioFrameCount(numSamples)

        var blockBuf: CMBlockBuffer?
        var ablSize = 0
        CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
            sampleBuffer,
            bufferListSizeNeededOut: &ablSize,
            bufferListOut: nil,
            bufferListSize: 0,
            blockBufferAllocator: nil,
            blockBufferMemoryAllocator: nil,
            flags: 0,
            blockBufferOut: nil
        )
        let ablRaw = UnsafeMutableRawPointer.allocate(byteCount: max(ablSize, MemoryLayout<AudioBufferList>.size), alignment: MemoryLayout<AudioBufferList>.alignment)
        defer { ablRaw.deallocate() }
        let ablPtr = ablRaw.assumingMemoryBound(to: AudioBufferList.self)
        let status = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
            sampleBuffer,
            bufferListSizeNeededOut: nil,
            bufferListOut: ablPtr,
            bufferListSize: ablSize,
            blockBufferAllocator: kCFAllocatorDefault,
            blockBufferMemoryAllocator: kCFAllocatorDefault,
            flags: kCMSampleBufferFlag_AudioBufferList_Assure16ByteAlignment,
            blockBufferOut: &blockBuf
        )
        guard status == noErr else { return }

        let srcABL = UnsafeMutableAudioBufferListPointer(ablPtr)
        let dstABL = UnsafeMutableAudioBufferListPointer(pcmBuf.mutableAudioBufferList)
        for i in 0..<min(srcABL.count, dstABL.count) {
            if let s = srcABL[i].mData, let d = dstABL[i].mData {
                memcpy(d, s, min(Int(srcABL[i].mDataByteSize), Int(dstABL[i].mDataByteSize)))
            }
        }

        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        let ptsUs = clock.microseconds(pts)

        let outBuf = AVAudioCompressedBuffer(format: outFormat, packetCapacity: 4, maximumPacketSize: 2048)
        var provided = false
        var err: NSError?
        let convStatus = converter.convert(to: outBuf, error: &err) { _, outStatus in
            if provided {
                outStatus.pointee = .noDataNow
                return nil
            }
            provided = true
            outStatus.pointee = .haveData
            return pcmBuf
        }
        guard (convStatus == .haveData || convStatus == .inputRanDry), outBuf.byteLength > 0 else { return }

        let aacData = Data(bytes: outBuf.data, count: Int(outBuf.byteLength))
        var payload = Data(capacity: 13 + aacData.count)
        var ptsBE = ptsUs.bigEndian
        var srBE = UInt32(sampleRate).bigEndian
        withUnsafeBytes(of: &ptsBE) { payload.append(contentsOf: $0) }
        withUnsafeBytes(of: &srBE) { payload.append(contentsOf: $0) }
        payload.append(UInt8(channels))
        payload.append(aacData)
        writeFrame(type: 0x03, payload: payload)
    }

    func close() {
        converter = nil
    }
}

// MARK: - ScreenCaptureKit Capture Controller

/// All methods but the stream's callbacks run one after another, from the
/// loop at the end of this file.
final class ScreenController: NSObject, SCStreamOutput, SCStreamDelegate {
    private enum Source: Equatable {
        case display(CGDirectDisplayID)
        case window(CGWindowID, pid_t)
    }

    /// What the viewer asked for.
    private struct Wish {
        var display = CGDirectDisplayID()
        var maxWidth = 0
        var fps = 60
        var kbps = 8000
        var audio = false
        var localCursor = false
        var preview = false
    }

    private var inputAck: UInt64?
    private var reportedAck: UInt64?
    private var pointerImage: PointerImage?
    private var samplePointerUntil: TimeInterval = 0
    private var thumbnailTask: Task<Void, Never>?

    var onStreamStopped: ((SCStream, Error) -> Void)?

    private var stream: SCStream?
    private var config: SCStreamConfiguration?
    // Used on videoQueue; swapped there too.
    private var videoEncoder: H264Encoder?
    private var audioEncoder: AACEncoder?
    private var wish = Wish()
    private var source: Source?
    /// The part of the Mac, in global points, that the picture is of. Clicks
    /// go by it, so it changes only together with the picture.
    private var shown: CGRect = .zero
    private var pixels: CGSize = .zero
    private var picture = (width: 0, height: 0)
    private var clocks = (video: StreamClock(), audio: StreamClock())

    private let watchLock = NSLock()
    private var watch = CaptureWatch()
    private var asleep = false
    private var troubles = 0
    private var lastTrouble: TimeInterval = 0
    private var resized: CGSize?
    private var offScreen = 0

    private let borrowed = BorrowedWindows()
    private var phone: PhoneDisplay?
    /// When what was moved for the phone goes back, once nobody watches. A
    /// phone that reconnects finds it as it was.
    private var giveBackAt: TimeInterval?
    private static let grace: TimeInterval = 12

    private var lastPress: (button: CGMouseButton, at: CGPoint, time: TimeInterval, clicks: Int64)?
    private var leftHeldAt: CGPoint?
    private let videoQueue = DispatchQueue(label: "alcove.screen.video", qos: .userInteractive)
    private let audioQueue = DispatchQueue(label: "alcove.screen.audio", qos: .userInteractive)

    private var now: TimeInterval { ProcessInfo.processInfo.systemUptime }
    private var holding: Bool { phone != nil || !borrowed.isEmpty }

    // Listing monitors needs neither the window inventory nor a ReplayKit
    // session. Only start() asks ScreenCaptureKit for shareable content.
    func listDisplays() {
        let main = CGMainDisplayID()
        // The phone's own display is not one to pick.
        let ids = onlineDisplays().filter { !isPhoneDisplay($0) && CGDisplayIsActive($0) != 0 }
        guard !ids.isEmpty || phone != nil else {
            sendJSON(ControlReply(type: "list", displays: [], permissions: currentPermissions(), error: "未找到可用显示器"))
            return
        }
        let displays = ids.enumerated().map { index, id in
            let bounds = CGDisplayBounds(id)
            return DisplayInfo(id: id, name: id == main ? "主显示器" : "显示器 \(index + 1)",
                               width: Int(bounds.width), height: Int(bounds.height), main: id == main)
        }
        sendJSON(ControlReply(type: "list", displays: displays, permissions: currentPermissions(), clipboard: true,
                              canWindow: true, canFocus: true, canPhoneDisplay: phoneDisplaysAvailable()))
    }

    func listWindows(thumbnails: Bool, scope: String?, id: UInt64?) async {
        thumbnailTask?.cancel()
        let apps = scope == "apps", switching = apps || scope == "switcher"
        let seen = Array((switching ? choices(apps: apps) : windowsOnScreen()).prefix(apps ? 12 : 80))
        let icons = switching && !thumbnails ? await appIcons(seen) : [:]
        let list = seen.map {
            WindowInfo(id: $0.id, app: $0.app, title: apps ? "" : String($0.title.prefix(200)),
                       width: Int($0.frame.width), height: Int($0.frame.height), icon: icons[$0.pid])
        }
        guard #available(macOS 14.0, *), !apps, thumbnails, !wish.preview, stream != nil, !list.isEmpty else {
            sendJSON(ControlReply(type: "windows", permissions: currentPermissions(), windows: list, id: id))
            return
        }
        // Never make input wait for thumbnail captures. An obsolete response is discarded.
        thumbnailTask = Task {
            let enriched = await windowThumbnails(list, seen: seen)
            if !Task.isCancelled {
                sendJSON(ControlReply(type: "windows", permissions: currentPermissions(), windows: enriched, id: id))
            }
        }
    }

    private func choices(apps: Bool) -> [SeenWindow] {
        guard stream != nil, !wish.preview, case .display? = source, AXIsProcessTrusted() else { return [] }
        return switchableWindows(windowsOnScreen(), in: shown, apps: apps)
    }

    /// Recheck the live display before raising. A stale button must never
    /// activate another desktop, change the capture or move a window.
    func focus(_ cmd: StdinCommand) async {
        let previous = cmd.previous == true
        let visible = choices(apps: previous)
        let target = previous ? visible.dropFirst().first : visible.first { $0.id == cmd.windowId }
        if let target {
            raise(target)
            for _ in 0..<8 {
                if choices(apps: false).first?.id == target.id {
                    sendJSON(ControlReply(type: "focus", id: cmd.id))
                    return
                }
                try? await Task.sleep(nanoseconds: 40_000_000)
            }
        }
        sendJSON(ControlReply(type: "focus", id: cmd.id, error: "无法切换到这个窗口"))
    }

    // MARK: Starting

    func start(_ cmd: StdinCommand) async {
        await closeStream()
        inputAck = nil
        reportedAck = nil
        pointerImage = nil
        samplePointerUntil = 0
        giveBackAt = nil
        troubles = 0
        clocks = (StreamClock(), StreamClock())
        wish = Wish(display: cmd.displayId ?? 0, maxWidth: cmd.maxWidth ?? 0, fps: cmd.fps ?? 60,
                    kbps: (cmd.bitrateKbps ?? 0) > 0 ? cmd.bitrateKbps! : 8000, audio: cmd.audio ?? true,
                    localCursor: cmd.localCursor == true && AXIsProcessTrusted(), preview: cmd.preview == true)
        let fit = phoneDisplaySize(cmd.fitWidth ?? 0, cmd.fitHeight ?? 0)
        var note: String?
        var fresh = false

        if let id = cmd.windowId, id != 0 {
            await dropPhoneDisplay()
            if let w = window(id) {
                note = await show(w, fit: fit)
            } else {
                borrowed.giveBack()
                source = nil
                note = Self.windowGone
            }
        } else {
            // A window that was shown alone goes back first.
            if phone == nil { borrowed.giveBack() }
            source = nil
            if let fit {
                (fresh, note) = await makePhoneDisplay(fit)
            } else {
                await dropPhoneDisplay()
            }
        }
        do {
            try await openStream()
            tell("started", note: note)
            if fresh, let phone {
                // With the picture already up: some apps are slow to answer.
                let room = await visibleFrame(of: phone.id)
                borrowed.gather(into: CGDisplayBounds(phone.id), room: room)
            }
        } catch {
            fail("启动屏幕共享失败：\(error.localizedDescription)")
        }
        reportState(always: true)
    }

    private static let windowGone = "这个窗口已经关闭，正在显示整个屏幕"
    private static let needsAccess = "电脑还没授予「辅助功能」权限，不能改变窗口大小"

    private func show(_ w: SeenWindow, fit: CGSize?) async -> String? {
        if source != .window(w.id, w.pid) || fit == nil { borrowed.giveBack() }
        source = .window(w.id, w.pid)
        offScreen = 0
        resized = nil
        raise(w)
        guard let fit else { return nil }
        guard AXIsProcessTrusted() else { return Self.needsAccess }
        let now = window(w.id) ?? w
        let room = await visibleFrame(of: display(at: CGPoint(x: now.frame.midX, y: now.frame.midY)))
        guard let got = borrowed.fit(now, to: fit, room: room) else { return "这个窗口不能改变大小" }
        // The window server hears of it a moment later.
        for _ in 0..<20 {
            if let w = window(w.id), near(w.frame, got) { break }
            try? await Task.sleep(nanoseconds: 25_000_000)
        }
        return nil
    }

    /// Whether there is a new one, and why there is none.
    private func makePhoneDisplay(_ shape: CGSize) async -> (Bool, String?) {
        let size = roomyDisplaySize(shape)
        if let phone, phone.isThere, phone.size == size { return (false, nil) }
        guard AXIsProcessTrusted() else {
            await dropPhoneDisplay()
            return (false, "电脑还没授予「辅助功能」权限，不能把窗口放到手机屏幕上")
        }
        let old = phone
        let edge = old == nil ? windowsToSettle() : []
        if old == nil { borrowed.remember() }
        do {
            // The other way round the phone needs another display; for a
            // moment both are there.
            phone = try await PhoneDisplay.make(size, slot: old.map { 1 - $0.slot } ?? 0)
            if let old {
                if let phone {
                    let room = await visibleFrame(of: phone.id)
                    borrowed.gather(into: CGDisplayBounds(phone.id), room: room)
                }
                old.close()
            }
            return (true, nil)
        } catch {
            await dropPhoneDisplay()
            // It may have been there for a moment.
            await settle(edge)
            return (false, "没能适配手机屏幕：\((error as? PhoneDisplayError)?.words ?? error.localizedDescription)")
        }
    }

    private func dropPhoneDisplay() async {
        guard let old = phone else { return }
        phone = nil
        let home = borrowed.giveBack(leaving: CGDisplayBounds(old.id))
        let moved = windowsToSettle(without: old.id, home: home)
        old.close()
        for _ in 0..<40 where onlineDisplays().contains(old.id) {
            try? await Task.sleep(nanoseconds: 50_000_000)
        }
        await settle(moved)
    }

    // MARK: The stream

    /// Captures `source`, or the phone's display, or the one wished for, as
    /// it is right now.
    private func openStream(byWatch: Bool = false) async throws {
        var content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        var target: CGDirectDisplayID
        var area: CGRect?
        var only: SCRunningApplication?
        if case .window(let id, let pid)? = source, let w = window(id) {
            target = display(at: CGPoint(x: w.frame.midX, y: w.frame.midY))
            area = w.frame.intersection(CGDisplayBounds(target))
            only = content.applications.first { $0.processID == pid }
        } else if let phone {
            target = phone.id
        } else {
            target = wish.display != 0 ? wish.display : CGMainDisplayID()
        }
        // A display that has just come takes a moment to be listed.
        for _ in 0..<30 where phone?.id == target && !content.displays.contains(where: { $0.displayID == target }) {
            try await Task.sleep(nanoseconds: 100_000_000)
            content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        }
        if !content.displays.contains(where: { $0.displayID == target }) {
            target = CGMainDisplayID()
            area = nil
        }
        guard let display = content.displays.first(where: { $0.displayID == target }) ?? content.displays.first else {
            throw NSError(domain: "alcove.screen", code: 1, userInfo: [NSLocalizedDescriptionKey: "未找到可用显示器"])
        }
        let bounds = CGDisplayBounds(display.displayID)
        let sharp = Self.pixels(of: display.displayID)
        // Half a point of a window at the display's edge is no picture.
        if let a = area, a.width < 40 || a.height < 40 { area = nil }
        if area == nil, case .window? = source { source = nil }
        if source == nil { source = .display(display.displayID) }
        let rect = area ?? bounds
        let size = CGSize(width: rect.width * sharp.width / max(1, bounds.width), height: rect.height * sharp.height / max(1, bounds.height))
        let out = pictureSize(size, most: wish.maxWidth)
        let fps = max(10, min(wish.fps > 0 ? wish.fps : 60, 120))

        let vEnc = try H264Encoder(width: out.width, height: out.height, fps: fps, bitrateKbps: wish.kbps, clock: clocks.video)
        let aEnc = wish.audio ? try AACEncoder(bitrate: 128000, clock: clocks.audio) : nil
        // The app's menus and sheets belong to its window; other apps do not.
        let filter = area != nil && only != nil
            ? SCContentFilter(display: display, including: [only!], exceptingWindows: [])
            : SCContentFilter(display: display, excludingWindows: [])
        let cfg = SCStreamConfiguration()
        cfg.width = out.width
        cfg.height = out.height
        if area != nil { cfg.sourceRect = rect.offsetBy(dx: -bounds.minX, dy: -bounds.minY) }
        cfg.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(fps))
        // One more than before: the encoder keeps the last frame.
        cfg.queueDepth = 4
        cfg.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
        // Only hide the system pointer after an explicit local-cursor request.
        cfg.showsCursor = !wish.localCursor
        cfg.capturesAudio = wish.audio
        if wish.audio {
            cfg.sampleRate = 48000
            cfg.channelCount = 2
        }

        let s = SCStream(filter: filter, configuration: cfg, delegate: self)
        try s.addStreamOutput(self, type: .screen, sampleHandlerQueue: videoQueue)
        if wish.audio { try s.addStreamOutput(self, type: .audio, sampleHandlerQueue: audioQueue) }
        videoQueue.sync { videoEncoder = vEnc }
        audioQueue.sync { audioEncoder = aEnc }
        stream = s
        config = cfg
        shown = rect
        pixels = sharp
        picture = out
        watchLock.withLock { watch.started(at: now, byWatch: byWatch) }
        do {
            try await s.startCapture()
        } catch {
            await closeStream()
            throw error
        }
    }

    private static func pixels(of id: CGDirectDisplayID) -> CGSize {
        let b = CGDisplayBounds(id)
        guard let m = CGDisplayCopyDisplayMode(id), m.width > 0 else { return b.size }
        // The mode of a turned display is still the unturned one.
        let sharp = Double(m.pixelWidth) / Double(m.width)
        return CGSize(width: b.width * sharp, height: b.height * sharp)
    }

    private func closeStream() async {
        thumbnailTask?.cancel()
        thumbnailTask = nil
        // A viewer that went away mid-drag must not leave the button down.
        if let pt = leftHeldAt {
            postMouse(.leftMouseUp, at: pt, button: .left, flags: [])
        }
        let s = stream
        stream = nil
        config = nil
        if let s { try? await s.stopCapture() }
        videoQueue.sync {
            videoEncoder?.close()
            videoEncoder = nil
        }
        audioQueue.sync {
            audioEncoder?.close()
            audioEncoder = nil
        }
    }

    /// The same again, for whatever is there now.
    private func reopen(byWatch: Bool = false, note: String? = nil) async {
        let before = (shown.size, picture.width, picture.height, source)
        await closeStream()
        do {
            try await openStream(byWatch: byWatch)
            if note != nil || before != (shown.size, picture.width, picture.height, source) { tell("changed", note: note) }
        } catch {
            fail("屏幕共享中断：\(error.localizedDescription)")
        }
    }

    private func tell(_ type: String, note: String?) {
        var id = CGDirectDisplayID(), windowID: UInt32?
        switch source {
        case .display(let d)?: id = d
        case .window(let w, _)?:
            windowID = w
            id = display(at: CGPoint(x: shown.midX, y: shown.midY))
        case nil: break
        }
        let onPhone = phone != nil && phone?.id == id
        // The phone's own display is on no list; name the one it stands for.
        if onPhone { id = wish.display != 0 ? wish.display : CGMainDisplayID() }
        sendJSON(ControlReply(
            type: type,
            permissions: currentPermissions(),
            displayId: id,
            width: picture.width,
            height: picture.height,
            fps: max(10, min(wish.fps > 0 ? wish.fps : 60, 120)),
            videoCodec: "h264",
            audioCodec: wish.audio ? "aac" : nil,
            sampleRate: wish.audio ? 48000 : nil,
            channels: wish.audio ? 2 : nil,
            clipboard: true,
            localCursor: wish.localCursor,
            inputFeedback: !wish.preview,
            pointWidth: Int(shown.width),
            pointHeight: Int(shown.height),
            windowId: windowID,
            phoneDisplay: onPhone,
            note: note
        ))
    }

    private func fail(_ words: String) {
        if holding { giveBackAt = now + Self.grace }
        sendJSON(ControlReply(type: "error", permissions: currentPermissions(), error: words))
    }

    func stop() async {
        await closeStream()
        if holding { giveBackAt = now + Self.grace }
        sendJSON(ControlReply(type: "stopped", permissions: currentPermissions()))
        reportState(always: true)
    }

    /// Alcove is gone, or wants this process to go.
    func end() async {
        await closeStream()
        await giveBack()
    }

    private func giveBack() async {
        giveBackAt = nil
        await dropPhoneDisplay()
        borrowed.giveBack()
        source = nil
    }

    // MARK: Looking after it

    private var ticks = 0

    /// Four times a second.
    func tick() async {
        ticks += 1
        if let at = giveBackAt, now >= at {
            await giveBack()
            reportState(always: true)
        }
        var changed: PointerImage?
        if stream != nil, wish.localCursor, !wish.preview, now <= samplePointerUntil,
           let current = await PointerImage.current(), current != pointerImage {
            pointerImage = current
            changed = current
        }
        reportState(always: ticks % 4 == 0 || reportedAck != inputAck || changed != nil, cursor: changed)
        guard stream != nil else { return }
        switch source {
        case .window(let id, _)?: await followWindow(id)
        case .display(let id)?: await followDisplay(id)
        case nil: break
        }
        guard stream != nil else { return }
        let verdict = watchLock.withLock { () -> CaptureWatch.Verdict in
            if asleep { watch.excused(at: now) }
            return watch.judge(at: now)
        }
        switch verdict {
        case .fine: break
        case .restart: await reopen(byWatch: true)
        case .dead:
            await closeStream()
            fail("屏幕共享中断：macOS 没有再送来画面")
        }
    }

    private func reportState(always: Bool, cursor: PointerImage? = nil) {
        let id = display(at: CGPoint(x: shown.midX, y: shown.midY))
        let sleeping = stream != nil && CGDisplayIsAsleep(id) != 0
        guard always || sleeping != asleep else { return }
        asleep = sleeping
        let layout = stream != nil && !wish.preview ? shortcutLayout(NSWorkspace.shared.frontmostApplication?.bundleIdentifier) : nil
        reportedAck = inputAck
        sendJSON(ControlReply(type: "state", inputAck: inputAck, keyLayout: layout, cursor: cursor, asleep: sleeping, holding: holding))
    }

    private func followDisplay(_ id: CGDirectDisplayID) async {
        guard onlineDisplays().contains(id) else {
            let mine = phone?.id == id
            if mine { await dropPhoneDisplay() }
            source = nil
            wish.display = 0
            return await reopen(note: mine ? "手机屏幕被 macOS 收回了，正在显示电脑的屏幕" : "这个显示器已经断开，正在显示主显示器")
        }
        let bounds = CGDisplayBounds(id)
        if bounds.size != shown.size || Self.pixels(of: id) != pixels {
            // The displays may still be settling; go by what two looks agree on.
            if resized == bounds.size {
                resized = nil
                await reopen()
            } else {
                resized = bounds.size
            }
        } else {
            resized = nil
            // Rearranged: the same picture, elsewhere.
            shown = bounds
        }
    }

    private func followWindow(_ id: CGWindowID) async {
        guard let w = window(id) else {
            source = nil
            borrowed.giveBack()
            return await reopen(note: Self.windowGone)
        }
        guard w.onScreen else {
            // Minimized, hidden or on another desktop.
            offScreen += 1
            if offScreen == 3 { raise(w) }
            if offScreen < 12 { return }
            source = nil
            borrowed.giveBack()
            return await reopen(note: "这个窗口已经收起，正在显示整个屏幕")
        }
        offScreen = 0
        let on = display(at: CGPoint(x: w.frame.midX, y: w.frame.midY))
        let bounds = CGDisplayBounds(on)
        let rect = w.frame.intersection(bounds)
        guard rect != shown else {
            resized = nil
            return
        }
        if rect.size == shown.size, bounds.contains(CGPoint(x: shown.midX, y: shown.midY)), let stream, let config {
            config.sourceRect = rect.offsetBy(dx: -bounds.minX, dy: -bounds.minY)
            if (try? await stream.updateConfiguration(config)) != nil { shown = rect }
        } else if resized == rect.size {
            resized = nil
            await reopen()
        } else {
            resized = rect.size
        }
    }

    /// macOS ended the capture. Once more is worth a try by itself, unless
    /// someone at the Mac ended it.
    func streamStopped(_ s: SCStream, _ error: Error) async {
        guard s === stream else { return }
        let code = (error as NSError).code
        let byHand = code == SCStreamError.Code.userDeclined.rawValue || code == -3817 // userStopped, macOS 14
        if now - lastTrouble > 30 { troubles = 0 }
        lastTrouble = now
        troubles += 1
        if byHand || troubles > 2 {
            await closeStream()
            fail(byHand ? "有人在电脑上停止了屏幕共享" : error.localizedDescription)
        } else {
            await reopen()
        }
    }

    func requestKeyframe() {
        let enc = videoQueue.sync { videoEncoder }
        enc?.requestKeyframe()
        videoQueue.asyncAfter(deadline: .now() + 0.05) { [weak self] in
            guard let enc, self?.videoEncoder === enc else { return }
            enc.repeatForKeyframe()
        }
    }

    func setBitrate(_ kbps: Int) {
        wish.kbps = kbps
        videoQueue.sync { videoEncoder?.setBitrate(kbps: kbps) }
    }

    /// Clicks and keys go to whatever is in front, so the window shown alone
    /// has to be.
    private func bringForward() {
        guard case .window(let id, let pid)? = source, NSWorkspace.shared.frontmostApplication?.processIdentifier != pid,
              let w = window(id) else { return }
        raise(w)
        usleep(60_000)
    }

    func injectInput(_ cmd: StdinCommand) {
        guard let kind = cmd.kind, stream != nil, !wish.preview else { return }
        // Report processing by this helper, never the contents or the event itself.
        if let id = cmd.inputID, id > 0, !AXIsProcessTrusted() { return }
        let pt = spot(cmd.x ?? 0.5, cmd.y ?? 0.5, in: shown.isEmpty ? CGDisplayBounds(CGMainDisplayID()) : shown)
        if ["leftDown", "rightDown", "keyDown", "text"].contains(kind) {
            bringForward()
            watchLock.withLock { watch.poked(at: now) }
        }
        let mods = cgEventFlags(cmd.modifiers ?? 0)
        switch kind {
        case "move":
            postMouse(.mouseMoved, at: pt, button: .left, flags: mods)
        case "leftDown":
            postMouse(.leftMouseDown, at: pt, button: .left, flags: mods)
        case "leftUp":
            postMouse(.leftMouseUp, at: pt, button: .left, flags: mods)
        case "leftDrag":
            postMouse(.leftMouseDragged, at: pt, button: .left, flags: mods)
        case "rightDown":
            postMouse(.rightMouseDown, at: pt, button: .right, flags: mods)
        case "rightUp":
            postMouse(.rightMouseUp, at: pt, button: .right, flags: mods)
        case "scroll":
            let dy = Int32((cmd.deltaY ?? 0).rounded())
            let dx = Int32((cmd.deltaX ?? 0).rounded())
            if let ev = CGEvent(scrollWheelEvent2Source: nil, units: .pixel, wheelCount: 2, wheel1: dy, wheel2: dx, wheel3: 0) {
                ev.flags = mods
                ev.post(tap: .cghidEventTap)
            }
        case "keyDown":
            if let kc = cmd.keyCode, let ev = CGEvent(keyboardEventSource: nil, virtualKey: kc, keyDown: true) {
                ev.flags = mods
                ev.post(tap: .cghidEventTap)
            }
        case "keyUp":
            if let kc = cmd.keyCode, let ev = CGEvent(keyboardEventSource: nil, virtualKey: kc, keyDown: false) {
                ev.flags = mods
                ev.post(tap: .cghidEventTap)
            }
        case "text":
            if let text = cmd.text, !text.isEmpty {
                // One event carries at most 20 UTF-16 units; the rest is lost.
                var chunk: [UInt16] = []
                for ch in text {
                    let units = Array(String(ch).utf16)
                    if !chunk.isEmpty, chunk.count + units.count > 20 {
                        postText(chunk)
                        chunk = []
                    }
                    chunk += units
                }
                postText(chunk)
            }
        default:
            return
        }
        if wish.localCursor { samplePointerUntil = now + 0.6 }
        if let id = cmd.inputID, id > 0 { inputAck = id }
    }

    private func postText(_ units: [UInt16]) {
        for down in [true, false] {
            guard let ev = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: down) else { continue }
            ev.keyboardSetUnicodeString(stringLength: units.count, unicodeString: units)
            ev.post(tap: .cghidEventTap)
        }
    }

    /// Counts presses close in time and place, which is how macOS apps tell a
    /// double click from two clicks; posted events do not carry it themselves.
    private func countPress(_ button: CGMouseButton, at pt: CGPoint) {
        let now = ProcessInfo.processInfo.systemUptime
        if let p = lastPress, p.button == button, now - p.time <= NSEvent.doubleClickInterval,
           hypot(p.at.x - pt.x, p.at.y - pt.y) <= 5 {
            lastPress = (button, pt, now, p.clicks + 1)
        } else {
            lastPress = (button, pt, now, 1)
        }
    }

    private func postMouse(_ type: CGEventType, at pt: CGPoint, button: CGMouseButton, flags: CGEventFlags) {
        switch type {
        case .leftMouseDown:
            countPress(.left, at: pt)
            leftHeldAt = pt
        case .rightMouseDown:
            countPress(.right, at: pt)
        case .leftMouseDragged:
            leftHeldAt = pt
        case .leftMouseUp:
            leftHeldAt = nil
        default:
            break
        }
        if let ev = CGEvent(mouseEventSource: nil, mouseType: type, mouseCursorPosition: pt, mouseButton: button) {
            ev.flags = flags
            if type != .mouseMoved, let p = lastPress, p.button == button {
                ev.setIntegerValueField(.mouseEventClickState, value: p.clicks)
            }
            ev.post(tap: .cghidEventTap)
        }
    }

    private func cgEventFlags(_ mask: UInt32) -> CGEventFlags {
        var f: CGEventFlags = []
        if (mask & 1) != 0 { f.insert(.maskShift) }
        if (mask & 2) != 0 { f.insert(.maskControl) }
        if (mask & 4) != 0 { f.insert(.maskAlternate) }
        if (mask & 8) != 0 { f.insert(.maskCommand) }
        return f
    }

    // MARK: SCStreamOutput
    func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        switch type {
        case .screen:
            // Those without a picture say that nothing changed: a sign of life.
            watchLock.withLock { watch.heard(at: now) }
            videoEncoder?.encode(sampleBuffer: sampleBuffer)
        case .audio:
            audioEncoder?.encode(sampleBuffer: sampleBuffer)
        default:
            break
        }
    }

    // MARK: SCStreamDelegate
    func stream(_ stream: SCStream, didStopWithError error: Error) {
        onStreamStopped?(stream, error)
    }
}

// MARK: - Main loop

if CommandLine.arguments.dropFirst().first == phoneDisplayArgument {
    phoneDisplayMain(Array(CommandLine.arguments.dropFirst(2)))
}

let controller = ScreenController()

// macOS may hold a read until the user allows it; input goes on meanwhile.
let clipboardQueue = DispatchQueue(label: "alcove.screen.clipboard", qos: .userInitiated)

enum Event {
    case command(StdinCommand)
    case stopped(SCStream, Error)
    case tick
    case end
}

func handle(_ cmd: StdinCommand) async {
    switch cmd.cmd {
    case "list":
        controller.listDisplays()
    case "windows":
        await controller.listWindows(thumbnails: cmd.thumbnails == true, scope: cmd.scope, id: cmd.id)
    case "focus":
        await controller.focus(cmd)
    case "permissions":
        sendJSON(ControlReply(type: "permissions", permissions: currentPermissions()))
    case "requestPermission":
        sendJSON(ControlReply(type: "permissions", permissions: requestPermission(cmd.kind ?? "")))
    case "start":
        await controller.start(cmd)
    case "stop":
        await controller.stop()
    case "keyframe":
        controller.requestKeyframe()
    case "setBitrate":
        if let kbps = cmd.bitrateKbps { controller.setBitrate(kbps) }
    case "input":
        controller.injectInput(cmd)
    case "clipboardGet":
        clipboardQueue.async {
            let got = readClipboard(.general)
            sendJSON(ControlReply(type: "clipboard", id: cmd.id, text: got.text, truncated: got.truncated, concealed: got.concealed))
        }
    case "clipboardSet":
        clipboardQueue.async {
            let ok = writeClipboard(cmd.text ?? "", to: .general)
            sendJSON(ControlReply(type: "clipboard", id: cmd.id, error: ok ? nil : "无法写入剪贴板"))
        }
    default:
        break
    }
}

let (events, feed) = AsyncStream.makeStream(of: Event.self)
controller.onStreamStopped = { feed.yield(.stopped($0, $1)) }

Thread.detachNewThread {
    while let line = readLine() {
        guard let data = line.data(using: .utf8),
              let cmd = try? JSONDecoder().decode(StdinCommand.self, from: data) else { continue }
        feed.yield(.command(cmd))
    }
    feed.yield(.end)
}

// One at a time: a tick that waited behind a slow start is not made up for.
let tickLock = NSLock()
var tickWaiting = false
let ticker = DispatchSource.makeTimerSource(queue: .global())
ticker.schedule(deadline: .now() + 0.25, repeating: 0.25)
ticker.setEventHandler {
    let skip = tickLock.withLock { () -> Bool in
        defer { tickWaiting = true }
        return tickWaiting
    }
    if !skip { feed.yield(.tick) }
}
ticker.resume()

Task.detached {
    for await event in events {
        switch event {
        case .command(let cmd): await handle(cmd)
        case .stopped(let stream, let error): await controller.streamStopped(stream, error)
        case .tick:
            tickLock.withLock { tickWaiting = false }
            await controller.tick()
        case .end:
            await controller.end()
            exit(EXIT_SUCCESS)
        }
    }
}

// ScreenCaptureKit can deliver callbacks on the main queue, and macOS tells
// of displays that come, go or change only a process that runs an event loop.
let app = NSApplication.shared
app.setActivationPolicy(.prohibited)
app.run()
