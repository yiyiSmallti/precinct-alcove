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
    var bitrateKbps = 0
    var videoFramesReceived = 0
    var audioFramesReceived = 0
    var receivedBytes = 0
    var decoderStatus = String(localized: "等待关键帧")
    var permissions = ScreenPermissions(screenRecording: true, accessibility: true)
    var clipboard = false
    var canWindow = false
    var canFit = false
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
    @ObservationIgnored private var asking = false
    @ObservationIgnored private var asleep = false
    @ObservationIgnored private var askedToFit = false
    @ObservationIgnored private var asks = 0
    /// The phone's room for the picture.
    @ObservationIgnored private var room = CGSize.zero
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
    func start(model: AppModel) async {
        if computer != model.active?.deviceID {
            computer = nil // Loading is not a change to save.
            prefs = model.active.map { ScreenPreferences.load($0.deviceID) } ?? ScreenPreferences()
            computer = model.active?.deviceID
        }
        pipeline.setMuted(prefs.muted)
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
        startGeneration += 1
        let sess = session
        if let sess, !ownsSession, notifToken != nil {
            Task { try? await sess.screenStop() }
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
        detach()
        pipeline.reset(keepingPicture: hasPicture)
        pipeline.activateAudio()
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
            session = base
            ownsSession = owned
            transportLabel = base.canStreamScreen ? NSLocalizedString(base.transport.label, comment: "") : ""
            fps = 0
            roundTripMs = nil
            link = .good
            health = ScreenLinkHealth()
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

            let list = try await base.screenList(allowFastRelay: allowFastRelay)
            guard gen == startGeneration else { return }
            displays = list.displays
            permissions = list.permissions
            listed = list.permissions
            clipboard = list.clipboard == true
            canWindow = list.windows == true
            canFit = list.phoneDisplay == true
            if !list.supported {
                throw list.reason.map { ScreenFailure(host: $0) } ?? ScreenFailure(.unsupported)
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
                if allowFastRelay, let offer = list.screenRelay {
                    candidate = try? await Connector.openScreenRelay(offer, from: base, local: identity)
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

            asking = true
            let started = try await sess.screenStart(request(display: targetDisplay))
            guard gen == startGeneration, session === sess else { return }
            asking = false
            orderedInput = started.orderedInput == true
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
        activeDisplayID = started.displayId
        videoWidth = max(1, started.width)
        videoHeight = max(1, started.height)
        permissions = started.permissions
        if let c = started.clipboard { clipboard = c }
        if let s = started.source { show(s, note: started.note) }
    }

    private func request(display: UInt32?) -> ScreenStartRequest {
        var req = ScreenStartRequest.interactive(displayID: display, quality: prefs.quality)
        if canWindow { req.windowId = windowID }
        if prefs.fit, windowID != nil ? canWindow : canFit { req.fit(room) }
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
                    let asleep = p.asleep == true
                    if asleep, !self.asleep { self.say(String(localized: "电脑的屏幕休眠了，轻点画面唤醒它"), "moon.zzz", for: 6) }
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
        firstFrame = Task { [weak self, weak model] in
            do { try await Task.sleep(for: .milliseconds(500)) } catch { return }
            guard let self, gen == self.startGeneration, self.videoFramesReceived == 0 else { return }
            self.requestKeyframe()
            guard restarts else { return }
            do { try await Task.sleep(for: .milliseconds(4500)) } catch { return }
            guard let model, gen == self.startGeneration, self.videoFramesReceived == 0,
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
        guard id != activeDisplayID || windowID != nil else { return }
        windowID = nil
        if await restream(display: id, wiping: true, model: model) {
            prefs.displayID = displays.first { $0.id == id }?.main == true ? nil : id
        }
    }

    func setQuality(_ quality: ScreenQuality, model: AppModel) async {
        guard quality != prefs.quality else { return }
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
        guard on != prefs.fit else { return }
        prefs.fit = on
        await restream(display: activeDisplayID, wiping: false, model: model)
    }

    /// Asked for when the list opens, so it is never an old one. nil: the
    /// reason was said.
    func listWindows() async -> [ScreenWindow]? {
        guard let sess = session, state == .streaming else { return nil }
        do {
            return try await sess.screenWindows()
        } catch {
            say(String(localized: "没有拿到电脑上的窗口：\(error.localizedDescription)"), "exclamationmark.triangle")
            return nil
        }
    }

    /// Without the keyboard. A phone turned the other way needs another
    /// shape; one that is still turning can wait.
    func room(_ size: CGSize, model: AppModel) {
        let turned = room != .zero && abs(size.width - room.width) > 1
        guard turned || !keyboardUp else { return }
        room = size
        guard turned, prefs.fit, state == .streaming else { return }
        turning?.cancel()
        turning = Task { [weak self, weak model] in
            do { try await Task.sleep(for: .milliseconds(600)) } catch { return }
            guard let self, let model, self.prefs.fit, self.state == .streaming else { return }
            // Not cancelled by another turn from here on.
            self.turning = nil
            await self.restream(display: self.activeDisplayID, wiping: false, model: model)
        }
    }

    /// Asks for the picture anew over the same connection.
    @discardableResult
    private func restream(display: UInt32, wiping: Bool, model: AppModel) async -> Bool {
        guard let sess = session, state == .streaming else { return false }
        canvas?.letGo()
        pipeline.reset(keepingPicture: !wiping)
        asks += 1
        let mine = asks
        asking = true
        reshaping = prefs.fit
        freeze = ScreenFreezeWatch()
        frozen = false
        do {
            let started = try await sess.screenStart(request(display: display == 0 ? nil : display))
            guard session === sess, mine == asks else { return false }
            asking = false
            reshaping = false
            take(started)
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
        if !hasPicture { hasPicture = true }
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
                self.pipeline.check()
                self.unfreeze(at: now)
            }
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

    func sendInput(_ req: ScreenInputRequest) {
        guard let sess = session, state == .streaming else { return }
        if !permissions.accessibility, req.kind.hasSuffix("Down") { sayViewOnly() }
        var req = req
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
    /// Shows frames made on the phone, through the same decoder.
    func demo(_ show: (RemoteDesktopController, Int) -> Void) {
        listenToPipeline()
        show(self, startGeneration)
        if state == .streaming { tick(generation: startGeneration) }
    }

    func demoFail(_ why: ScreenFailure) { fail(why) }
    #endif
}
