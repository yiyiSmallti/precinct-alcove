import AlcoveKit
import SwiftUI
import UIKit

@MainActor
@Observable
final class RemoteDesktopController {
    enum State: Equatable {
        case idle
        case connecting
        case streaming
        /// The picture was there and is being fetched again.
        case reconnecting
        case failed(ScreenFailure)
    }

    /// A short word at the edge of the picture.
    struct Notice: Equatable {
        let id = UUID()
        var text: String
        var symbol: String
    }

    /// Stays bound to the desktop the user picked, even if a notification
    /// changes the application's active desktop during the handshake.
    private let target: TrustedDesktop?
    private(set) var previewing: Bool
    private(set) var fullScreenOnly = false

    init(target: TrustedDesktop? = nil, preview: Bool = false) {
        self.target = target
        self.previewing = preview
    }

    private func matches(_ model: AppModel) -> Bool {
        guard let target else { return true }
        return model.active?.deviceID == target.deviceID && model.active?.publicKey == target.publicKey && !model.readOnly
    }

    var state: State = .idle
    var transportLabel = ""
    var displays: [ScreenDisplay] = []
    var activeDisplayID: UInt32 = 0
    var videoWidth = 1920
    var videoHeight = 1080
    var fps = 0
    var roundTripMs: Int?
    var link = ScreenLinkHealth.Level.good
    private var orderedInput = false
    private var inputWatch = ScreenInputWatch()
    @ObservationIgnored private var openedAt = ProcessInfo.processInfo.systemUptime
    private(set) var firstPictureMs: Int?
    var inputStatus: String {
        if !permissions.accessibility { return String(localized: "只看画面") }
        if inputStalled { return String(localized: "输入待确认") }
        if !inputWatch.enabled { return String(localized: "电脑未提供回执") }
        if inputWatch.pending { return String(localized: "等待电脑确认") }
        if inputWatch.confirmed { return String(localized: "电脑端已收到") }
        return String(localized: "尚未操作")
    }
    var chatPath: String {
        switch watching?.link {
        case .online(let transport): NSLocalizedString(transport.label, comment: "")
        case .connecting: String(localized: "连接中…")
        default: String(localized: "未连接")
        }
    }
    private(set) var inputStalled = false {
        didSet {
            if inputStalled && !oldValue {
                canvas?.letGo()
                modifiers = 0
            }
        }
    }
    private(set) var localCursor = false
    private(set) var keyLayout: ScreenKeyLayout = .general
    @ObservationIgnored private var automatic = ScreenAutoQuality()
    private(set) var saving = false
    var effectiveQuality: ScreenQuality { saving ? .saver : prefs.quality }
    var bitrateKbps = 0
    var videoFramesReceived = 0
    var audioFramesReceived = 0
    var receivedBytes = 0
    var decoderStatus = String(localized: "等待关键帧")
    var permissions = ScreenPermissions(screenRecording: true, accessibility: true)
    var clipboard = false
    var canWindow = false
    var canFocus = false
    var offersSwitcher: Bool { canFocus && canWindow && permissions.accessibility && windowID == nil && !previewing }
    private(set) var focusing = false
    private(set) var appRevision = 0
    var canFit = false
    var fitting: Bool { windowID == nil ? prefs.fit : prefs.fitWindow }
    var offersFit: Bool { permissions.accessibility && (windowID == nil ? canFit : canWindow) }
    var offersDisplay: Bool { displays.count > 1 || canWindow || offersFit }
    /// What the desktop says the picture is of; nil from an older one.
    var source: ScreenSource?
    /// The window chosen to be seen alone, for as long as the page is open.
    var windowID: UInt32?
    /// The desktop sent frames that are not on the screen.
    var frozen = false
    /// The Mac is changing a window's or a display's shape.
    var reshaping = false
    /// Something is on the picture, be it from before the connection dropped.
    var hasPicture = false
    var notice: Notice?
    /// Modifier keys held for the next key or click.
    var modifiers: UInt32 = 0 {
        didSet { canvas?.modifiersChanged(held: modifiers != 0) }
    }
    /// What an input method is still spelling out.
    var composing = ""
    /// What the canvas is showing, for the buttons around it.
    var fit = ScreenViewport.Fit.whole
    var keyboardUp = false
    @ObservationIgnored var showingTools = false
    @ObservationIgnored weak var canvas: RemoteDesktopCanvas?

    /// Remembered for the computer in front.
    var prefs = ScreenPreferences() {
        didSet { if let computer { prefs.save(computer) } }
    }
    @ObservationIgnored private var computer: String?

    let pipeline = ScreenAVPipeline()

    @ObservationIgnored private weak var watching: AppModel?
    private var session: RemoteSession?
    private var ownsSession = false
    private var notifToken: UUID?
    private var closeToken: UUID?
    private var startGeneration = 0
    private var windowBytes = 0
    @ObservationIgnored private var health = ScreenLinkHealth()
    @ObservationIgnored private var freeze = ScreenFreezeWatch()
    /// Between asking for a picture and being told that it started.
    private var asking = false
    @ObservationIgnored private var asleep = false
    @ObservationIgnored private var askedToFit = false
    @ObservationIgnored private var asks = 0
    /// The phone's room for the picture.
    @ObservationIgnored private var room: RemoteDesktopLayout?
    private var turning: Task<Void, Never>?

    private var remainingRetries = Connector.directRetries[...]
    private var directRetry: Task<Void, Never>?
    private var firstFrame: Task<Void, Never>?
    private var ticker: Task<Void, Never>?
    private var again: Task<Void, Never>?
    private var noticeEnd: Task<Void, Never>?
    private var retry = ScreenRetry()
    private var droppedAt: Date?
    private var streamingSince: Date?
    private var away = false
    var usingFastRelay = false

    /// The picture's size: the display's own points where they fit what
    /// arrives, so another quality neither moves nor rescales the view.
    var pictureSize: CGSize {
        let video = CGSize(width: videoWidth, height: videoHeight)
        if let s = source {
            guard s.width > 0, s.height > 0,
                  abs(Double(s.width) / Double(s.height) * video.height / video.width - 1) < 0.02 else { return video }
            return CGSize(width: s.width, height: s.height)
        }
        guard let d = displays.first(where: { $0.id == activeDisplayID }), d.width > 0, d.height > 0,
              abs(Double(d.width) / Double(d.height) * video.height / video.width - 1) < 0.01 else { return video }
        return CGSize(width: d.width, height: d.height)
    }

    // MARK: Coming and going

    /// Starts from nothing, as when the page opens or the person retries.
    /// The preview hands the existing, authenticated connection to the full screen.
    /// Do not let the old image accept input during the change of target or scale.
    func openFullScreen(model: AppModel) async {
        guard matches(model) else { stop(); return }
        guard previewing else { return await start(model: model) }
        previewing = false
        fullScreenOnly = false
        openedAt = ProcessInfo.processInfo.systemUptime
        firstPictureMs = nil
        if case .failed = state { return }
        guard session != nil, state == .streaming else { return await start(model: model) }
        pipeline.setMuted(prefs.muted)
        pipeline.activateAudio()
        await restream(display: activeDisplayID, wiping: true, model: model)
    }

    func start(model: AppModel) async {
        guard matches(model) else { stop(); return }
        if computer != model.active?.deviceID {
            computer = nil // Loading is not a change to save.
            prefs = model.active.map { ScreenPreferences.load($0.deviceID) } ?? ScreenPreferences()
            computer = model.active?.deviceID
        }
        pipeline.setMuted(previewing || prefs.muted)
        windowID = nil
        freshTries()
        hasPicture = false
        await begin(model: model, as: .connecting)
    }

    /// The network changed under the connection, or the app came back: the
    /// old path is gone, whatever its socket still says.
    func resume(model: AppModel) async {
        guard !away else { return }
        switch state {
        case .idle: return
        case .failed(let why):
            if !why.isFinal { await start(model: model) }
        default:
            freshTries()
            await begin(model: model, as: hasPicture ? .reconnecting : .connecting)
        }
    }

    func setForeground(_ on: Bool, model: AppModel) async {
        if on {
            guard away else { return }
            away = false
            await resume(model: model)
        } else if !away {
            away = true
            guard state == .streaming || state == .reconnecting || state == .connecting else { return }
            // iOS suspends the app soon anyway; stop the capture properly.
            detach()
            pipeline.reset(keepingPicture: hasPicture)
            state = hasPicture ? .reconnecting : .connecting
        }
    }

    /// Ends it for good, with everything still waiting to happen.
    func stop() {
        detach()
        turning?.cancel()
        noticeEnd?.cancel()
        notice = nil
        away = false
        hasPicture = false
        pipeline.reset()
        state = .idle
    }

    private func freshTries() {
        remainingRetries = Connector.directRetries[...]
        retry = ScreenRetry()
        droppedAt = nil
    }

    private func detach() {
        canvas?.letGo()
        startGeneration += 1
        let sess = session
        if let sess, !ownsSession, notifToken != nil {
            sess.postScreenStop()
        }
        cleanupSession()
    }

    /// The app's own connection, once it is back up; two at once would race
    /// each other through the same NAT.
    private func sharedSession(_ model: AppModel, generation gen: Int, returning: Bool) async -> RemoteSession? {
        var dialing = false
        let start = Date()
        while gen == startGeneration {
            if let s = model.activeRemoteSession, s.isOpen { return s }
            let waited = Date().timeIntervalSince(start)
            switch model.link {
            case .connecting:
                dialing = true
                if waited > 8 { return nil }
            case .offline(_, rejected: true): return nil
            default:
                if dialing || !returning || waited > 2.5 { return nil }
            }
            do { try await Task.sleep(for: .milliseconds(100)) } catch { return nil }
        }
        return nil
    }

    private func begin(model: AppModel, as entry: State, allowFastRelay: Bool = true, upgraded: RemoteSession? = nil) async {
        guard matches(model) else { upgraded?.close(); stop(); return }
        detach()
        openedAt = ProcessInfo.processInfo.systemUptime
        firstPictureMs = nil
        pipeline.reset(keepingPicture: hasPicture)
        if !previewing { pipeline.activateAudio() }
        let gen = startGeneration
        state = entry
        var listed: ScreenPermissions?

        do {
            let base: RemoteSession
            let owned: Bool
            if let upgraded {
                base = upgraded
                owned = true
            } else if let shared = await sharedSession(model, generation: gen, returning: entry == .reconnecting) {
                base = shared
                owned = false
            } else {
                guard gen == startGeneration else { return }
                base = try await model.openRemoteSession()
                owned = true
            }
            guard gen == startGeneration else {
                if owned { base.close() }
                return
            }
            if let target, base.peer.deviceID != target.deviceID || base.peer.publicKey != target.publicKey || !matches(model) {
                if owned { base.close() }
                throw ScreenFailure(.refused)
            }
            session = base
            ownsSession = owned
            transportLabel = base.canStreamScreen ? NSLocalizedString(base.transport.label, comment: "") : ""
            fps = 0
            roundTripMs = nil
            link = .good
            health = ScreenLinkHealth()
            automatic = ScreenAutoQuality()
            saving = false
            freeze = ScreenFreezeWatch()
            frozen = false
            orderedInput = false
            bitrateKbps = 0
            videoFramesReceived = 0
            audioFramesReceived = 0
            if entry == .connecting { receivedBytes = 0 }
            decoderStatus = String(localized: "等待关键帧")
            windowBytes = 0
            listenToPipeline()

            // Probe first. A host that predates previews ignores "preview" and
            // would replace the active viewer. Do not reserve a relay for it.
            let list = try await base.screenList(allowFastRelay: allowFastRelay && !previewing)
            guard gen == startGeneration else { return }
            displays = list.displays
            permissions = list.permissions
            listed = list.permissions
            clipboard = list.clipboard == true
            canWindow = list.windows == true
            canFocus = list.focusWindow == true
            canFit = list.phoneDisplay == true
            if !list.supported {
                throw list.reason.map { ScreenFailure(host: $0) } ?? ScreenFailure(.unsupported)
            }

            if previewing && list.canPreview != true {
                cleanupSession()
                pipeline.reset()
                hasPicture = false
                fullScreenOnly = true
                state = .idle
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
            var noPath: Error?
            if base.transport.isRelayed, directSession() == nil, let identity = model.identity {
                if allowFastRelay {
                    var offer = list.screenRelay
                    if previewing {
                        offer = try? await base.screenList(allowFastRelay: true).screenRelay
                        guard gen == startGeneration else { return }
                    }
                    if let offer, directSession() == nil {
                        candidate = try? await Connector.openScreenRelay(offer, from: base, local: identity)
                    }
                }
                // An existing control relay may outlive a temporary NAT failure.
                // Retry P2P once without replacing the shared chat session.
                if candidate == nil, gen == startGeneration, directSession() == nil,
                   let desk = model.active, desk.deviceID == base.peer.deviceID, desk.publicKey == base.peer.publicKey {
                    do { candidate = try await Connector.connectDirectOnly(local: identity, to: desk) } catch { noPath = error }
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
                throw ScreenFailure(.noPath, detail: (noPath as? PunchFailure)?.localizedDescription ?? "")
            }
            if owned && sess !== base { base.close() }
            session = sess
            usingFastRelay = sess.isScreenRelay
            transportLabel = usingFastRelay ? String(localized: "高速中继") : NSLocalizedString(sess.transport.label, comment: "")
            let promoted = upgraded != nil && sess === upgraded
            listen(to: sess, model: model, generation: gen, promoted: promoted)

            guard matches(model) else { stop(); return }
            asking = true
            let started = try await sess.screenStart(request(display: targetDisplay))
            guard gen == startGeneration, session === sess else { return }
            asking = false
            take(started)
            state = .streaming
            streamingSince = Date()
            watching = model
            tick(generation: gen)
            if usingFastRelay { retryDirect(model: model, relay: sess, generation: gen) }
            expectFirstFrame(model: model, generation: gen, promoted: promoted)
        } catch {
            guard gen == startGeneration else { return }
            if (usingFastRelay || upgraded != nil), model.active?.deviceID == session?.peer.deviceID,
               model.active?.publicKey == session?.peer.publicKey {
                await begin(model: model, as: entry, allowFastRelay: upgraded != nil)
                return
            }
            let why = ScreenFailure(error, permissions: listed, networkUp: model.currentNetworkPath?.satisfied ?? true)
            if entry == .reconnecting { retryLater(why, model: model) } else { fail(why) }
        }
    }

    private var targetDisplay: UInt32? {
        let known = Set(displays.map(\.id))
        if activeDisplayID != 0, known.isEmpty || known.contains(activeDisplayID) { return activeDisplayID }
        if let kept = prefs.displayID, known.contains(kept) { return kept }
        return displays.first(where: { $0.main == true })?.id ?? displays.first?.id
    }

    private func take(_ started: ScreenStartResponse) {
        canvas?.setCursor(nil)
        appRevision += 1
        focusing = false
        orderedInput = started.orderedInput == true
        inputWatch.reset(enabled: started.inputFeedback == true && !previewing)
        inputStalled = false
        localCursor = started.localCursor == true
        activeDisplayID = started.displayId
        videoWidth = max(1, started.width)
        videoHeight = max(1, started.height)
        permissions = started.permissions
        if let c = started.clipboard { clipboard = c }
        if let s = started.source { show(s, note: started.note) }
    }

    private func request(display: UInt32?) -> ScreenStartRequest {
        if previewing {
            askedToFit = false
            return .preview(displayID: display)
        }
        var req = ScreenStartRequest.interactive(displayID: display, quality: effectiveQuality)
        req.localCursor = prefs.trackpad && permissions.accessibility
        if canWindow { req.windowId = windowID }
        if fitting, offersFit, var layout = room {
            // A screen list or mode change can precede the next SwiftUI
            // layout pass. Size the request for the controls we will show.
            layout.input = permissions.accessibility
            layout.trackpad = prefs.trackpad
            req.fit(layout.picture)
        }
        askedToFit = req.fitWidth != nil
        return req
    }

    /// The desktop has the last word on what is shown: a window may have
    /// closed, or macOS refused a display.
    private func show(_ s: ScreenSource, note: String?) {
        source = s
        activeDisplayID = s.displayId
        windowID = s.windowId.flatMap { $0 == 0 ? nil : $0 }
        if askedToFit, windowID == nil, s.phoneDisplay != true { prefs.fit = false }
        if let note, !note.isEmpty { say(Self.words(note), "macwindow", for: 6) }
    }

    /// The desktop writes Chinese; some of its notes end in macOS' own words.
    static func words(_ note: String) -> String {
        let known = NSLocalizedString(note, comment: "")
        guard known == note, let colon = note.firstIndex(of: "：") else { return known }
        let end = note.index(after: colon)
        return NSLocalizedString(String(note[..<end]), comment: "") + NSLocalizedString(String(note[end...]), comment: "")
    }

    private func listenToPipeline() {
        pipeline.onNeedKeyframe = { [weak self] in
            Task { @MainActor in self?.requestKeyframe() }
        }
        pipeline.onDecoderStatus = { [weak self] st in
            Task { @MainActor in
                if self?.decoderStatus != st { self?.decoderStatus = st }
            }
        }
        let gen = startGeneration
        pipeline.onShown = { [weak self] seq in
            let at = ProcessInfo.processInfo.systemUptime
            Task { @MainActor in
                guard let self, self.startGeneration == gen else { return }
                self.freeze.shown(seq, at: at)
                if !self.asking {
                    if self.firstPictureMs == nil { self.firstPictureMs = max(0, Int((at - self.openedAt) * 1000)) }
                    if !self.hasPicture { self.hasPicture = true }
                }
            }
        }
    }

    private func listen(to sess: RemoteSession, model: AppModel, generation gen: Int, promoted: Bool) {
        notifToken = sess.onNotification { [weak self, weak model] n in
            guard let self else { return }
            switch n {
            case .screenVideo(let v):
                self.receive(v, generation: gen)
            case .screenAudio(let a):
                self.pipeline.enqueueAudio(a)
                let bytes = a.data.count
                Task { @MainActor in
                    guard self.startGeneration == gen else { return }
                    self.recordAudioFrame(bytes: bytes)
                }
            case .screenPulse(let p):
                let at = ProcessInfo.processInfo.systemUptime
                Task { @MainActor in
                    guard self.startGeneration == gen, !self.asking else { return }
                    self.freeze.pulse(p, at: at)
                    if self.localCursor, let cursor = p.cursor { self.canvas?.setCursor(cursor) }
                    if let ack = p.inputAck { self.inputWatch.acknowledge(ack, at: at) }
                    self.inputStalled = self.inputWatch.stalled(at: at)
                    self.keyLayout = p.keyLayout.flatMap(ScreenKeyLayout.init) ?? .general
                    let asleep = p.asleep == true
                    if asleep, !self.asleep, !self.previewing, self.hasPicture, self.permissions.accessibility { self.say(String(localized: "电脑的屏幕休眠了，轻点画面唤醒它"), "moon.zzz", for: 6) }
                    self.asleep = asleep
                }
            case .screenState(let st):
                Task { @MainActor in
                    guard self.startGeneration == gen, let model else { return }
                    if let p = st.permissions { self.permissions = p }
                    if st.running, let s = st.source, !self.asking {
                        self.canvas?.letGo()
                        self.show(s, note: st.note)
                    }
                    // While starting, the answer to the call says the same.
                    if self.state == .streaming, !st.running, let err = st.error, !err.isEmpty {
                        self.dropped(ScreenFailure(host: err, permissions: st.permissions), model: model)
                    }
                }
            default:
                break
            }
        }
        closeToken = sess.onClose { [weak self, weak sess, weak model] err in
            Task { @MainActor in
                guard let self, let sess, let model, self.session === sess else { return }
                guard self.state == .streaming || self.state == .connecting || self.state == .reconnecting else { return }
                // A relay that broke off is not asked again at once.
                let relay = !(sess.isScreenRelay && !promoted)
                self.dropped(ScreenFailure(err, networkUp: model.currentNetworkPath?.satisfied ?? true),
                             model: model, allowFastRelay: relay)
            }
        }
    }

    nonisolated func receive(_ v: ScreenVideoPush, generation gen: Int) {
        pipeline.enqueueVideo(v)
        let bytes = v.data.count + (v.sps?.count ?? 0) + (v.pps?.count ?? 0)
        let at = ProcessInfo.processInfo.systemUptime
        Task { @MainActor in
            guard self.startGeneration == gen else { return }
            self.health.frame(seq: v.seq, ptsUs: v.ptsUs, roundTripMs: v.roundTripMs, at: at)
            self.recordVideoFrame(w: v.width, h: v.height, bytes: bytes)
        }
    }

    // MARK: Dropping and trying again

    private func dropped(_ why: ScreenFailure, model: AppModel, allowFastRelay: Bool = true) {
        retry.dropped(afterStreaming: streamingSince.map { Date().timeIntervalSince($0) } ?? 0)
        if retry.attempt == 0 { droppedAt = nil }
        canvas?.letGo()
        modifiers = 0
        startGeneration += 1
        cleanupSession()
        pipeline.reset(keepingPicture: hasPicture)
        state = .reconnecting
        retryLater(why, model: model, allowFastRelay: allowFastRelay)
    }

    private func retryLater(_ why: ScreenFailure, model: AppModel, allowFastRelay: Bool = true) {
        let since = droppedAt ?? Date()
        droppedAt = since
        guard !why.isFinal, let delay = retry.next(after: Date().timeIntervalSince(since)) else { return fail(why) }
        cleanupSession()
        let gen = startGeneration
        again = Task { [weak self, weak model] in
            do { try await Task.sleep(for: .seconds(delay)) } catch { return }
            guard let self, let model, gen == self.startGeneration else { return }
            self.again = nil // Not cancelled by the start it makes.
            await self.begin(model: model, as: .reconnecting, allowFastRelay: allowFastRelay)
        }
    }

    private func fail(_ why: ScreenFailure) {
        cleanupSession()
        hasPicture = false
        pipeline.reset()
        state = .failed(why)
    }

    /// Capture starts with an IDR. Avoid a second full desktop on the wire
    /// unless the first frame went missing.
    private func expectFirstFrame(model: AppModel, generation gen: Int, promoted: Bool) {
        let restarts = usingFastRelay || promoted
        firstFrame?.cancel()
        firstFrame = Task { [weak self, weak model] in
            do { try await Task.sleep(for: .milliseconds(500)) } catch { return }
            guard let self, gen == self.startGeneration, (self.videoFramesReceived == 0 || !self.hasPicture) else { return }
            self.requestKeyframe()
            guard restarts else { return }
            do { try await Task.sleep(for: .milliseconds(4500)) } catch { return }
            guard let model, gen == self.startGeneration, (self.videoFramesReceived == 0 || !self.hasPicture),
                  model.active?.deviceID == self.session?.peer.deviceID else { return }
            self.firstFrame = nil
            await self.begin(model: model, as: self.hasPicture ? .reconnecting : .connecting, allowFastRelay: promoted)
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
                await self.begin(model: model, as: self.hasPicture ? .reconnecting : .connecting, allowFastRelay: false, upgraded: direct)
                return
            }
        }
    }

    func preferDirectSession(model: AppModel) async {
        guard usingFastRelay, let current = model.activeRemoteSession, current.isOpen,
              !current.transport.isRelayed, current.peer.deviceID == session?.peer.deviceID,
              current.peer.publicKey == session?.peer.publicKey else { return }
        await resume(model: model)
    }

    private func cleanupSession() {
        focusing = false
        inputWatch.reset(enabled: false)
        inputStalled = false
        localCursor = false
        keyLayout = .general
        asking = false
        reshaping = false
        frozen = false
        directRetry?.cancel()
        directRetry = nil
        firstFrame?.cancel()
        firstFrame = nil
        ticker?.cancel()
        ticker = nil
        again?.cancel()
        again = nil
        streamingSince = nil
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

    // MARK: Choices

    func switchDisplay(_ id: UInt32, model: AppModel) async {
        guard id != activeDisplayID || windowID != nil || prefs.fit else { return }
        // A physical display is an explicit way out of the virtual one.
        prefs.fit = false
        windowID = nil
        if await restream(display: id, wiping: true, model: model) {
            prefs.displayID = displays.first { $0.id == id }?.main == true ? nil : id
        }
    }

    func setTrackpad(_ on: Bool, model: AppModel) async {
        guard state == .streaming, !previewing, !asking, prefs.trackpad != on else { return }
        canvas?.letGo()
        prefs.trackpad = on
        // The helper must agree to remove its pointer before the phone draws one.
        if on || localCursor || fitting {
            await restream(display: activeDisplayID, wiping: false, model: model)
        }
    }

    func setQuality(_ quality: ScreenQuality, model: AppModel) async {
        guard quality != prefs.quality || saving else { return }
        automatic = ScreenAutoQuality()
        saving = false
        prefs.quality = quality
        await restream(display: activeDisplayID, wiping: false, model: model)
    }

    /// One window alone, or with nil the whole screen again.
    func watch(window id: UInt32?, model: AppModel) async {
        guard id != windowID else { return }
        windowID = id
        await restream(display: activeDisplayID, wiping: true, model: model)
    }

    func setFit(_ on: Bool, model: AppModel) async {
        guard on != fitting, !on || offersFit else { return }
        if windowID == nil { prefs.fit = on } else { prefs.fitWindow = on }
        await restream(display: activeDisplayID, wiping: false, model: model)
    }

    /// Asked for when the list opens, so it is never an old one. nil: the
    /// reason was said.
    func listWindows(thumbnails: Bool = false, scope: RemoteSession.WindowScope = .capture) async -> [ScreenWindow]? {
        #if DEBUG
        if let demoWindows { return demoWindows }
        #endif
        guard scope == .capture || offersSwitcher else { return nil }
        guard let sess = session, state == .streaming else { return nil }
        let revision = appRevision
        do {
            let result = try await sess.screenWindows(thumbnails: thumbnails, scope: scope)
            guard !Task.isCancelled, session === sess, appRevision == revision else { return nil }
            return result
        } catch {
            if thumbnails || scope == .apps || Task.isCancelled || session !== sess { return nil }
            say(String(localized: "没有拿到电脑上的窗口：\(error.localizedDescription)"), "exclamationmark.triangle")
            return nil
        }
    }

    func focusWindow(_ id: UInt32?) async {
        guard canInput, offersSwitcher else { return }
        canvas?.letGo()
        modifiers = 0
        #if DEBUG
        if var list = demoWindows {
            if let index = list.firstIndex(where: { $0.id == (id ?? list.dropFirst().first?.id) }) {
                let selected = list.remove(at: index)
                list.insert(selected, at: 0)
                demoWindows = list
                appRevision += 1
            }
            return
        }
        #endif
        guard let sess = session, let model = watching, matches(model),
              !inputWatch.stalled(at: ProcessInfo.processInfo.systemUptime) else { return }
        let revision = appRevision
        focusing = true
        do {
            try await sess.focusScreenWindow(id)
        } catch {
            guard session === sess, revision == appRevision else { return }
            say(String(localized: "无法切换到这个窗口，请重新选择"), "macwindow")
        }
        guard session === sess, revision == appRevision else { return }
        focusing = false
        appRevision += 1
    }

    /// Without the keyboard. A phone turned the other way needs another
    /// shape; one that is still turning can wait.
    func room(_ layout: RemoteDesktopLayout, model: AppModel) {
        let turned = room.map { abs(layout.picture.width - $0.picture.width) > 1 } ?? false
        guard turned || !keyboardUp else { return }
        room = layout
        guard !previewing, turned, fitting, state == .streaming else { return }
        turning?.cancel()
        turning = Task { [weak self, weak model] in
            do { try await Task.sleep(for: .milliseconds(600)) } catch { return }
            guard let self, let model, self.fitting, self.state == .streaming else { return }
            // Not cancelled by another turn from here on.
            self.turning = nil
            await self.restream(display: self.activeDisplayID, wiping: false, model: model)
        }
    }

    /// Asks for the picture anew over the same connection.
    @discardableResult
    private func restream(display: UInt32, wiping: Bool, model: AppModel) async -> Bool {
        guard let sess = session, state == .streaming, matches(model), !previewing else { return false }
        canvas?.letGo()
        if wiping {
            hasPicture = false
            videoFramesReceived = 0
        }
        pipeline.reset(keepingPicture: !wiping)
        asks += 1
        let mine = asks
        asking = true
        reshaping = fitting || source?.phoneDisplay == true
        health = ScreenLinkHealth()
        freeze = ScreenFreezeWatch()
        frozen = false
        do {
            let started = try await sess.screenStart(request(display: display == 0 ? nil : display))
            guard session === sess, mine == asks else { return false }
            asking = false
            reshaping = false
            take(started)
            if wiping { expectFirstFrame(model: model, generation: startGeneration, promoted: false) }
            return true
        } catch {
            guard session === sess, mine == asks else { return false }
            dropped(ScreenFailure(error, networkUp: model.currentNetworkPath?.satisfied ?? true), model: model)
            return false
        }
    }

    func setMuted(_ muted: Bool) {
        prefs.muted = muted
        pipeline.setMuted(muted)
    }

    func copyFromComputer() async {
        guard let sess = session, state == .streaming else { return }
        let asked = Date()
        do {
            let got = try await sess.screenClipboard()
            if got.concealed == true {
                say(String(localized: "电脑剪贴板里是密码管理器标记的内容，没有复制"), "lock")
            } else if let text = got.text, !text.isEmpty {
                UIPasteboard.general.string = text
                say(got.truncated == true ? String(localized: "内容太长，只复制了前 256 KB") : String(localized: "已复制到手机"), "checkmark")
            } else {
                say(String(localized: "电脑剪贴板里没有文字"), "doc.on.clipboard")
            }
        } catch {
            // macOS asks at the Mac before another app may read what was
            // copied, and the desktop waits only a few seconds for that.
            let words = error.localizedDescription
            let late = Date().timeIntervalSince(asked) > 4.5
            say(late ? String(localized: "电脑没有回应。macOS 可能在问是否允许读取剪贴板，请在电脑上点允许后再试")
                     : String(localized: "没有复制成功：\(words)"), "exclamationmark.triangle", for: late ? 7 : 3.5)
        }
    }

    /// Reads the phone's clipboard here and nowhere else, so iOS asks only
    /// when the person tapped for it.
    func pasteToComputer() async {
        guard let sess = session, state == .streaming else { return }
        guard UIPasteboard.general.hasStrings else {
            return say(String(localized: "手机剪贴板里没有文字"), "doc.on.clipboard")
        }
        guard let text = UIPasteboard.general.string, !text.isEmpty else {
            return say(String(localized: "没有读取手机剪贴板的权限"), "lock")
        }
        do {
            try await sess.setScreenClipboard(text)
            say(String(localized: "已放进电脑剪贴板，按 ⌘V 粘贴"), "checkmark")
        } catch {
            say(String(localized: "没有放进电脑剪贴板：\(error.localizedDescription)"), "exclamationmark.triangle")
        }
    }

    func say(_ text: String, _ symbol: String, for seconds: TimeInterval = 3.5) {
        notice = Notice(text: text, symbol: symbol)
        AccessibilityNotification.Announcement(text).post()
        noticeEnd?.cancel()
        noticeEnd = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(seconds)) } catch { return }
            self?.notice = nil
        }
    }

    func sayViewOnly() {
        guard notice == nil else { return }
        say(String(localized: "电脑还没授予「辅助功能」权限，现在只能看，不能操作"), "hand.raised.slash", for: 6)
    }

    // MARK: Frames

    func requestKeyframe() {
        guard let sess = session else { return }
        Task { try? await sess.screenKeyframe() }
    }

    private func recordVideoFrame(w: Int?, h: Int?, bytes: Int) {
        // Every frame lands here; only a real change is worth a redraw.
        if let w, w > 0, w != videoWidth { videoWidth = w }
        if let h, h > 0, h != videoHeight { videoHeight = h }
        videoFramesReceived += 1
        receivedBytes += bytes
        windowBytes += bytes
    }

    private func recordAudioFrame(bytes: Int) {
        audioFramesReceived += 1
        receivedBytes += bytes
        windowBytes += bytes
    }

    /// Judges the link once a second, frames or not.
    private func tick(generation gen: Int) {
        ticker = Task { [weak self] in
            var last = ProcessInfo.processInfo.systemUptime
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(1)) } catch { return }
                guard let self, gen == self.startGeneration else { return }
                let now = ProcessInfo.processInfo.systemUptime
                let level = self.health.judge(at: now)
                if self.link != level { self.link = level }
                if self.fps != self.health.fps { self.fps = self.health.fps }
                if self.roundTripMs != self.health.roundTripMs { self.roundTripMs = self.health.roundTripMs }
                let kbps = Int((Double(self.windowBytes) * 8 / (max(0.5, now - last) * 1000)).rounded())
                if self.bitrateKbps != kbps { self.bitrateKbps = kbps }
                self.windowBytes = 0
                last = now
                self.inputStalled = self.inputWatch.stalled(at: now)
                self.pipeline.check()
                self.unfreeze(at: now)
                await self.adaptQuality()
            }
        }
    }

    private func adaptQuality() async {
        guard !previewing, state == .streaming, !asking, !away, prefs.quality == .auto,
              hasPicture, !frozen, let model = watching else { return }
        let idle = !showingTools && !focusing && canvas?.interacting != true && !keyboardUp && !inputWatch.pending && modifiers == 0
        guard automatic.update(slow: link == .slow, fps: fps, roundTrip: roundTripMs, idle: idle) else { return }
        saving = automatic.reduced
        if await restream(display: activeDisplayID, wiping: false, model: model) {
            say(saving ? String(localized: "网络较慢，已临时降低画质") : String(localized: "网络已稳定，已恢复画质"), "network")
        }
    }

    private func unfreeze(at now: TimeInterval) {
        guard state == .streaming, !asking, !away else { return }
        let step = freeze.judge(at: now)
        if frozen != freeze.frozen { frozen = freeze.frozen }
        switch step {
        case .fine: break
        case .nudge:
            pipeline.reset(keepingPicture: true)
            requestKeyframe()
        case .rebuild:
            guard let model = watching else { return }
            dropped(ScreenFailure(.offline), model: model)
        }
    }

    // MARK: Input

    var canInput: Bool {
        state == .streaming && hasPicture && permissions.accessibility && !previewing && !asking && !reshaping && !inputStalled && !focusing
    }

    func sendInput(_ req: ScreenInputRequest) {
        guard let sess = session, state == .streaming else { return }
        guard let watching, matches(watching), !previewing, !asking, !focusing, permissions.accessibility, hasPicture, !reshaping else {
            if !permissions.accessibility, req.kind.hasSuffix("Down") { sayViewOnly() }
            return
        }
        let now = ProcessInfo.processInfo.systemUptime
        guard inputWatch.allows(req, at: now) else { return }
        var req = req
        req.inputID = inputWatch.number(req.kind, at: now)
        if modifiers != 0, req.kind.hasPrefix("left") || req.kind.hasPrefix("right") {
            req.modifiers = modifiers
            if req.kind.hasSuffix("Up") { modifiers = 0 }
        }
        sess.postScreenInput(req, orderedNotifications: orderedInput)
    }

    func sendKey(_ code: UInt16) {
        for e in MacKey.press(code, modifiers: modifiers) { sendInput(e) }
        modifiers = 0
    }

    func send(_ action: ScreenKeyLayout.Action) {
        modifiers = 0
        for e in MacKey.press(action.code, modifiers: action.modifiers) { sendInput(e) }
    }

    func send(_ shortcut: MacShortcut) {
        modifiers = 0
        for e in MacKey.press(shortcut.key.code, modifiers: shortcut.key.modifiers) { sendInput(e) }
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

    #if DEBUG
    var demoWindows: [ScreenWindow]?

    /// Shows frames made on the phone, through the same decoder.
    func demo(trackpad: Bool, stalled: Bool, layout: ScreenKeyLayout, _ show: (RemoteDesktopController, Int) -> Void) {
        prefs.trackpad = trackpad
        localCursor = trackpad
        keyLayout = layout
        if stalled {
            inputWatch.reset(enabled: true)
            _ = inputWatch.number("leftUp", at: ProcessInfo.processInfo.systemUptime - 4)
            inputStalled = true
        }
        listenToPipeline()
        show(self, startGeneration)
        if state == .streaming { tick(generation: startGeneration) }
    }

    func demoFail(_ why: ScreenFailure) { fail(why) }
    #endif
}
