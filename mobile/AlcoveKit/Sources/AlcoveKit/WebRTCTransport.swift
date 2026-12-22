import Foundation
import libdatachannel

/// Thread-safe registry mapping libdatachannel C handles (pc/dc IDs) back to
/// live Swift `WebRTCSocket` instances so C callbacks never touch dangling
/// pointers during async teardown.
private final class WebRTCRegistry: @unchecked Sendable {
    static let shared = WebRTCRegistry()
    private let lock = NSLock()
    private var pcs: [Int32: WeakRef] = [:]
    private var dcs: [Int32: WeakRef] = [:]

    private struct WeakRef {
        weak var value: WebRTCSocket?
    }

    func registerPC(_ id: Int32, _ sock: WebRTCSocket) {
        lock.lock(); pcs[id] = WeakRef(value: sock); lock.unlock()
    }

    func unregisterPC(_ id: Int32) {
        lock.lock(); pcs.removeValue(forKey: id); lock.unlock()
    }

    func lookupPC(_ id: Int32) -> WebRTCSocket? {
        lock.lock(); defer { lock.unlock() }
        return pcs[id]?.value
    }

    func registerDC(_ id: Int32, _ sock: WebRTCSocket) {
        lock.lock(); dcs[id] = WeakRef(value: sock); lock.unlock()
    }

    func unregisterDC(_ id: Int32) {
        lock.lock(); dcs.removeValue(forKey: id); lock.unlock()
    }

    func lookupDC(_ id: Int32) -> WebRTCSocket? {
        lock.lock(); defer { lock.unlock() }
        return dcs[id]?.value
    }
}

private let webrtcCleanupQueue = DispatchQueue(label: "alcove.webrtc.cleanup")
private let webrtcSendChunkSize = 16 * 1024

/// One WebRTC PeerConnection + ordered reliable "alcove" DataChannel adapted
/// as a byte stream for `NWStream` / `alcove-e2ee/1`.
public final class WebRTCSocket: @unchecked Sendable {
    private let lock = NSLock()
    private var pc: Int32 = -1
    private var dc: Int32 = -1
    private var closed = false
    private var gathered = false
    private let candidates = AsyncStream<String>.makeStream(bufferingPolicy: .bufferingOldest(16))
    private var opened = false
    private var failure: Error?

    private var gatherWaiter: CheckedContinuation<Void, Error>?
    private var openWaiter: CheckedContinuation<Void, Error>?
    private var incoming: [Data] = []
    private var readWaiter: CheckedContinuation<Data, Error>?

    init() {}

    deinit {
        close()
    }

    public var isClosed: Bool {
        lock.lock(); defer { lock.unlock() }
        return closed
    }

    /// Creates a PeerConnection with free STUN servers, opens the "alcove"
    /// DataChannel, gathering in parallel with signaling when supported.
    public static func startOffer(
        stunServer: String = "stun.cloudflare.com:3478",
        gatherTimeout: TimeInterval = 3.5,
        bindAddress: String? = nil,
        trickle: Bool = false,
        extraSTUN: String? = nil
    ) async throws -> (WebRTCSocket, String) {
        let sock = WebRTCSocket()
        try sock.createOfferPC(stunServer: stunServer, bindAddress: bindAddress, extraSTUN: extraSTUN)
        do {
            if trickle {
                // The C library produces the description asynchronously. Do
                // not wait for STUN or duplicate candidates in the offer.
                for _ in 0..<100 {
                    if let sdp = try? sock.localDescriptionSDP(), sdp.contains("m=application") {
                        let lines = sdp.components(separatedBy: "\r\n").filter {
                            !$0.hasPrefix("a=candidate:") && !$0.hasPrefix("a=end-of-candidates")
                        }
                        return (sock, lines.joined(separator: "\r\n"))
                    }
                    try await Task.sleep(for: .milliseconds(5))
                }
                throw PunchFailure(.noAnswer)
            }
            try await sock.waitGathering(timeout: gatherTimeout)
            let sdp = try sock.localDescriptionSDP()
            return (sock, sdp)
        } catch {
            sock.close()
            throw error
        }
    }

    private func createOfferPC(stunServer: String, bindAddress: String?, extraSTUN: String?) throws {
        var urls: [String] = []
        if let extraSTUN, BirthdayPunch.isPublicIPv4(extraSTUN) {
            urls = ["stun:\(extraSTUN):29445", "stun:\(extraSTUN):3478"]
        }
        let trimmed = stunServer.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty {
            urls.append(trimmed.hasPrefix("stun:") ? trimmed : "stun:\(trimmed)")
        }

        let cStrings = urls.map { strdup($0) }
        let bindCString = bindAddress.map { strdup($0) }
        defer {
            cStrings.forEach { free($0) }
            if let bindCString { free(bindCString) }
        }

        var cfg = rtcConfiguration()
        cfg.iceTransportPolicy = RTC_TRANSPORT_POLICY_ALL
        cfg.enableIceTcp = false
        cfg.enableIceUdpMux = false
        cfg.disableAutoNegotiation = false
        cfg.maxMessageSize = 65536

        let pcID: Int32 = cStrings.withUnsafeBufferPointer { buf in
            var ptrs: [UnsafePointer<CChar>?] = buf.map { UnsafePointer($0) }
            return ptrs.withUnsafeMutableBufferPointer { pbuf in
                cfg.iceServers = pbuf.baseAddress
                cfg.iceServersCount = Int32(urls.count)
                if let bindCString { cfg.bindAddress = UnsafePointer(bindCString) }
                return rtcCreatePeerConnection(&cfg)
            }
        }
        guard pcID >= 0 else {
            throw AlcoveError.refused(String(localized: "无法创建 WebRTC 连接"))
        }

        lock.lock()
        self.pc = pcID
        lock.unlock()
        WebRTCRegistry.shared.registerPC(pcID, self)

        rtcSetLocalCandidateCallback(pcID) { id, value, _, _ in
            guard let value, let s = WebRTCRegistry.shared.lookupPC(id) else { return }
            s.candidates.continuation.yield(String(cString: value))
        }
        rtcSetGatheringStateChangeCallback(pcID) { pcID, state, _ in
            guard let s = WebRTCRegistry.shared.lookupPC(pcID) else { return }
            if state == RTC_GATHERING_COMPLETE {
                s.candidates.continuation.yield("")
                s.candidates.continuation.finish()
                s.handleGatherComplete()
            }
        }

        rtcSetStateChangeCallback(pcID) { pcID, state, _ in
            guard let s = WebRTCRegistry.shared.lookupPC(pcID) else { return }
            if state == RTC_FAILED || state == RTC_CLOSED || state == RTC_DISCONNECTED {
                s.fail(AlcoveError.closed)
            }
        }

        let dcID = rtcCreateDataChannel(pcID, "alcove")
        guard dcID >= 0 else {
            close()
            throw AlcoveError.refused(String(localized: "无法创建 WebRTC 数据通道"))
        }

        lock.lock()
        self.dc = dcID
        lock.unlock()
        WebRTCRegistry.shared.registerDC(dcID, self)

        rtcSetOpenCallback(dcID) { dcID, _ in
            guard let s = WebRTCRegistry.shared.lookupDC(dcID) else { return }
            s.handleOpen()
        }
        rtcSetClosedCallback(dcID) { dcID, _ in
            guard let s = WebRTCRegistry.shared.lookupDC(dcID) else { return }
            s.fail(AlcoveError.closed)
        }
        rtcSetErrorCallback(dcID) { dcID, errPtr, _ in
            guard let s = WebRTCRegistry.shared.lookupDC(dcID) else { return }
            let msg = errPtr.map { String(cString: $0) } ?? String(localized: "WebRTC 错误")
            s.fail(AlcoveError.refused(msg))
        }
        rtcSetMessageCallback(dcID) { dcID, dataPtr, size, _ in
            guard let s = WebRTCRegistry.shared.lookupDC(dcID), let dataPtr, size > 0 else { return }
            let data = Data(bytes: dataPtr, count: Int(size))
            s.handleMessage(data)
        }
    }

    private func waitGathering(timeout: TimeInterval) async throws {
        let already: Bool = {
            lock.lock(); defer { lock.unlock() }
            return gathered || closed
        }()
        if already { return }

        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                lock.lock()
                if gathered {
                    lock.unlock()
                    cont.resume()
                    return
                }
                if closed {
                    let err = failure ?? AlcoveError.closed
                    lock.unlock()
                    cont.resume(throwing: err)
                    return
                }
                gatherWaiter = cont
                lock.unlock()

                webrtcCleanupQueue.asyncAfter(deadline: .now() + timeout) { [weak self] in
                    self?.handleGatherComplete()
                }
            }
        } onCancel: {
            self.close()
        }
    }

    private func localDescriptionSDP() throws -> String {
        lock.lock()
        let pcID = pc
        let isClosed = closed
        lock.unlock()
        guard !isClosed, pcID >= 0 else { throw AlcoveError.closed }

        var buf = [CChar](repeating: 0, count: 16 * 1024)
        let n = rtcGetLocalDescription(pcID, &buf, Int32(buf.count))
        guard n > 0 else {
            throw AlcoveError.refused(String(localized: "无法获取本地 WebRTC SDP"))
        }
        return String(cString: buf)
    }

    /// Applies the desktop's answer SDP and waits for the DataChannel to open.
    public func completeWithAnswer(_ answerSDP: String, timeout: TimeInterval = 12) async throws -> NWStream {
        try applyAnswer(answerSDP)
        return try await waitForOpen(timeout: timeout)
    }

    func applyAnswer(_ answerSDP: String) throws {
        let (pcID, isClosed) = lock.withLock { (pc, closed) }
        guard !isClosed, pcID >= 0 else { throw AlcoveError.closed }

        let rc = rtcSetRemoteDescription(pcID, answerSDP, "answer")
        guard rc == RTC_ERR_SUCCESS else {
            close()
            throw AlcoveError.protocolError(String(localized: "无法应用对端 WebRTC SDP"))
        }
    }

    func waitForOpen(timeout: TimeInterval) async throws -> NWStream {
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                lock.lock()
                if opened {
                    lock.unlock()
                    cont.resume()
                    return
                }
                if closed {
                    let err = failure ?? AlcoveError.closed
                    lock.unlock()
                    cont.resume(throwing: err)
                    return
                }
                openWaiter = cont
                lock.unlock()

                webrtcCleanupQueue.asyncAfter(deadline: .now() + timeout) { [weak self] in
                    self?.expireOpen()
                }
            }
        } onCancel: {
            self.close()
        }
        return NWStream(webrtc: self)
    }

    // MARK: ByteStream I/O

    func receive() async throws -> Data {
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Data, Error>) in
                lock.lock()
                if !incoming.isEmpty {
                    let chunk = incoming.removeFirst()
                    lock.unlock()
                    cont.resume(returning: chunk)
                    return
                }
                if closed {
                    let err = failure ?? AlcoveError.closed
                    lock.unlock()
                    cont.resume(throwing: err)
                    return
                }
                readWaiter = cont
                lock.unlock()
            }
        } onCancel: {
            self.close()
        }
    }

    func send(_ data: Data) throws {
        lock.lock()
        let dcID = dc
        let isClosed = closed
        lock.unlock()
        guard !isClosed, dcID >= 0 else { throw AlcoveError.closed }

        var offset = data.startIndex
        while offset < data.endIndex {
            let end = min(offset + webrtcSendChunkSize, data.endIndex)
            let chunk = data[offset..<end]
            let rc: Int32 = chunk.withUnsafeBytes { raw in
                guard let base = raw.baseAddress?.assumingMemoryBound(to: CChar.self) else { return Int32(RTC_ERR_SUCCESS) }
                return rtcSendMessage(dcID, base, Int32(raw.count))
            }
            if rc < 0 {
                fail(AlcoveError.closed)
                throw AlcoveError.closed
            }
            offset = end
        }
    }

    func enqueue(_ data: Data) {
        do {
            try send(data)
        } catch {
            close()
        }
    }

    public func close() {
        fail(AlcoveError.closed)
    }

    // MARK: Callback handlers

    private func handleGatherComplete() {
        lock.lock()
        gathered = true
        let w = gatherWaiter
        gatherWaiter = nil
        lock.unlock()
        w?.resume()
    }

    func handleOpen() {
        lock.lock()
        if closed { lock.unlock(); return }
        opened = true
        let w = openWaiter
        openWaiter = nil
        lock.unlock()
        w?.resume()
    }

    private func handleMessage(_ data: Data) {
        lock.lock()
        if closed {
            lock.unlock()
            return
        }
        if let w = readWaiter {
            readWaiter = nil
            lock.unlock()
            w.resume(returning: data)
            return
        }
        incoming.append(data)
        lock.unlock()
    }

    func expireOpen() {
        fail(AlcoveError.timeout(String(localized: "WebRTC 连接")), onlyIfOpening: true)
    }

    private func fail(_ err: Error, onlyIfOpening: Bool = false) {
        lock.lock()
        // Atomically arbitrate a late timer against the data-channel callback.
        if closed || (onlyIfOpening && opened) {
            lock.unlock()
            return
        }
        closed = true
        failure = err
        let pcID = pc
        let dcID = dc
        pc = -1
        dc = -1
        let gw = gatherWaiter; gatherWaiter = nil
        let ow = openWaiter; openWaiter = nil
        let rw = readWaiter; readWaiter = nil
        incoming.removeAll()
        lock.unlock()

        if dcID >= 0 { WebRTCRegistry.shared.unregisterDC(dcID) }
        if pcID >= 0 { WebRTCRegistry.shared.unregisterPC(pcID) }

        candidates.continuation.finish()
        gw?.resume(throwing: err)
        ow?.resume(throwing: err)
        rw?.resume(throwing: err)

        // Delete libdatachannel handles off the C callback thread to prevent deadlocks.
        if dcID >= 0 || pcID >= 0 {
            webrtcCleanupQueue.async {
                if dcID >= 0 {
                    _ = rtcClose(dcID)
                    _ = rtcDeleteDataChannel(dcID)
                }
                if pcID >= 0 {
                    _ = rtcClosePeerConnection(pcID)
                    _ = rtcDeletePeerConnection(pcID)
                }
            }
        }
    }
}

extension WebRTCSocket {
    // Only one m=application section is negotiated. Keep the exchange
    // bounded, encrypted and independent of the lifetime of the open channel.
    func exchangeCandidates(_ ws: URLSessionWebSocketTask, keys: Signal.Keys, sid: Data,
                            deadline: Date) -> [Task<Void, Never>] {
        let send = Task { [candidates] in
            var seen = Set<String>()
            for await candidate in candidates.stream {
                guard !Task.isCancelled, Date() < deadline, seen.count < 16 else { return }
                guard candidate.utf8.count <= 1024, seen.insert(candidate).inserted else { continue }
                do {
                    let list = Signal.CandidateList(v: 1, ts: Int64(Date().timeIntervalSince1970), addrs: [], sdp: candidate)
                    let blob = try keys.seal("ice-up", sid: sid, list: list)
                    let msg = Signal.Msg(t: "ice", sid: sid, sealed: blob)
                    try await ws.send(.string(String(decoding: try JSONEncoder().encode(msg), as: UTF8.self)))
                } catch { return }
            }
        }
        let read = Task { [weak self] in
            var seen = Set<String>()
            while !Task.isCancelled, seen.count < 16 {
                guard let msg = try? await Puncher.receive(ws, until: deadline), msg.t == "ice", msg.sid == sid,
                      let blob = msg.sealed, blob.count <= 2048,
                      let list = try? keys.open("ice-down", sid: sid, sealed: blob),
                      let value = list.sdp, !value.isEmpty, value.utf8.count <= 1024,
                      !value.contains("\0"), !value.contains("\r"), !value.contains("\n") else { return }
                guard seen.insert(value).inserted else { continue }
                guard let self, let id = self.lock.withLock({ self.closed ? nil : self.pc }) else { return }
                _ = rtcAddRemoteCandidate(id, value, "0")
            }
        }
        return [send, read]
    }
}
