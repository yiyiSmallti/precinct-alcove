import AlcoveKit
import AVFoundation
import CoreMedia
import SwiftUI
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

    init() {
        displayLayer.videoGravity = .resizeAspect
        // Only drive audio with the render synchronizer; video uses
        // kCMSampleAttachmentKey_DisplayImmediately so live frames never get
        // dropped by audio/video PTS offset or cellular network jitter.
        synchronizer.addRenderer(audioRenderer)
        configureAudioSession()
    }

    private func configureAudioSession() {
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

    func reset() {
        queue.async {
            self.synchronizer.rate = 0
            self.displayLayer.flushAndRemoveImage()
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

@MainActor
@Observable
final class RemoteDesktopController {
    enum State: Equatable {
        case idle
        case connecting
        case streaming
        case failed(String)
    }

    var state: State = .idle
    var transportLabel = ""
    var displays: [ScreenDisplay] = []
    var activeDisplayID: UInt32 = 0
    var videoWidth = 1920
    var videoHeight = 1080
    var fps = 0
    var roundTripMs: Int?
    private var orderedInput = false
    var bitrateKbps = 0
    var videoFramesReceived = 0
    var audioFramesReceived = 0
    var receivedBytes = 0
    var decoderStatus = String(localized: "等待关键帧")
    var audioMuted = false
    var permissions = ScreenPermissions(screenRecording: true, accessibility: true)
    /// Modifier keys held for the next key or click.
    var modifiers: UInt32 = 0 {
        didSet { canvas?.modifiersChanged(held: modifiers != 0) }
    }
    /// What an input method is still spelling out.
    var composing = ""
    /// What the canvas is showing, for the buttons around it.
    var fit = ScreenViewport.Fit.whole
    var keyboardUp = false
    @ObservationIgnored weak var canvas: RemoteDesktopCanvas?

    let pipeline = ScreenAVPipeline()

    private var session: RemoteSession?
    private var ownsSession = false
    private var notifToken: UUID?
    private var closeToken: UUID?
    private var startGeneration = 0
    private var frameCount = 0
    private var windowBytes = 0
    private var lastFPSAt = Date()

    private var remainingRetries = Connector.directRetries[...]
    private var directRetry: Task<Void, Never>?
    private var firstFrameTimeout: Task<Void, Never>?
    var usingFastRelay = false

    func start(model: AppModel) async {
        remainingRetries = Connector.directRetries[...]
        await start(model: model, allowFastRelay: true)
    }

    private func start(model: AppModel, allowFastRelay: Bool, upgraded: RemoteSession? = nil) async {
        stop()
        let gen = startGeneration
        state = .connecting

        do {
            let base: RemoteSession
            let owned: Bool
            if let upgraded {
                base = upgraded
                owned = true
            } else if let shared = model.activeRemoteSession {
                base = shared
                owned = false
            } else {
                base = try await model.openRemoteSession()
                owned = true
            }
            guard gen == startGeneration else {
                if owned { base.close() }
                return
            }
            session = base
            ownsSession = owned
            transportLabel = base.canStreamScreen ? NSLocalizedString(base.transport.label, comment: "") : ""
            fps = 0
            roundTripMs = nil
            orderedInput = false
            bitrateKbps = 0
            videoFramesReceived = 0
            audioFramesReceived = 0
            receivedBytes = 0
            decoderStatus = String(localized: "等待关键帧")
            frameCount = 0
            windowBytes = 0
            lastFPSAt = Date()
            pipeline.onNeedKeyframe = { [weak self] in
                Task { @MainActor in self?.requestKeyframe() }
            }
            pipeline.onDecoderStatus = { [weak self] st in
                Task { @MainActor in
                    if self?.decoderStatus != st {
                        self?.decoderStatus = st
                    }
                }
            }

            let list = try await base.screenList(allowFastRelay: allowFastRelay)
            guard gen == startGeneration else { return }
            displays = list.displays
            permissions = list.permissions
            if !list.supported {
                cleanupSession()
                state = .failed(list.reason ?? String(localized: "电脑端不支持屏幕共享"))
                return
            }

            // The control connection can upgrade while the reservation or
            // handshake is in flight. Prefer that direct path in either race.
            func directSession() -> RemoteSession? {
                guard let current = model.activeRemoteSession, current.isOpen, !current.transport.isRelayed,
                      current.peer.deviceID == base.peer.deviceID, current.peer.publicKey == base.peer.publicKey else { return nil }
                return current
            }
            var candidate: RemoteSession?
            if base.transport.isRelayed, directSession() == nil, let identity = model.identity {
                if allowFastRelay, let offer = list.screenRelay {
                    candidate = try? await Connector.openScreenRelay(offer, from: base, local: identity)
                }
                // An existing control relay may outlive a temporary NAT failure.
                // Retry P2P once without replacing the shared chat session.
                if candidate == nil, gen == startGeneration, directSession() == nil,
                   let desk = model.active, desk.deviceID == base.peer.deviceID, desk.publicKey == base.peer.publicKey {
                    candidate = try? await Connector.connectDirectOnly(local: identity, to: desk)
                }
            }
            guard gen == startGeneration else { candidate?.close(); return }
            let sess: RemoteSession
            if let direct = directSession() {
                candidate?.close()
                sess = direct
                ownsSession = false
            } else if let candidate {
                sess = candidate
                ownsSession = true
            } else if base.canStreamScreen {
                sess = base
            } else {
                throw AlcoveError.refused(String(localized: "直连和打洞未成功，高速中继不可用。请检查电脑端配置后重试。"))
            }
            if owned && sess !== base { base.close() }
            session = sess
            usingFastRelay = sess.isScreenRelay
            transportLabel = usingFastRelay ? String(localized: "高速中继") : NSLocalizedString(sess.transport.label, comment: "")
            lastFPSAt = Date()

            notifToken = sess.onNotification { [weak self] n in
                guard let self else { return }
                switch n {
                case .screenVideo(let v):
                    self.pipeline.enqueueVideo(v)
                    let bytes = v.data.count + (v.sps?.count ?? 0) + (v.pps?.count ?? 0)
                    Task { @MainActor in
                        guard self.startGeneration == gen else { return }
                        if let ms = v.roundTripMs { self.roundTripMs = ms }
                        self.recordVideoFrame(w: v.width, h: v.height, bytes: bytes)
                    }
                case .screenAudio(let a):
                    self.pipeline.enqueueAudio(a)
                    let bytes = a.data.count
                    Task { @MainActor in
                        guard self.startGeneration == gen else { return }
                        self.recordAudioFrame(bytes: bytes)
                    }
                case .screenState(let st):
                    Task { @MainActor in
                        guard self.startGeneration == gen else { return }
                        if let p = st.permissions { self.permissions = p }
                        if !st.running, let err = st.error, !err.isEmpty {
                            self.state = .failed(err)
                        }
                    }
                default:
                    break
                }
            }
            let promoted = upgraded != nil && sess === upgraded
            closeToken = sess.onClose { [weak self, weak sess, weak model] err in
                Task { @MainActor in
                    guard let self, let sess, self.session === sess else { return }
                    if self.state == .streaming || self.state == .connecting {
                        if (sess.isScreenRelay || promoted), let model, model.active?.deviceID == sess.peer.deviceID,
                           model.active?.publicKey == sess.peer.publicKey {
                            await self.start(model: model, allowFastRelay: promoted)
                            return
                        }
                        self.cleanupSession()
                        self.pipeline.reset()
                        self.state = .failed(err?.localizedDescription ?? String(localized: "直连已断开，请重试"))
                    }
                }
            }

            let targetDisplay = activeDisplayID != 0 ? activeDisplayID : (displays.first(where: { $0.main == true })?.id ?? displays.first?.id)
            let started = try await sess.screenStart(.interactive(displayID: targetDisplay))
            guard gen == startGeneration, session === sess else { return }
            orderedInput = started.orderedInput == true
            activeDisplayID = started.displayId
            videoWidth = max(1, started.width)
            videoHeight = max(1, started.height)
            permissions = started.permissions
            state = .streaming
            if usingFastRelay { retryDirect(model: model, relay: sess, generation: gen) }
            if (usingFastRelay || promoted) && videoFramesReceived == 0 {
                firstFrameTimeout = Task { [weak self, weak model] in
                    do { try await Task.sleep(for: .seconds(5)) } catch { return }
                    guard let self, let model, gen == self.startGeneration, self.videoFramesReceived == 0,
                          model.active?.deviceID == self.session?.peer.deviceID else { return }
                    self.firstFrameTimeout = nil
                    await self.start(model: model, allowFastRelay: promoted)
                }
            }
        } catch {
            guard gen == startGeneration else { return }
            if (usingFastRelay || upgraded != nil), model.active?.deviceID == session?.peer.deviceID,
               model.active?.publicKey == session?.peer.publicKey {
                await start(model: model, allowFastRelay: upgraded != nil)
                return
            }
            state = .failed(error.localizedDescription)
            cleanupSession()
        }
    }

    // A successful relay previously stopped all attempts to find a shorter
    // path. Keep it playing while a separate authenticated connection proves
    // it can make a round trip. Never replace the shared chat connection.
    private func retryDirect(model: AppModel, relay: RemoteSession, generation: Int) {
        directRetry = Task { [weak self, weak model, weak relay] in
            while let delay = self?.remainingRetries.popFirst() {
                do { try await Task.sleep(for: .seconds(delay)) } catch { return }
                guard let self, let model, let relay, self.startGeneration == generation,
                      self.state == .streaming, self.session === relay,
                      let identity = model.identity, let desk = model.active,
                      desk.deviceID == relay.peer.deviceID, desk.publicKey == relay.peer.publicKey else { return }
                guard let direct = try? await Connector.connectDirectOnly(local: identity, to: desk) else { continue }
                guard direct.transport.isDirectOrPunched, await direct.ping(timeout: 2) else {
                    direct.close()
                    continue
                }
                while self.canvas?.interacting == true && !Task.isCancelled {
                    try? await Task.sleep(for: .milliseconds(100))
                }
                guard !Task.isCancelled, self.startGeneration == generation, self.session === relay,
                      self.state == .streaming, direct.isOpen,
                      model.active?.deviceID == desk.deviceID, model.active?.publicKey == desk.publicKey else {
                    direct.close()
                    return
                }
                self.directRetry = nil
                await self.start(model: model, allowFastRelay: false, upgraded: direct)
                return
            }
        }
    }

    func preferDirectSession(model: AppModel) async {
        guard usingFastRelay, let current = model.activeRemoteSession, current.isOpen,
              !current.transport.isRelayed, current.peer.deviceID == session?.peer.deviceID,
              current.peer.publicKey == session?.peer.publicKey else { return }
        await start(model: model)
    }

    func switchDisplay(_ id: UInt32) async {
        guard let sess = session, id != activeDisplayID else { return }
        pipeline.reset()
        do {
            let started = try await sess.screenStart(.interactive(displayID: id))
            guard session === sess else { return }
            activeDisplayID = started.displayId
            videoWidth = max(1, started.width)
            videoHeight = max(1, started.height)
        } catch {
            guard session === sess else { return }
            state = .failed(error.localizedDescription)
        }
    }

    func requestKeyframe() {
        guard let sess = session else { return }
        Task { try? await sess.screenKeyframe() }
    }

    func toggleMute() {
        audioMuted.toggle()
        pipeline.setMuted(audioMuted)
    }

    func stop() {
        startGeneration += 1
        let sess = session
        if let sess, !ownsSession, notifToken != nil {
            Task { try? await sess.screenStop() }
        }
        cleanupSession()
        pipeline.reset()
        state = .idle
    }

    private func cleanupSession() {
        directRetry?.cancel()
        directRetry = nil
        firstFrameTimeout?.cancel()
        firstFrameTimeout = nil
        usingFastRelay = false
        if let token = notifToken, let sess = session {
            sess.removeHandler(token)
        }
        if let token = closeToken, let sess = session {
            sess.removeHandler(token)
        }
        notifToken = nil
        closeToken = nil
        if ownsSession {
            session?.close()
        }
        session = nil
        ownsSession = false
    }

    private func recordVideoFrame(w: Int?, h: Int?, bytes: Int) {
        // Every frame lands here; only a real change is worth a redraw.
        if let w, w > 0, w != videoWidth { videoWidth = w }
        if let h, h > 0, h != videoHeight { videoHeight = h }
        videoFramesReceived += 1
        receivedBytes += bytes
        frameCount += 1
        windowBytes += bytes
        let now = Date()
        let dt = now.timeIntervalSince(lastFPSAt)
        if dt >= 1.0 {
            fps = Int((Double(frameCount) / dt).rounded())
            bitrateKbps = Int(((Double(windowBytes) * 8.0) / (dt * 1000.0)).rounded())
            frameCount = 0
            windowBytes = 0
            lastFPSAt = now
        }
    }

    private func recordAudioFrame(bytes: Int) {
        audioFramesReceived += 1
        receivedBytes += bytes
        windowBytes += bytes
    }

    func sendInput(_ req: ScreenInputRequest) {
        guard let sess = session, state == .streaming else { return }
        var req = req
        if modifiers != 0, req.kind.hasPrefix("left") || req.kind.hasPrefix("right") {
            req.modifiers = modifiers
            if req.kind.hasSuffix("Up") { modifiers = 0 }
        }
        sess.postScreenInput(req, orderedNotifications: orderedInput)
    }

    func sendKey(_ code: UInt16) {
        sendInput(ScreenInputRequest(kind: "keyDown", keyCode: code, modifiers: modifiers))
        sendInput(ScreenInputRequest(kind: "keyUp", keyCode: code, modifiers: modifiers))
        modifiers = 0
    }

    /// Types text as it is, or presses its key when a modifier is held.
    func type(_ text: String) {
        guard !text.isEmpty else { return }
        if modifiers != 0, text.count == 1, let c = text.first, let code = MacKey.code(for: c) {
            if c.isUppercase { modifiers |= 1 }
            sendKey(code)
        } else {
            sendInput(ScreenInputRequest(kind: "text", text: text))
        }
    }
}

struct RemoteDesktopView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var ctrl = RemoteDesktopController()
    @State private var showNetworkInfo = false
    @State private var showGestures = false
    @AppStorage("remoteDesktop.trackpad") private var trackpad = false
    @AppStorage("remoteDesktop.gesturesSeen") private var gesturesSeen = false

    var body: some View {
        GeometryReader { geo in
            // Bars go where the picture leaves room: above it on an upright
            // phone, beside it on one held sideways.
            let upright = geo.size.height + geo.safeAreaInsets.bottom > geo.size.width
            stage(upright: upright)
        }
        .background(Color.black.ignoresSafeArea())
        .statusBarHidden(ctrl.state == .streaming)
        .persistentSystemOverlays(ctrl.state == .streaming ? .hidden : .automatic)
        .defersSystemGestures(on: ctrl.state == .streaming ? .all : [])
        .task {
            await ctrl.start(model: model)
        }
        .onChange(of: model.networkGeneration) { _, _ in
            Task { await ctrl.start(model: model) }
        }
        .onChange(of: model.link) { _, link in
            if case .online(let transport) = link, !transport.isRelayed {
                Task { await ctrl.preferDirectSession(model: model) }
            }
        }
        .onChange(of: ctrl.state) { _, state in
            // Watching takes no touches; the phone must not go to sleep over it.
            UIApplication.shared.isIdleTimerDisabled = state == .streaming
            if state == .streaming, !gesturesSeen { showGestures = true }
        }
        .onDisappear {
            UIApplication.shared.isIdleTimerDisabled = false
            ctrl.stop()
        }
    }

    private func stage(upright: Bool) -> some View {
        ZStack {
            Color.black.ignoresSafeArea()

            switch ctrl.state {
            case .streaming:
                RemoteDesktopStage(ctrl: ctrl, trackpad: trackpad, upright: upright,
                                   content: CGSize(width: ctrl.videoWidth, height: ctrl.videoHeight))
                    .ignoresSafeArea()
                    .task {
                        // Capture starts with an IDR. Avoid a second full desktop
                        // on the wire unless the first frame went missing.
                        try? await Task.sleep(for: .milliseconds(500))
                        if !Task.isCancelled && ctrl.videoFramesReceived == 0 { ctrl.requestKeyframe() }
                    }
            case .connecting, .idle:
                VStack(spacing: 14) {
                    ProgressView().tint(.white).scaleEffect(1.2)
                    Text("正在连接远程桌面…")
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.85))
                }
                .padding(24)
            case .failed(let msg):
                VStack(spacing: 16) {
                    Image(systemName: "wifi.exclamationmark")
                        .font(.system(size: 38))
                        .foregroundStyle(.orange)
                        Text("无法建立远程桌面连接")
                        .font(.headline)
                        .foregroundStyle(.white)
                    Text(msg)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.8))
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 24)
                    HStack(spacing: 12) {
                        Button("重试连接") {
                            Task { await ctrl.start(model: model) }
                        }
                        .buttonStyle(.borderedProminent)
                        Button("关闭") {
                            ctrl.stop()
                            dismiss()
                        }
                        .buttonStyle(.bordered)
                        .tint(.white)
                    }
                }
                .padding(24)
            }

            bars(upright: upright)
            if showGestures, ctrl.state == .streaming {
                Color.black.opacity(0.5).ignoresSafeArea()
                    .onTapGesture(perform: closeGestures)
                gestureCard
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        // White icons sit on whatever the computer shows.
        .environment(\.colorScheme, .dark)
    }

    @ViewBuilder
    private func bars(upright: Bool) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 10) {
                if upright {
                    closeButton
                    statusButton
                    Spacer(minLength: 0)
                    if ctrl.state == .streaming { tools }
                } else {
                    if showNetworkInfo { networkInfoCard }
                    Spacer(minLength: 0)
                    ScrollView(showsIndicators: false) {
                        VStack(spacing: 10) {
                            closeButton
                            if ctrl.state == .streaming { tools }
                        }
                    }
                    .scrollBounceBehavior(.basedOnSize)
                    .frame(width: 36)
                }
            }
            if upright, showNetworkInfo { networkInfoCard }
            Spacer(minLength: 0)
            if !ctrl.permissions.accessibility && ctrl.state == .streaming {
                Text("提示：Mac 端尚未授予「辅助功能」权限，当前仅可观看，无法控制键鼠")
                    .font(.caption)
                    .foregroundStyle(.black)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(.yellow.opacity(0.92), in: Capsule())
                    .frame(maxWidth: .infinity)
            }
            if ctrl.keyboardUp, ctrl.state == .streaming { keyBar }
        }
        .padding(.horizontal, upright ? 12 : 6)
        .padding(.vertical, 6)
    }

    private var closeButton: some View {
        Button {
            ctrl.stop()
            dismiss()
        } label: { icon("xmark") }
            .accessibilityLabel("关闭远程桌面")
    }

    @ViewBuilder
    private var statusButton: some View {
        if !ctrl.transportLabel.isEmpty {
            Button(action: toggleNetworkInfo) {
                HStack(spacing: 6) {
                    Circle().fill(.green).frame(width: 7, height: 7)
                    Text("\(ctrl.transportLabel) · \(ctrl.fps) FPS")
                        .font(.caption.weight(.medium))
                        .foregroundStyle(.white)
                        .lineLimit(1)
                }
                .padding(.horizontal, 10)
                .frame(height: 36)
                .background(Color(white: 0.16).opacity(0.85), in: Capsule())
            }
            .buttonStyle(.plain)
        }
    }

    private func toggleNetworkInfo() {
        withAnimation(.easeInOut(duration: 0.18)) { showNetworkInfo.toggle() }
    }

    @ViewBuilder
    private var tools: some View {
        let whole = ctrl.fit == .whole
        Button { ctrl.canvas?.toggleFit() } label: {
            icon(whole ? "arrow.up.left.and.arrow.down.right" : "arrow.down.right.and.arrow.up.left")
        }
        .accessibilityLabel(whole ? "放大铺满" : "显示整个屏幕")

        Button { trackpad.toggle() } label: {
            icon(trackpad ? "cursorarrow.motionlines" : "hand.tap", on: trackpad)
        }
        .accessibilityLabel(trackpad ? "触控板模式" : "直触模式")

        Button { ctrl.canvas?.toggleKeyboard() } label: { icon("keyboard", on: ctrl.keyboardUp) }
            .accessibilityLabel("键盘")

        Menu {
            if ctrl.displays.count > 1 {
                Section("显示器") {
                    ForEach(ctrl.displays) { d in
                        Button { Task { await ctrl.switchDisplay(d.id) } } label: {
                            if d.id == ctrl.activeDisplayID {
                                Label(d.name, systemImage: "checkmark")
                            } else {
                                Text(d.name)
                            }
                        }
                    }
                }
            }
            Button { ctrl.toggleMute() } label: {
                Label(ctrl.audioMuted ? "打开声音" : "静音",
                      systemImage: ctrl.audioMuted ? "speaker.wave.2" : "speaker.slash")
            }
            Button(action: toggleNetworkInfo) { Label("连接信息", systemImage: "network") }
            Button { showGestures = true } label: { Label("手势说明", systemImage: "hand.draw") }
        } label: { icon("ellipsis") }
            .accessibilityLabel("更多")
    }

    private func icon(_ name: String, on: Bool = false) -> some View {
        Image(systemName: name)
            .font(.system(size: 15, weight: .semibold))
            .foregroundStyle(on ? .yellow : .white)
            .frame(width: 36, height: 36)
            .background(Color(white: 0.16).opacity(0.85), in: Circle())
            .contentShape(Circle())
    }

    private var gestureCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text(trackpad ? "触控板模式" : "直触模式").font(.headline)
            gestureRow("轻点", trackpad ? "在指针处单击，连点两下是双击" : "单击，连点两下是双击")
            gestureRow("单指滑动", trackpad ? "移动指针" : "滚动页面；画面放大后左右移动画面")
            gestureRow("双指滑动", "滚动页面")
            gestureRow("双指捏合", "放大、缩小画面")
            gestureRow("长按", "右键，按住再移动是拖拽")
            gestureRow("双指轻点", "右键")
            Button(action: closeGestures) { Text("知道了").frame(maxWidth: .infinity) }
                .buttonStyle(.borderedProminent)
        }
        .foregroundStyle(.white)
        .padding(16)
        .frame(maxWidth: 320)
        .background(Color(white: 0.13), in: RoundedRectangle(cornerRadius: 16, style: .continuous))
    }

    private func closeGestures() {
        gesturesSeen = true
        showGestures = false
    }

    private func gestureRow(_ name: LocalizedStringKey, _ does: LocalizedStringKey) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Text(name).font(.subheadline.weight(.semibold)).frame(width: 68, alignment: .leading)
            Text(does).font(.subheadline).foregroundStyle(.white.opacity(0.85))
        }
    }

    private var networkInfoCard: some View {
        VStack(alignment: .leading, spacing: 6) {
            netRow("连接方式", ctrl.transportLabel.isEmpty ? "—" : ctrl.transportLabel)
            netRow("本机网络", model.currentNetworkPath?.displayLabel ?? String(localized: "检测中…"))
            if let ms = ctrl.roundTripMs {
                netRow("画面传输往返", "\(ms) ms")
            }
            netRow("画面", "\(ctrl.videoWidth)×\(ctrl.videoHeight) · \(ctrl.fps) FPS")
            netRow("实时码率", (ctrl.bitrateKbps >= 1000
                   ? String(format: "%.2f Mbps", Double(ctrl.bitrateKbps) / 1000.0)
                   : "\(ctrl.bitrateKbps) kbps") + String(localized: "（自适应）"))
            netRow("已收帧数", String(localized: "视频 \(ctrl.videoFramesReceived) · 音频 \(ctrl.audioFramesReceived)"))
            if ctrl.usingFastRelay {
                netRow("含传输开销", String(localized: "高画质约 2.5 GB/小时"))
            }
            netRow("已接收流量", ByteCountFormatter.string(fromByteCount: Int64(ctrl.receivedBytes), countStyle: .file))
            netRow("解码状态", ctrl.decoderStatus)
            let recording = ctrl.permissions.screenRecording ? String(localized: "已授权") : String(localized: "未授权")
            let control = ctrl.permissions.accessibility ? String(localized: "已授权") : String(localized: "未授权")
            netRow("Mac 权限", String(localized: "录屏\(recording) · 辅助功能\(control)"))
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .background(.black.opacity(0.7), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke(.white.opacity(0.15), lineWidth: 0.5)
        )
        .frame(maxWidth: 300, alignment: .leading)
    }

    private func netRow(_ title: LocalizedStringKey, _ value: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(title)
                .font(.caption2)
                .foregroundStyle(.white.opacity(0.68))
                .frame(width: 56, alignment: .leading)
            Text(value)
                .font(.caption2.monospacedDigit().weight(.medium))
                .foregroundStyle(.white)
                .lineLimit(1)
                .truncationMode(.middle)
        }
    }

    /// The keys a phone's keyboard lacks, right above it.
    private var keyBar: some View {
        VStack(alignment: .leading, spacing: 6) {
            if !ctrl.composing.isEmpty {
                Text(ctrl.composing)
                    .font(.subheadline)
                    .foregroundStyle(.white)
                    .lineLimit(1)
                    .padding(.horizontal, 10)
                    .frame(height: 30)
                    .background(.black.opacity(0.7), in: Capsule())
            }
            keyRow
        }
    }

    private var keyRow: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                modChip("⌘", "Command", mask: 8)
                modChip("⌃", "Control", mask: 2)
                modChip("⌥", "Option", mask: 4)
                modChip("⇧", "Shift", mask: 1)
                keyChip("Esc", code: MacKey.escape)
                keyChip("Tab", code: MacKey.tab)
                keyChip("←", code: MacKey.left)
                keyChip("↑", code: MacKey.up)
                keyChip("↓", code: MacKey.down)
                keyChip("→", code: MacKey.right)
            }
            .padding(.horizontal, 8)
        }
        .frame(height: RemoteDesktopCanvas.keyBarHeight - 8)
        .background(.black.opacity(0.7), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func modChip(_ title: String, _ name: String, mask: UInt32) -> some View {
        let on = (ctrl.modifiers & mask) != 0
        return Button { ctrl.modifiers ^= mask } label: {
            chip(title, on ? .black : .white, on ? .yellow : .white.opacity(0.2))
        }
        .accessibilityLabel(name)
        .accessibilityAddTraits(on ? .isSelected : [])
    }

    private func keyChip(_ title: String, code: UInt16) -> some View {
        Button { ctrl.sendKey(code) } label: { chip(title, .white, .white.opacity(0.2)) }
            .buttonRepeatBehavior(.enabled)
    }

    private func chip(_ title: String, _ ink: Color, _ fill: Color) -> some View {
        Text(title)
            .font(.subheadline.weight(.semibold))
            .foregroundStyle(ink)
            .frame(minWidth: 24)
            .padding(.horizontal, 8)
            .frame(height: 32)
            .background(fill, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }
}
