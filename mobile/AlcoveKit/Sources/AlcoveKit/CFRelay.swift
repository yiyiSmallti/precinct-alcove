import CryptoKit
import Foundation

/// The fallback when a punch does not get through (Go's cfrelay.go,
/// services/signal/PROTOCOL.md §7): the signaling service relays the
/// alcove-e2ee/1 byte stream over two WebSockets. It sees only ciphertext.
/// The WebSockets go through URLSession like signaling, so through the
/// system's proxy or VPN: no interface pinning here.

/// Why the service ended a relayed connection, in the user's words.
public struct RelayClosed: Error, LocalizedError, Equatable {
    public var code: String

    public var errorDescription: String? {
        switch code {
        case "rate_limited", "too_large": return String(localized: "经 Alcove 中继的连接传得太快，被服务断开了（中继只适合终端这类小流量）")
        case "quota": return String(localized: "经 Alcove 中继的连接已经传了 256 MB，到了单次上限，被服务断开了；重新连接即可")
        case "idle": return String(localized: "经 Alcove 中继的连接 15 分钟没有动静，被服务断开了")
        case "expired": return String(localized: "经 Alcove 中继的连接已经连了 12 小时，到了上限；重新连接即可")
        case "stale": return String(localized: "经 Alcove 中继的连接有一边失联了")
        case "peer_closed": return String(localized: "电脑断开了经 Alcove 中继的连接")
        case "timeout": return String(localized: "电脑没有及时加入 Alcove 中继")
        case "busy": return String(localized: "这台电脑同时经 Alcove 中继的连接已经满了（最多 2 个）")
        case "no_relay": return String(localized: "电脑上的 Alcove 还不支持中继，请把它更新到最新版")
        default: return String(localized: "经 Alcove 中继的连接断了（\(code)）")
        }
    }
}

extension Signal.Keys {
    /// HMAC(authKey, L("relay") ‖ nonce).
    func relayProof(nonce: Data) -> Data {
        Data(HMAC<SHA256>.authenticationCode(for: Signal.label("relay") + nonce, using: SymmetricKey(data: authKey)))
    }
}

extension Signal {
    /// How long a dial lets the punch try alone, once the desktop answered
    /// with its addresses, before it asks for a relay too (PROTOCOL.md §7.2).
    nonisolated(unsafe) public static var relayAfter: TimeInterval = 2.5
    /// The longest a dial goes without asking for a relay, however slow the
    /// signaling and STUN before that answer are.
    nonisolated(unsafe) public static var relayLimit: TimeInterval = 7
    /// Skips the punch, as if it failed (tests of the relay).
    nonisolated(unsafe) public static var punchDisabled = false

    /// "<base>/v1/relay?rid=…&sid=…&token=…".
    static func relayEndpoint(_ base: String, rid: String, sid: String, token: String) -> URL? {
        guard let phone = endpoint(base, rid: rid)?.absoluteString else { return nil }
        return URL(string: phone.replacingOccurrences(of: "/v1/phone?", with: "/v1/relay?") + "&sid=\(sid)&token=\(token)")
    }

    static func isHex(_ s: String, count: Int) -> Bool {
        s.count == count && s.allSatisfy { ("0"..."9").contains($0) || ("a"..."f").contains($0) }
    }
}

/// A joined relay session: binary WebSocket frames both ways make one byte
/// stream. Writes are batched (16 KiB or 15 ms, at most 64 KiB a frame) and
/// kept under the service's rates (PROTOCOL.md §7.3–7.4).
final class RelaySocket: @unchecked Sendable {
    static let batch = 16 << 10
    static let maxFrame = 64 << 10
    static let flushAfter: TimeInterval = 0.015
    static let pingEvery: TimeInterval = 30

    let task: URLSessionWebSocketTask
    private let lock = NSLock()
    private var inbox = Data()
    private var reader: CheckedContinuation<Data, Error>?
    private var pending = Data()
    private var firstAt = Date.distantPast
    private var wake: (() -> Void)?
    private var failure: Error?

    init(_ task: URLSessionWebSocketTask) { self.task = task }

    func start() {
        Task { await self.readLoop() }
        Task { await self.writeLoop() }
    }

    var isClosed: Bool {
        lock.lock(); defer { lock.unlock() }
        return failure != nil
    }

    private func readLoop() async {
        while true {
            let msg: URLSessionWebSocketTask.Message
            do { msg = try await task.receive() } catch { fail(AlcoveError.closed); return }
            switch msg {
            case .data(let d):
                deliver(d)
            case .string(let s):
                // "pong", and messages this version does not know.
                if let o = try? JSONSerialization.jsonObject(with: Data(s.utf8)) as? [String: Any],
                   o["t"] as? String == "error" {
                    fail(RelayClosed(code: o["code"] as? String ?? "error"))
                    return
                }
            @unknown default:
                continue
            }
        }
    }

    private func deliver(_ d: Data) {
        lock.lock()
        if let r = reader {
            reader = nil
            lock.unlock()
            r.resume(returning: d)
        } else {
            inbox.append(d)
            lock.unlock()
        }
    }

    private enum Next {
        case stop, idle, wait(TimeInterval), send(Data)
    }

    /// What the writer does now.
    private func next() -> Next {
        lock.lock(); defer { lock.unlock() }
        if failure != nil { return .stop }
        if pending.isEmpty { return .idle }
        let age = Date().timeIntervalSince(firstAt)
        if pending.count < Self.batch && age < Self.flushAfter { return .wait(Self.flushAfter - age) }
        return .send(Data(pending.prefix(Self.maxFrame)))
    }

    private func sent(_ n: Int) {
        lock.lock(); defer { lock.unlock() }
        pending = Data(pending.dropFirst(n))
        if !pending.isEmpty { firstAt = .distantPast } // the rest goes at once
    }

    private var drained: Bool {
        lock.lock(); defer { lock.unlock() }
        return pending.isEmpty || failure != nil
    }

    /// Ends the session; the first reason is what reads report.
    func fail(_ err: Error) {
        lock.lock()
        if failure == nil { failure = err }
        let r = reader, w = wake
        reader = nil
        wake = nil
        lock.unlock()
        r?.resume(throwing: failure!)
        w?()
        task.cancel(with: .normalClosure, reason: nil)
    }

    func receive() async throws -> Data {
        try await withCheckedThrowingContinuation { (c: CheckedContinuation<Data, Error>) in
            lock.lock()
            if !inbox.isEmpty {
                let d = inbox
                inbox = Data()
                lock.unlock()
                c.resume(returning: d)
            } else if let f = failure {
                lock.unlock()
                c.resume(throwing: f)
            } else {
                reader = c
                lock.unlock()
            }
        }
    }

    func enqueue(_ data: Data) {
        lock.lock()
        if pending.isEmpty { firstAt = Date() }
        pending.append(data)
        let w = wake
        wake = nil
        lock.unlock()
        w?()
    }

    /// Waits until there is something to write, or up to seconds.
    private func waitForData(_ seconds: TimeInterval) async {
        await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
            let once = Once()
            let resume = { once.run { c.resume() } }
            lock.lock()
            if !pending.isEmpty || failure != nil {
                lock.unlock()
                resume()
                return
            }
            wake = resume
            lock.unlock()
            DispatchQueue.global().asyncAfter(deadline: .now() + seconds) { resume() }
        }
    }

    private func writeLoop() async {
        let bytes = TokenBucket(rate: 60 * 1024, burst: 960 * 1024)
        let frames = TokenBucket(rate: 45, burst: 450)
        var lastSent = Date()
        while !isClosed {
            await waitForData(1)
            switch next() {
            case .stop:
                return
            case .idle:
                if Date().timeIntervalSince(lastSent) >= Self.pingEvery {
                    do { try await task.send(.string("ping")) } catch { fail(AlcoveError.closed); return }
                    lastSent = Date()
                }
            case .wait(let t):
                try? await Task.sleep(nanoseconds: UInt64(t * 1e9))
            case .send(let frame):
                await frames.take(1)
                await bytes.take(frame.count)
                do { try await task.send(.data(frame)) } catch { fail(AlcoveError.closed); return }
                lastSent = Date()
                sent(frame.count)
            }
        }
    }

    /// Sends what still waits (briefly), then ends the session.
    func close() {
        Task {
            for _ in 0..<50 {
                if drained { break }
                try? await Task.sleep(nanoseconds: 10_000_000)
            }
            fail(AlcoveError.closed)
        }
    }
}

/// A token bucket for the relay's rates.
final class TokenBucket: @unchecked Sendable {
    let rate: Double, burst: Double
    private var tokens: Double
    private var at = Date()

    init(rate: Double, burst: Double) {
        self.rate = rate
        self.burst = burst
        tokens = burst
    }

    func take(_ n: Int) async {
        let need = Double(n)
        while true {
            let now = Date()
            tokens = min(burst, tokens + now.timeIntervalSince(at) * rate)
            at = now
            if tokens >= need { tokens -= need; return }
            try? await Task.sleep(nanoseconds: UInt64((need - tokens) / rate * 1e9))
        }
    }
}

enum RelayDialer {
    /// Asks the signaling service for a relay session to the desktop whose
    /// key is desktopKey and joins it.
    static func dial(signalURL: String, desktopKey: Data, deviceName: String?) async throws -> NWStream {
        let keys = Signal.Keys(desktopKey: desktopKey)
        guard let url = Signal.endpoint(signalURL, rid: keys.rid) else { throw PunchFailure(.unreachable) }
        let ws = URLSession.shared.webSocketTask(with: url)
        ws.resume()
        defer { ws.cancel(with: .normalClosure, reason: nil) }
        let hello: Signal.Msg
        do { hello = try await Puncher.receive(ws, until: Date().addingTimeInterval(8)) } catch {
            throw PunchFailure(.unreachable)
        }
        guard hello.t == "hello", let nonce = hello.nonce, nonce.count == 32 else { throw PunchFailure(.unreachable) }
        let req = "{\"t\":\"relay\",\"proof\":\"\(keys.relayProof(nonce: nonce).base64EncodedString())\"}"
        do { try await ws.send(.string(req)) } catch { throw PunchFailure(.unreachable) }
        let reply: [String: Any]
        do { reply = try await receiveObject(ws, until: Date().addingTimeInterval(15.5)) } catch {
            throw PunchFailure(.unreachable)
        }
        switch reply["t"] as? String {
        case "relay":
            break
        case "error":
            let code = reply["code"] as? String ?? ""
            if code == "unavailable" || code == "timeout" { throw PunchFailure(.offline, deviceName: deviceName) }
            throw RelayClosed(code: code)
        default:
            throw PunchFailure(.unreachable)
        }
        guard let sid = reply["sid"] as? String, let token = reply["token"] as? String,
              Signal.isHex(sid, count: 32), Signal.isHex(token, count: 64),
              let joinURL = Signal.relayEndpoint(signalURL, rid: keys.rid, sid: sid, token: token) else {
            throw PunchFailure(.unreachable)
        }
        return try await join(joinURL)
    }

    /// Joins a session and waits for {"t":"ready"}.
    static func join(_ url: URL) async throws -> NWStream {
        let task = URLSession.shared.webSocketTask(with: url)
        task.maximumMessageSize = 1 << 20
        task.resume()
        do {
            while true {
                let o = try await receiveObject(task, until: Date().addingTimeInterval(15.5))
                switch o["t"] as? String {
                case "ready":
                    let s = RelaySocket(task)
                    s.start()
                    return NWStream(relay: s)
                case "error":
                    throw RelayClosed(code: o["code"] as? String ?? "error")
                default:
                    continue
                }
            }
        } catch let e as RelayClosed {
            task.cancel(with: .normalClosure, reason: nil)
            throw e
        } catch {
            task.cancel(with: .normalClosure, reason: nil)
            throw RelayClosed(code: "timeout")
        }
    }

    /// The next JSON object in a text frame, before the deadline.
    static func receiveObject(_ ws: URLSessionWebSocketTask, until deadline: Date) async throws -> [String: Any] {
        while true {
            let left = deadline.timeIntervalSinceNow
            guard left > 0 else { throw AlcoveError.timeout(String(localized: "协调服务")) }
            let msg = try await withTimeout(left, onTimeout: {
                ws.cancel(with: .goingAway, reason: nil)
            }) {
                try await withTaskCancellationHandler {
                    try await ws.receive()
                } onCancel: {
                    ws.cancel(with: .goingAway, reason: nil)
                }
            }
            if case .string(let s) = msg,
               let o = try? JSONSerialization.jsonObject(with: Data(s.utf8)) as? [String: Any], o["t"] is String {
                return o
            }
        }
    }
}

/// Through the signaling service: a punch first; Signal.relayAfter after the
/// desktop's answer (Signal.relayLimit after the start at the latest), or as
/// soon as the punch fails, a relay session in parallel. The first
/// connection wins; one that comes up later is closed.
enum Outside {
    private enum Outcome: Sendable {
        case ok(TransportKind, NWStream)
        case punchFailed(Error)
        case relayFailed(Error)
        case answered
        case timer
    }

    static func dial(signalURL: String, desktopKey: Data, deviceName: String?) async throws -> (TransportKind, NWStream) {
        let (events, sink) = AsyncStream.makeStream(of: Outcome.self)
        @Sendable func deliver(_ o: Outcome) {
            if case .terminated = sink.yield(o), case .ok(_, let s) = o { s.close() }
        }
        @Sendable func timer(_ after: TimeInterval) -> Task<Void, Never> {
            Task {
                try? await Task.sleep(nanoseconds: UInt64(after * 1e9))
                if !Task.isCancelled { deliver(.timer) }
            }
        }
        var tasks = [timer(Signal.relayLimit)]
        tasks.append(Task {
            do {
                if Signal.punchDisabled { throw PunchFailure(.symmetric) }
                let (addr, s) = try await Puncher.dial(signalURL: signalURL, desktopKey: desktopKey, deviceName: deviceName,
                                                        onAnswer: { deliver(.answered) })
                deliver(.ok(.punched(addr), s))
            } catch { deliver(.punchFailed(error)) }
        })
        defer { for t in tasks { t.cancel() } }
        var relayStarted = false, left = 1
        var punchErr: Error?, relayErr: Error?
        func startRelay() {
            guard !relayStarted else { return }
            relayStarted = true
            left += 1
            tasks.append(Task {
                do {
                    let s = try await RelayDialer.dial(signalURL: signalURL, desktopKey: desktopKey, deviceName: deviceName)
                    deliver(.ok(.alcoveRelay(signalURL), s))
                } catch { deliver(.relayFailed(error)) }
            })
        }
        var it = events.makeAsyncIterator()
        while left > 0, let o = await it.next() {
            switch o {
            case .ok(let kind, let s):
                sink.finish()
                while let rest = await it.next() { if case .ok(_, let s2) = rest { s2.close() } }
                return (kind, s)
            case .answered:
                tasks.append(timer(Signal.relayAfter))
            case .timer:
                startRelay()
            case .punchFailed(let e):
                left -= 1
                punchErr = e
                // An offline desktop or an unreachable service: a relay
                // would meet the same.
                if let f = e as? PunchFailure, f.kind == .offline || f.kind == .unreachable { continue }
                startRelay()
            case .relayFailed(let e):
                left -= 1
                relayErr = e
            }
        }
        sink.finish()
        if let r = relayErr as? RelayClosed { throw r }
        throw punchErr ?? relayErr ?? PunchFailure(.noAnswer)
    }
}
