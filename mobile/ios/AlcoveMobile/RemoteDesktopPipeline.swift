import AlcoveKit
import AVFoundation
import CoreMedia
import UIKit

/// Hardware-accelerated H.264 + AAC-LC A/V player for Alcove Remote Desktop.
/// Ordinary relays carry discovery only. Media needs P2P or a dedicated relay.
final class ScreenAVPipeline: @unchecked Sendable {
    let displayLayer = AVSampleBufferDisplayLayer()
    private let audioRenderer = AVSampleBufferAudioRenderer()
    private let synchronizer = AVSampleBufferRenderSynchronizer()
    private let queue = DispatchQueue(label: "alcove.screen.av", qos: .userInteractive)

    private var videoFormat: CMVideoFormatDescription?
    private var audioFormat: CMAudioFormatDescription?
    private var audioStarted = false
    private var awaitingKeyframe = true
    private var muted = false
    private var lastKeyframeRequestAt = Date.distantPast

    var onNeedKeyframe: (@Sendable () -> Void)?
    var onDecoderStatus: (@Sendable (String) -> Void)?
    /// A frame went to the screen, by its number.
    var onShown: (@Sendable (UInt64) -> Void)?

    init() {
        displayLayer.videoGravity = .resizeAspect
        // Only drive audio with the render synchronizer; video uses
        // kCMSampleAttachmentKey_DisplayImmediately so live frames never get
        // dropped by audio/video PTS offset or cellular network jitter.
        synchronizer.addRenderer(audioRenderer)
    }

    /// Again at every start: the session is lost while the app is away.
    func activateAudio() {
        let session = AVAudioSession.sharedInstance()
        try? session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
        try? session.setActive(true)
    }

    func setMuted(_ isMuted: Bool) {
        queue.async {
            self.muted = isMuted
            self.audioRenderer.isMuted = isMuted
        }
    }

    /// Starts over for a new stream. The last picture can stay up until the
    /// new stream's first keyframe replaces it.
    func reset(keepingPicture: Bool = false) {
        queue.async {
            self.synchronizer.rate = 0
            if keepingPicture { self.displayLayer.flush() } else { self.displayLayer.flushAndRemoveImage() }
            self.audioRenderer.flush()
            self.videoFormat = nil
            self.audioFormat = nil
            self.audioStarted = false
            self.awaitingKeyframe = true
            self.onDecoderStatus?(String(localized: "等待关键帧"))
        }
    }

    private func notifyNeedKeyframe() {
        let now = Date()
        guard now.timeIntervalSince(lastKeyframeRequestAt) >= 1.0 else { return }
        lastKeyframeRequestAt = now
        onNeedKeyframe?()
    }

    /// Once a second. A still screen sends no frame on whose arrival a
    /// failed decoder, or a keyframe that never came, would be noticed.
    func check() {
        queue.async {
            if self.displayLayer.status == .failed || self.displayLayer.requiresFlushToResumeDecoding {
                self.displayLayer.flush()
                self.awaitingKeyframe = true
            }
            if self.awaitingKeyframe { self.notifyNeedKeyframe() }
        }
    }

    func enqueueVideo(_ frame: ScreenVideoPush) {
        queue.async {
            let isKeyframe = (frame.keyframe == true) || ((frame.sps?.isEmpty == false) && (frame.pps?.isEmpty == false))
            if let sps = frame.sps, !sps.isEmpty, let pps = frame.pps, !pps.isEmpty {
                var fmt: CMVideoFormatDescription?
                let status = sps.withUnsafeBytes { spsRaw in
                    pps.withUnsafeBytes { ppsRaw in
                        guard let spsPtr = spsRaw.bindMemory(to: UInt8.self).baseAddress,
                              let ppsPtr = ppsRaw.bindMemory(to: UInt8.self).baseAddress else { return OSStatus(-1) }
                        let ptrs: [UnsafePointer<UInt8>] = [spsPtr, ppsPtr]
                        let sizes: [Int] = [sps.count, pps.count]
                        return CMVideoFormatDescriptionCreateFromH264ParameterSets(
                            allocator: kCFAllocatorDefault,
                            parameterSetCount: 2,
                            parameterSetPointers: ptrs,
                            parameterSetSizes: sizes,
                            nalUnitHeaderLength: 4,
                            formatDescriptionOut: &fmt
                        )
                    }
                }
                if status == noErr, let fmt {
                    self.videoFormat = fmt
                } else {
                    self.onDecoderStatus?(String(localized: "SPS/PPS 解析失败 (\(status))"))
                }
            }
            guard let fmt = self.videoFormat, !frame.data.isEmpty else {
                self.notifyNeedKeyframe()
                return
            }
            if self.displayLayer.status == .failed {
                let errText = self.displayLayer.error?.localizedDescription ?? "unknown"
                self.onDecoderStatus?(String(localized: "解码重置中（\(errText)）"))
                self.displayLayer.flush()
                self.awaitingKeyframe = true
            } else if self.displayLayer.requiresFlushToResumeDecoding {
                // Back from the background: the decoder lost its references.
                self.displayLayer.flush()
                self.awaitingKeyframe = true
            }
            if self.awaitingKeyframe {
                guard isKeyframe else {
                    self.notifyNeedKeyframe()
                    return
                }
                self.awaitingKeyframe = false
            }

            var blockBuf: CMBlockBuffer?
            let len = frame.data.count
            let s1 = CMBlockBufferCreateWithMemoryBlock(
                allocator: kCFAllocatorDefault,
                memoryBlock: nil,
                blockLength: len,
                blockAllocator: kCFAllocatorDefault,
                customBlockSource: nil,
                offsetToData: 0,
                dataLength: len,
                flags: 0,
                blockBufferOut: &blockBuf
            )
            guard s1 == kCMBlockBufferNoErr, let bb = blockBuf else { return }
            let s2 = frame.data.withUnsafeBytes { raw in
                guard let base = raw.baseAddress else { return OSStatus(-1) }
                return CMBlockBufferReplaceDataBytes(with: base, blockBuffer: bb, offsetIntoDestination: 0, dataLength: len)
            }
            guard s2 == kCMBlockBufferNoErr else { return }

            let pts = CMTime(value: frame.ptsUs, timescale: 1_000_000)
            var timing = CMSampleTimingInfo(duration: .invalid, presentationTimeStamp: pts, decodeTimeStamp: .invalid)
            var sampleSize = len
            var sb: CMSampleBuffer?
            let s3 = CMSampleBufferCreateReady(
                allocator: kCFAllocatorDefault,
                dataBuffer: bb,
                formatDescription: fmt,
                sampleCount: 1,
                sampleTimingEntryCount: 1,
                sampleTimingArray: &timing,
                sampleSizeEntryCount: 1,
                sampleSizeArray: &sampleSize,
                sampleBufferOut: &sb
            )
            guard s3 == noErr, let sample = sb else { return }

            if let attachments = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true),
               CFArrayGetCount(attachments) > 0 {
                let dict = unsafeBitCast(CFArrayGetValueAtIndex(attachments, 0), to: CFMutableDictionary.self)
                CFDictionarySetValue(
                    dict,
                    Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
                    Unmanaged.passUnretained(kCFBooleanTrue).toOpaque()
                )
            }

            guard self.displayLayer.isReadyForMoreMediaData else {
                // A discarded reference invalidates the following P frames.
                self.displayLayer.flush()
                self.awaitingKeyframe = true
                self.notifyNeedKeyframe()
                return
            }
            self.displayLayer.enqueue(sample)
            if self.displayLayer.status == .failed {
                let errText = self.displayLayer.error?.localizedDescription ?? "failed"
                self.onDecoderStatus?(String(localized: "解码失败：\(errText)"))
                self.displayLayer.flush()
                self.awaitingKeyframe = true
                self.notifyNeedKeyframe()
            } else {
                self.onDecoderStatus?(String(localized: "正常"))
                self.onShown?(frame.seq)
            }
        }
    }

    func enqueueAudio(_ frame: ScreenAudioPush) {
        queue.async {
            guard !self.muted, !frame.data.isEmpty else { return }
            if self.audioFormat == nil {
                var asbd = AudioStreamBasicDescription(
                    mSampleRate: Double(frame.sampleRate ?? 48000),
                    mFormatID: kAudioFormatMPEG4AAC,
                    mFormatFlags: 0,
                    mBytesPerPacket: 0,
                    mFramesPerPacket: 1024,
                    mBytesPerFrame: 0,
                    mChannelsPerFrame: UInt32(frame.channels ?? 2),
                    mBitsPerChannel: 0,
                    mReserved: 0
                )
                var fmt: CMAudioFormatDescription?
                if CMAudioFormatDescriptionCreate(
                    allocator: kCFAllocatorDefault,
                    asbd: &asbd,
                    layoutSize: 0,
                    layout: nil,
                    magicCookieSize: 0,
                    magicCookie: nil,
                    extensions: nil,
                    formatDescriptionOut: &fmt
                ) == noErr {
                    self.audioFormat = fmt
                }
            }
            guard let fmt = self.audioFormat else { return }

            var blockBuf: CMBlockBuffer?
            let len = frame.data.count
            let s1 = CMBlockBufferCreateWithMemoryBlock(
                allocator: kCFAllocatorDefault,
                memoryBlock: nil,
                blockLength: len,
                blockAllocator: kCFAllocatorDefault,
                customBlockSource: nil,
                offsetToData: 0,
                dataLength: len,
                flags: 0,
                blockBufferOut: &blockBuf
            )
            guard s1 == kCMBlockBufferNoErr, let bb = blockBuf else { return }
            let s2 = frame.data.withUnsafeBytes { raw in
                guard let base = raw.baseAddress else { return OSStatus(-1) }
                return CMBlockBufferReplaceDataBytes(with: base, blockBuffer: bb, offsetIntoDestination: 0, dataLength: len)
            }
            guard s2 == kCMBlockBufferNoErr else { return }

            let pts = CMTime(value: frame.ptsUs, timescale: 1_000_000)
            let dur = CMTime(value: 1024, timescale: CMTimeScale(frame.sampleRate ?? 48000))
            var timing = CMSampleTimingInfo(duration: dur, presentationTimeStamp: pts, decodeTimeStamp: .invalid)
            var sampleSize = len
            var sb: CMSampleBuffer?
            let s3 = CMSampleBufferCreateReady(
                allocator: kCFAllocatorDefault,
                dataBuffer: bb,
                formatDescription: fmt,
                sampleCount: 1,
                sampleTimingEntryCount: 1,
                sampleTimingArray: &timing,
                sampleSizeEntryCount: 1,
                sampleSizeArray: &sampleSize,
                sampleBufferOut: &sb
            )
            guard s3 == noErr, let sample = sb else { return }

            if !self.audioStarted {
                self.audioStarted = true
                self.synchronizer.setRate(1.0, time: pts)
            }
            if self.audioRenderer.status == .failed {
                self.audioRenderer.flush()
            }
            if self.audioRenderer.isReadyForMoreMediaData {
                self.audioRenderer.enqueue(sample)
            }
        }
    }
}
