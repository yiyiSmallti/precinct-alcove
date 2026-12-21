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
    var type: String // "list", "started", "stopped", "error"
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
    var localCursor: Bool?
    var error: String?
}

struct StdinCommand: Decodable {
    var cmd: String // "list", "start", "stop", "keyframe", "input"
    var displayId: UInt32?
    var maxWidth: Int?
    var fps: Int?
    var bitrateKbps: Int?
    var audio: Bool?
    var limitedRelay: Bool?
    var localCursor: Bool?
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
    private let limitedRelay: Bool
    private var forceKeyframe = false
    private let lock = NSLock()
    private var startPTS: CMTime?

    init(width: Int, height: Int, fps: Int, bitrateKbps: Int, limitedRelay: Bool) throws {
        self.limitedRelay = limitedRelay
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
        // Reliable, ordered relay: spend fewer bits repeatedly redrawing
        // the whole desktop. The host requests an IDR after a dropped frame.
        let seconds = limitedRelay ? 5 : 2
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
        // The service allows 60 KiB/s after base64, audio and RPC headers.
        let peak = limitedRelay ? 36_000 : max(Int64(64_000), bps / 8) * 2
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_DataRateLimits, value: [NSNumber(value: peak), NSNumber(value: 1)] as CFArray)
    }

    func requestKeyframe() {
        lock.lock()
        forceKeyframe = true
        lock.unlock()
    }

    func encode(sampleBuffer: CMSampleBuffer) {
        guard let session, let imageBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        let dur = CMSampleBufferGetDuration(sampleBuffer)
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
            imageBuffer: imageBuffer,
            presentationTimeStamp: pts,
            duration: dur,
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
        if startPTS == nil { startPTS = pts }
        let rel = CMTimeSubtract(pts, startPTS!)
        let ptsUs = Int64(CMTimeGetSeconds(rel) * 1_000_000.0)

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
    private var startPTS: CMTime?
    private let bitrate: Int

    init(sampleRate: Int = 48000, channels: Int = 2, bitrate: Int = 128000) throws {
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
        if startPTS == nil { startPTS = pts }
        let rel = CMTimeSubtract(pts, startPTS!)
        let ptsUs = Int64(CMTimeGetSeconds(rel) * 1_000_000.0)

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

final class ScreenController: NSObject, SCStreamOutput, SCStreamDelegate {
    private var stream: SCStream?
    private var videoEncoder: H264Encoder?
    private var audioEncoder: AACEncoder?
    private var captureBounds: CGRect = .zero
    private var lastPress: (button: CGMouseButton, at: CGPoint, time: TimeInterval, clicks: Int64)?
    private var leftHeldAt: CGPoint?
    private let videoQueue = DispatchQueue(label: "alcove.screen.video", qos: .userInteractive)
    private let audioQueue = DispatchQueue(label: "alcove.screen.audio", qos: .userInteractive)

    // Listing monitors needs neither the window inventory nor a ReplayKit
    // session. Only start() asks ScreenCaptureKit for shareable content.
    func listDisplays() {
        var count: UInt32 = 0
        guard CGGetActiveDisplayList(0, nil, &count) == .success, count > 0 else {
            sendJSON(ControlReply(type: "list", displays: [], permissions: currentPermissions(), error: "未找到可用显示器"))
            return
        }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        guard CGGetActiveDisplayList(count, &ids, &count) == .success else {
            sendJSON(ControlReply(type: "list", displays: [], permissions: currentPermissions(), error: "无法读取显示器列表"))
            return
        }
        let main = CGMainDisplayID()
        let displays = ids.prefix(Int(count)).enumerated().map { index, id in
            let bounds = CGDisplayBounds(id)
            return DisplayInfo(id: id, name: id == main ? "主显示器" : "显示器 \(index + 1)",
                               width: Int(bounds.width), height: Int(bounds.height), main: id == main)
        }
        sendJSON(ControlReply(type: "list", displays: displays, permissions: currentPermissions()))
    }

    func start(displayId: UInt32?, maxWidth: Int, fps: Int, bitrateKbps: Int, captureAudio: Bool,
               limitedRelay: Bool, localCursor: Bool) async {
        await stop(silent: true)
        let perms = currentPermissions()
        do {
            let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
            let mainID = CGMainDisplayID()
            guard let display = content.displays.first(where: { displayId != nil && displayId != 0 ? $0.displayID == displayId : $0.displayID == mainID })
                    ?? content.displays.first else {
                sendJSON(ControlReply(type: "error", permissions: perms, error: "未找到可用显示器"))
                return
            }

            let targetW = maxWidth > 0 ? max(320, min(maxWidth, display.width)) : display.width
            let scale = Double(targetW) / Double(max(1, display.width))
            // H.264 requires even dimensions.
            let encW = max(2, (targetW / 2) * 2)
            let encH = max(2, (Int(Double(display.height) * scale) / 2) * 2)
            let targetFPS = max(10, min(fps > 0 ? fps : 60, 120))

            captureBounds = CGDisplayBounds(display.displayID)

            let vEnc = try H264Encoder(width: encW, height: encH, fps: targetFPS, bitrateKbps: bitrateKbps > 0 ? bitrateKbps : 8000, limitedRelay: limitedRelay)
            let aEnc = captureAudio ? try AACEncoder(bitrate: limitedRelay ? 64000 : 128000) : nil

            let filter = SCContentFilter(display: display, excludingWindows: [])
            let cfg = SCStreamConfiguration()
            cfg.width = encW
            cfg.height = encH
            cfg.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(targetFPS))
            cfg.queueDepth = 3
            cfg.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
            let clientDrawsCursor = localCursor && perms.accessibility
            cfg.showsCursor = !clientDrawsCursor
            cfg.capturesAudio = captureAudio
            if captureAudio {
                cfg.sampleRate = 48000
                cfg.channelCount = 2
            }

            let s = SCStream(filter: filter, configuration: cfg, delegate: self)
            try s.addStreamOutput(self, type: .screen, sampleHandlerQueue: videoQueue)
            if captureAudio {
                try s.addStreamOutput(self, type: .audio, sampleHandlerQueue: audioQueue)
            }
            self.videoEncoder = vEnc
            self.audioEncoder = aEnc
            self.stream = s

            try await s.startCapture()
            sendJSON(ControlReply(
                type: "started",
                permissions: perms,
                displayId: display.displayID,
                width: encW,
                height: encH,
                fps: targetFPS,
                videoCodec: "h264",
                audioCodec: captureAudio ? "aac" : nil,
                sampleRate: captureAudio ? 48000 : nil,
                channels: captureAudio ? 2 : nil,
                localCursor: clientDrawsCursor
            ))
        } catch {
            videoEncoder?.close()
            audioEncoder?.close()
            videoEncoder = nil
            audioEncoder = nil
            stream = nil
            sendJSON(ControlReply(type: "error", permissions: perms, error: "启动屏幕共享失败：\(error.localizedDescription)"))
        }
    }

    func stop(silent: Bool = false) async {
        // A viewer that went away mid-drag must not leave the button down.
        if let pt = leftHeldAt {
            postMouse(.leftMouseUp, at: pt, button: .left, flags: [])
        }
        if let s = stream {
            try? await s.stopCapture()
            stream = nil
        }
        videoEncoder?.close()
        audioEncoder?.close()
        videoEncoder = nil
        audioEncoder = nil
        if !silent {
            sendJSON(ControlReply(type: "stopped", permissions: currentPermissions()))
        }
    }

    func requestKeyframe() {
        videoEncoder?.requestKeyframe()
    }

    func setBitrate(_ kbps: Int) {
        videoEncoder?.setBitrate(kbps: kbps)
    }

    func injectInput(_ cmd: StdinCommand) {
        guard let kind = cmd.kind else { return }
        let b = captureBounds.isEmpty ? CGDisplayBounds(CGMainDisplayID()) : captureBounds
        let pt = CGPoint(
            x: b.origin.x + max(0, min(1, cmd.x ?? 0.5)) * b.size.width,
            y: b.origin.y + max(0, min(1, cmd.y ?? 0.5)) * b.size.height
        )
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
            break
        }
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
            videoEncoder?.encode(sampleBuffer: sampleBuffer)
        case .audio:
            audioEncoder?.encode(sampleBuffer: sampleBuffer)
        default:
            break
        }
    }

    // MARK: SCStreamDelegate
    func stream(_ stream: SCStream, didStopWithError error: Error) {
        sendJSON(ControlReply(type: "error", permissions: currentPermissions(), error: error.localizedDescription))
    }
}

// MARK: - Main stdin command loop

let controller = ScreenController()

Task.detached {
    while let line = readLine() {
        guard let data = line.data(using: .utf8),
              let cmd = try? JSONDecoder().decode(StdinCommand.self, from: data) else { continue }
        switch cmd.cmd {
        case "list":
            controller.listDisplays()
        case "permissions":
            sendJSON(ControlReply(type: "permissions", permissions: currentPermissions()))
        case "requestPermission":
            sendJSON(ControlReply(type: "permissions", permissions: requestPermission(cmd.kind ?? "")))
        case "start":
            await controller.start(
                displayId: cmd.displayId,
                maxWidth: cmd.maxWidth ?? 0,
                fps: cmd.fps ?? 60,
                bitrateKbps: cmd.bitrateKbps ?? 0,
                captureAudio: cmd.audio ?? true,
                limitedRelay: cmd.limitedRelay ?? false,
                localCursor: cmd.localCursor ?? false
            )
        case "stop":
            await controller.stop()
        case "keyframe":
            controller.requestKeyframe()
        case "setBitrate":
            if let kbps = cmd.bitrateKbps {
                controller.setBitrate(kbps)
            }
        case "input":
            controller.injectInput(cmd)
        default:
            break
        }
    }
    await controller.stop()
    exit(EXIT_SUCCESS)
}

// ScreenCaptureKit can deliver callbacks on the main queue.
dispatchMain()
