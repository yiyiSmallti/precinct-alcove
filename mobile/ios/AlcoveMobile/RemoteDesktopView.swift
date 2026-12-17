import AlcoveKit
import AVFoundation
import CoreMedia
import SwiftUI
import UIKit

/// Hardware-accelerated H.264 + AAC-LC A/V player for Alcove Remote Desktop.
/// Runs strictly over direct/P2P transport (never over relay).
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

            if self.displayLayer.isReadyForMoreMediaData {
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

private struct ScreenDisplayCanvas: UIViewRepresentable {
    let layer: AVSampleBufferDisplayLayer

    func makeUIView(context: Context) -> CanvasUIView {
        CanvasUIView(displayLayer: layer)
    }

    func updateUIView(_ uiView: CanvasUIView, context: Context) {}

    final class CanvasUIView: UIView {
        let displayLayer: AVSampleBufferDisplayLayer
        init(displayLayer: AVSampleBufferDisplayLayer) {
            self.displayLayer = displayLayer
            super.init(frame: .zero)
            backgroundColor = .black
            layer.addSublayer(displayLayer)
        }
        required init?(coder: NSCoder) { fatalError() }
        override func layoutSubviews() {
            super.layoutSubviews()
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            displayLayer.frame = bounds
            CATransaction.commit()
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
    var transportEndpoint = ""
    var displays: [ScreenDisplay] = []
    var activeDisplayID: UInt32 = 0
    var videoWidth = 1920
    var videoHeight = 1080
    var fps = 0
    var bitrateKbps = 0
    var videoFramesReceived = 0
    var audioFramesReceived = 0
    var decoderStatus = String(localized: "等待关键帧")
    var audioMuted = false
    var trackpadMode = false
    var permissions = ScreenPermissions(screenRecording: true, accessibility: true)
    var cursorX: Double = 0.5
    var cursorY: Double = 0.5

    let pipeline = ScreenAVPipeline()

    private var session: RemoteSession?
    private var ownsSession = false
    private var notifToken: UUID?
    private var closeToken: UUID?
    private var startGeneration = 0
    private var frameCount = 0
    private var windowBytes = 0
    private var lastFPSAt = Date()

    func start(model: AppModel) async {
        stop()
        let gen = startGeneration
        state = .connecting

        do {
            let sess: RemoteSession
            let owned: Bool
            if let direct = model.activeDirectSession {
                sess = direct
                owned = false
            } else {
                // Strictly direct/P2P only — never falls back to relay.
                sess = try await model.openDirectOnlySession()
                owned = true
            }
            guard gen == startGeneration else {
                if owned { sess.close() }
                return
            }
            session = sess
            ownsSession = owned
            transportLabel = NSLocalizedString(sess.transport.label, comment: "")
            transportEndpoint = sess.transport.endpoint
            fps = 0
            bitrateKbps = 0
            videoFramesReceived = 0
            audioFramesReceived = 0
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

            let list = try await sess.screenList()
            guard gen == startGeneration else { return }
            displays = list.displays
            permissions = list.permissions
            if !list.supported {
                state = .failed(list.reason ?? String(localized: "电脑端不支持屏幕共享"))
                return
            }

            notifToken = sess.onNotification { [weak self] n in
                guard let self else { return }
                switch n {
                case .screenVideo(let v):
                    self.pipeline.enqueueVideo(v)
                    let bytes = v.data.count + (v.sps?.count ?? 0) + (v.pps?.count ?? 0)
                    Task { @MainActor in self.recordVideoFrame(w: v.width, h: v.height, bytes: bytes) }
                case .screenAudio(let a):
                    self.pipeline.enqueueAudio(a)
                    let bytes = a.data.count
                    Task { @MainActor in self.recordAudioFrame(bytes: bytes) }
                case .screenState(let st):
                    Task { @MainActor in
                        if let p = st.permissions { self.permissions = p }
                        if !st.running, let err = st.error, !err.isEmpty {
                            self.state = .failed(err)
                        }
                    }
                default:
                    break
                }
            }
            closeToken = sess.onClose { [weak self, weak sess] err in
                Task { @MainActor in
                    guard let self, let sess, self.session === sess else { return }
                    if self.state == .streaming || self.state == .connecting {
                        self.cleanupSession()
                        self.pipeline.reset()
                        self.state = .failed(err?.localizedDescription ?? String(localized: "直连已断开，请重试"))
                    }
                }
            }

            let targetDisplay = activeDisplayID != 0 ? activeDisplayID : (displays.first(where: { $0.main == true })?.id ?? displays.first?.id)
            let started = try await sess.screenStart(ScreenStartRequest(
                displayId: targetDisplay, maxWidth: 0, fps: 60, bitrateKbps: 0, audio: true))
            guard gen == startGeneration else { return }
            activeDisplayID = started.displayId
            videoWidth = max(1, started.width)
            videoHeight = max(1, started.height)
            permissions = started.permissions
            state = .streaming
        } catch {
            guard gen == startGeneration else { return }
            state = .failed(error.localizedDescription)
            cleanupSession()
        }
    }

    func switchDisplay(_ id: UInt32) async {
        guard let sess = session, id != activeDisplayID else { return }
        pipeline.reset()
        do {
            let started = try await sess.screenStart(ScreenStartRequest(
                displayId: id, maxWidth: 0, fps: 60, bitrateKbps: 0, audio: true))
            activeDisplayID = started.displayId
            videoWidth = max(1, started.width)
            videoHeight = max(1, started.height)
        } catch {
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
        if let sess {
            Task { try? await sess.screenStop() }
        }
        cleanupSession()
        pipeline.reset()
        state = .idle
    }

    private func cleanupSession() {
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
        if let w, w > 0 { videoWidth = w }
        if let h, h > 0 { videoHeight = h }
        videoFramesReceived += 1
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
        windowBytes += bytes
    }

    func sendInput(_ req: ScreenInputRequest) {
        guard let sess = session, state == .streaming else { return }
        Task { try? await sess.screenInput(req) }
    }

    func tap(nx: Double, ny: Double) {
        cursorX = nx; cursorY = ny
        sendInput(ScreenInputRequest(kind: "move", x: nx, y: ny))
        sendInput(ScreenInputRequest(kind: "leftDown", x: nx, y: ny))
        sendInput(ScreenInputRequest(kind: "leftUp", x: nx, y: ny))
    }

    func rightClick(nx: Double, ny: Double) {
        cursorX = nx; cursorY = ny
        sendInput(ScreenInputRequest(kind: "rightDown", x: nx, y: ny))
        sendInput(ScreenInputRequest(kind: "rightUp", x: nx, y: ny))
    }

    func sendKey(_ code: UInt16, modifiers: UInt32 = 0) {
        sendInput(ScreenInputRequest(kind: "keyDown", keyCode: code, modifiers: modifiers))
        sendInput(ScreenInputRequest(kind: "keyUp", keyCode: code, modifiers: modifiers))
    }

    func sendText(_ text: String) {
        guard !text.isEmpty else { return }
        sendInput(ScreenInputRequest(kind: "text", text: text))
    }
}

struct RemoteDesktopView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var ctrl = RemoteDesktopController()
    @State private var showToolbar = true
    @State private var showNetworkInfo = false
    @State private var showKeyboard = false
    @State private var keyboardText = ""
    @State private var activeMods: UInt32 = 0
    @State private var dragging = false
    @State private var lastDragPt: CGPoint?

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()

            switch ctrl.state {
            case .streaming:
                videoStage
                    .onAppear { ctrl.requestKeyframe() }
            case .connecting, .idle:
                VStack(spacing: 14) {
                    ProgressView().tint(.white).scaleEffect(1.2)
                    Text("正在建立直连（局域网 / P2P 打洞，不走中继）…")
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.85))
                }
                .padding(24)
            case .failed(let msg):
                VStack(spacing: 16) {
                    Image(systemName: "wifi.exclamationmark")
                        .font(.system(size: 38))
                        .foregroundStyle(.orange)
                    Text("无法建立直连远程桌面")
                        .font(.headline)
                        .foregroundStyle(.white)
                    Text(msg)
                        .font(.subheadline)
                        .foregroundStyle(.white.opacity(0.8))
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 24)
                    HStack(spacing: 12) {
                        Button("重试直连") {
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

            if showToolbar {
                VStack(alignment: .leading, spacing: 8) {
                    topBar
                    if showNetworkInfo {
                        networkInfoCard
                            .transition(.opacity.combined(with: .move(edge: .top)))
                    }
                    Spacer()
                    if !ctrl.permissions.accessibility && ctrl.state == .streaming {
                        Text("提示：Mac 端尚未授予「辅助功能」权限，当前仅可观看，无法控制键鼠")
                            .font(.caption)
                            .foregroundStyle(.black)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(.yellow.opacity(0.92), in: Capsule())
                            .padding(.bottom, 6)
                    }
                    if showKeyboard {
                        keyboardBar
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
            }
        }
        .statusBarHidden(ctrl.state == .streaming && !showToolbar)
        .task {
            await ctrl.start(model: model)
        }
        .onChange(of: model.networkGeneration) { _, _ in
            Task { await ctrl.start(model: model) }
        }
        .onDisappear {
            ctrl.stop()
        }
    }

    private var videoStage: some View {
        GeometryReader { geo in
            let rect = aspectFitRect(
                content: CGSize(width: ctrl.videoWidth, height: ctrl.videoHeight),
                container: geo.size
            )
            ZStack {
                ScreenDisplayCanvas(layer: ctrl.pipeline.displayLayer)
                    .frame(width: geo.size.width, height: geo.size.height)

                Color.clear
                    .contentShape(Rectangle())
                    .gesture(
                        SpatialTapGesture()
                            .onEnded { value in
                                let (nx, ny) = normalized(point: value.location, in: rect)
                                ctrl.tap(nx: nx, ny: ny)
                            }
                    )
                    .simultaneousGesture(
                        DragGesture(minimumDistance: 4)
                            .onChanged { value in
                                if ctrl.trackpadMode {
                                    if let prev = lastDragPt {
                                        let dx = (value.location.x - prev.x) / max(1, rect.width)
                                        let dy = (value.location.y - prev.y) / max(1, rect.height)
                                        ctrl.cursorX = max(0, min(1, ctrl.cursorX + dx * 1.4))
                                        ctrl.cursorY = max(0, min(1, ctrl.cursorY + dy * 1.4))
                                        ctrl.sendInput(ScreenInputRequest(kind: "move", x: ctrl.cursorX, y: ctrl.cursorY))
                                    }
                                    lastDragPt = value.location
                                } else {
                                    let (nx, ny) = normalized(point: value.location, in: rect)
                                    ctrl.cursorX = nx; ctrl.cursorY = ny
                                    if !dragging {
                                        dragging = true
                                        ctrl.sendInput(ScreenInputRequest(kind: "leftDown", x: nx, y: ny))
                                    } else {
                                        ctrl.sendInput(ScreenInputRequest(kind: "leftDrag", x: nx, y: ny))
                                    }
                                }
                            }
                            .onEnded { value in
                                lastDragPt = nil
                                if dragging {
                                    dragging = false
                                    let (nx, ny) = normalized(point: value.location, in: rect)
                                    ctrl.sendInput(ScreenInputRequest(kind: "leftUp", x: nx, y: ny))
                                }
                            }
                    )
            }
        }
    }

    private var topBar: some View {
        HStack(spacing: 10) {
            Button {
                ctrl.stop()
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: 32, height: 32)
                    .background(.ultraThinMaterial, in: Circle())
            }

            if !ctrl.transportLabel.isEmpty {
                Button {
                    withAnimation(.easeInOut(duration: 0.18)) {
                        showNetworkInfo.toggle()
                    }
                } label: {
                    HStack(spacing: 6) {
                        Circle().fill(.green).frame(width: 7, height: 7)
                        Text("\(ctrl.transportLabel) · \(ctrl.fps) FPS")
                            .font(.caption.weight(.medium))
                            .foregroundStyle(.white)
                        Image(systemName: showNetworkInfo ? "chevron.up" : "chevron.down")
                            .font(.system(size: 9, weight: .semibold))
                            .foregroundStyle(.white.opacity(0.75))
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
                    .background(.ultraThinMaterial, in: Capsule())
                }
                .buttonStyle(.plain)
            }

            Spacer()

            if ctrl.displays.count > 1 {
                Menu {
                    ForEach(ctrl.displays) { d in
                        Button(d.name) {
                            Task { await ctrl.switchDisplay(d.id) }
                        }
                    }
                } label: {
                    Image(systemName: "display.2")
                        .foregroundStyle(.white)
                        .frame(width: 32, height: 32)
                        .background(.ultraThinMaterial, in: Circle())
                }
            }

            Button {
                ctrl.rightClick(nx: ctrl.cursorX, ny: ctrl.cursorY)
            } label: {
                Image(systemName: "computermouse")
                    .foregroundStyle(.white)
                    .frame(width: 32, height: 32)
                    .background(.ultraThinMaterial, in: Circle())
            }
            .accessibilityLabel("右键")

            Button {
                ctrl.trackpadMode.toggle()
            } label: {
                Image(systemName: ctrl.trackpadMode ? "hand.draw.fill" : "hand.tap")
                    .foregroundStyle(ctrl.trackpadMode ? .yellow : .white)
                    .frame(width: 32, height: 32)
                    .background(.ultraThinMaterial, in: Circle())
            }
            .accessibilityLabel(LocalizedStringKey(ctrl.trackpadMode ? "触控板模式" : "直触模式"))

            Button {
                ctrl.toggleMute()
            } label: {
                Image(systemName: ctrl.audioMuted ? "speaker.slash.fill" : "speaker.wave.2.fill")
                    .foregroundStyle(ctrl.audioMuted ? .red : .white)
                    .frame(width: 32, height: 32)
                    .background(.ultraThinMaterial, in: Circle())
            }

            Button {
                showKeyboard.toggle()
            } label: {
                Image(systemName: "keyboard")
                    .foregroundStyle(showKeyboard ? .yellow : .white)
                    .frame(width: 32, height: 32)
                    .background(.ultraThinMaterial, in: Circle())
            }
        }
    }

    private var networkInfoCard: some View {
        VStack(alignment: .leading, spacing: 6) {
            netRow("连接方式", ctrl.transportLabel.isEmpty ? "—" : ctrl.transportLabel)
            if !ctrl.transportEndpoint.isEmpty {
                netRow("对端地址", ctrl.transportEndpoint)
            }
            netRow("本机网络", model.currentNetworkPath?.displayLabel ?? String(localized: "检测中…"))
            netRow("画面", "\(ctrl.videoWidth)×\(ctrl.videoHeight) · \(ctrl.fps) FPS")
            netRow("实时码率", (ctrl.bitrateKbps >= 1000
                   ? String(format: "%.2f Mbps", Double(ctrl.bitrateKbps) / 1000.0)
                   : "\(ctrl.bitrateKbps) kbps") + String(localized: "（自适应）"))
            netRow("已收帧数", String(localized: "视频 \(ctrl.videoFramesReceived) · 音频 \(ctrl.audioFramesReceived)"))
            netRow("解码状态", ctrl.decoderStatus)
            let recording = ctrl.permissions.screenRecording ? String(localized: "已授权") : String(localized: "未授权")
            let control = ctrl.permissions.accessibility ? String(localized: "已授权") : String(localized: "未授权")
            netRow("Mac 权限", String(localized: "录屏\(recording) · 辅助功能\(control)"))
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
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

    private var keyboardBar: some View {
        VStack(spacing: 8) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    modChip("⌘", mask: 8)
                    modChip("⌃", mask: 2)
                    modChip("⌥", mask: 4)
                    modChip("⇧", mask: 1)
                    keyChip("Esc", code: 53)
                    keyChip("Tab", code: 48)
                    keyChip("⌫", code: 51)
                    keyChip("↵", code: 36)
                    keyChip("↑", code: 126)
                    keyChip("↓", code: 125)
                    keyChip("←", code: 123)
                    keyChip("→", code: 124)
                }
            }
            HStack(spacing: 8) {
                TextField("输入文字发送到 Mac…", text: $keyboardText)
                    .textFieldStyle(.roundedBorder)
                    .submitLabel(.send)
                    .onSubmit {
                        ctrl.sendText(keyboardText)
                        keyboardText = ""
                    }
                Button("发送") {
                    ctrl.sendText(keyboardText)
                    keyboardText = ""
                }
                .buttonStyle(.borderedProminent)
            }
        }
        .padding(10)
        .background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
    }

    private func modChip(_ title: String, mask: UInt32) -> some View {
        let on = (activeMods & mask) != 0
        return Button(title) {
            if on { activeMods &= ~mask } else { activeMods |= mask }
        }
        .font(.caption.weight(.semibold))
        .foregroundStyle(on ? .black : .white)
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(on ? Color.yellow : Color.white.opacity(0.2), in: Capsule())
    }

    private func keyChip(_ title: String, code: UInt16) -> some View {
        Button(title) {
            ctrl.sendKey(code, modifiers: activeMods)
            activeMods = 0
        }
        .font(.caption.weight(.medium))
        .foregroundStyle(.white)
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(Color.white.opacity(0.2), in: Capsule())
    }

    private func aspectFitRect(content: CGSize, container: CGSize) -> CGRect {
        guard content.width > 0, content.height > 0, container.width > 0, container.height > 0 else {
            return CGRect(origin: .zero, size: container)
        }
        let scale = min(container.width / content.width, container.height / content.height)
        let w = content.width * scale
        let h = content.height * scale
        return CGRect(x: (container.width - w) / 2, y: (container.height - h) / 2, width: w, height: h)
    }

    private func normalized(point: CGPoint, in rect: CGRect) -> (Double, Double) {
        let nx = max(0, min(1, Double((point.x - rect.minX) / max(1, rect.width))))
        let ny = max(0, min(1, Double((point.y - rect.minY) / max(1, rect.height))))
        return (nx, ny)
    }
}
