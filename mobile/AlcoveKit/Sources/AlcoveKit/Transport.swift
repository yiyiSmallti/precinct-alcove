import Foundation
import Network

/// Errors of the mobile client, worded for the screen.
public enum AlcoveError: LocalizedError, Equatable {
    case closed
    case timeout(String)
    case refused(String)
    case protocolError(String)
    case rejected(String)
    case rpc(code: Int, message: String)
    case invalidInvite(String)
    case notConnected

    public var errorDescription: String? {
        switch self {
        case .closed: return String(localized: "连接已断开")
        case .timeout(let what): return String(localized: "\(what)超时")
        case .refused(let why): return why
        case .protocolError(let why): return String(localized: "协议错误：\(why)")
        case .rejected(let why): return String(localized: "对方拒绝了连接：\(why)")
        case .rpc(let code, let message):
            switch code {
            case -32040: return String(localized: "这台电脑关闭了远程控制")
            case -32041: return String(localized: "这台手机只有只读权限")
            default: return Self.describe(message)
            }
        case .invalidInvite(let why): return why
        case .notConnected: return String(localized: "尚未连接到电脑")
        }
    }
}

extension AlcoveError {
    /// The desktop's errors the phone can meet in its own words; others as
    /// the desktop wrote them.
    static func describe(_ message: String) -> String {
        let known: [(String, String)] = [
            ("folder is already a workspace", String(localized: "这个文件夹已经是项目了")),
            ("inside Alcove's data directory", String(localized: "不能用 Alcove 数据目录所在的文件夹")),
            ("workspace folder is not a directory", String(localized: "这个文件夹不存在了")),
            ("folder already exists", String(localized: "这里已经有同名的文件夹")),
            ("not a folder name", String(localized: "文件夹名称不能用")),
            ("context size not offered", String(localized: "这个模型没有这个上下文大小")),
            ("no model", String(localized: "电脑上已经没有这个模型")),
            ("no such workspace", String(localized: "电脑上已经没有这个项目")),
            ("permission denied", String(localized: "电脑上的 Alcove 没有权限读这个文件夹")),
            ("operation not permitted", String(localized: "电脑上的 Alcove 没有权限读这个文件夹")),
            ("no such file or directory", String(localized: "电脑上没有这个文件夹")),
            ("unknown remote method \"remote.screen.", String(localized: "电脑上的 Alcove 版本过旧，不支持远程桌面，请更新电脑端")),
        ]
        for (needle, words) in known where message.localizedCaseInsensitiveContains(needle) {
            return words
        }
        return message
    }
}

/// Splits "host:port" (IPv6 in brackets) the way Go's net.SplitHostPort does.
func splitHostPort(_ addr: String) -> (String, UInt16)? {
    var a = addr.trimmingCharacters(in: .whitespacesAndNewlines)
    if a.hasPrefix("tcp://") { a.removeFirst(6) }
    let host: Substring
    let portPart: Substring
    if a.hasPrefix("[") {
        guard let close = a.firstIndex(of: "]") else { return nil }
        host = a[a.index(after: a.startIndex)..<close]
        let rest = a[a.index(after: close)...]
        guard rest.hasPrefix(":") else { return nil }
        portPart = rest.dropFirst()
    } else {
        guard let colon = a.lastIndex(of: ":") else { return nil }
        host = a[..<colon]
        portPart = a[a.index(after: colon)...]
    }
    guard !host.isEmpty, let port = UInt16(portPart), port > 0 else { return nil }
    return (String(host), port)
}

/// One byte stream over a Network.framework connection: a TCP connection,
/// or the stream of a punched QUIC connection (Punch.swift). Reads come from
/// a single consumer (StreamReader); sends keep the order they were enqueued
/// in.
public final class NWStream: @unchecked Sendable {
    private let conn: NWConnection!
    /// Set instead of conn for a session relayed by the signaling service
    /// (CFRelay.swift).
    private let relay: RelaySocket?
    /// Set instead of conn for a session established over a WebRTC DataChannel
    /// (WebRTCTransport.swift).
    private let webrtc: WebRTCSocket?
    private let queue = DispatchQueue(label: "alcove.stream")
    private let lock = NSLock()
    private var isClosed = false

    private init(conn: NWConnection) {
        self.conn = conn
        relay = nil
        webrtc = nil
    }

    init(relay: RelaySocket) {
        conn = nil
        self.relay = relay
        webrtc = nil
    }

    init(webrtc: WebRTCSocket) {
        conn = nil
        relay = nil
        self.webrtc = webrtc
    }

    /// Opens a TCP connection to addr ("host:port"), failing after timeout.
    public static func connect(_ addr: String, timeout: TimeInterval) async throws -> NWStream {
        guard let (host, port) = splitHostPort(addr), let nwPort = NWEndpoint.Port(rawValue: port) else {
            throw AlcoveError.refused(String(localized: "地址无效：\(addr)"))
        }
        let tcp = NWProtocolTCP.Options()
        tcp.noDelay = true
        tcp.connectionTimeout = max(1, Int(timeout.rounded(.up)))
        tcp.enableKeepalive = true
        tcp.keepaliveIdle = 15
        tcp.keepaliveInterval = 5
        tcp.keepaliveCount = 3
        let params = NWParameters(tls: nil, tcp: tcp)
        let conn = NWConnection(host: NWEndpoint.Host(host), port: nwPort, using: params)
        return try await start(conn, name: addr, timeout: timeout)
    }

    /// Starts conn and waits until it is ready, failing after timeout. A
    /// task cancelled meanwhile cancels the connection. With failOnWaiting
    /// false (QUIC hole punching), transient .waiting states (such as ICMP
    /// port unreachable before the peer's probe opens its NAT) are waited
    /// through until ready or timeout instead of cancelling immediately.
    static func start(_ conn: NWConnection, name addr: String, timeout: TimeInterval, failOnWaiting: Bool = true) async throws -> NWStream {
        let stream = NWStream(conn: conn)
        let once = Once()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                conn.stateUpdateHandler = { state in
                    switch state {
                    case .ready:
                        once.run { cont.resume() }
                    case .failed(let err):
                        once.run { cont.resume(throwing: AlcoveError.refused(String(localized: "无法连接 \(addr)：\(err.localizedDescription)"))) }
                        conn.cancel()
                    case .waiting(let err):
                        guard failOnWaiting else { break }
                        // Refused or unreachable: a direct address that does not
                        // answer now is skipped rather than retried.
                        once.run { cont.resume(throwing: AlcoveError.refused(String(localized: "无法连接 \(addr)：\(err.localizedDescription)"))) }
                        conn.cancel()
                    case .cancelled:
                        once.run { cont.resume(throwing: AlcoveError.closed) }
                    default:
                        break
                    }
                }
                conn.start(queue: stream.queue)
                stream.queue.asyncAfter(deadline: .now() + timeout) {
                    once.run {
                        cont.resume(throwing: AlcoveError.timeout(String(localized: "连接 \(addr) ")))
                        conn.cancel()
                    }
                }
            }
        } onCancel: {
            conn.cancel()
        }
        conn.stateUpdateHandler = { [weak stream] state in
            switch state {
            case .failed, .cancelled: stream?.markClosed()
            default: break
            }
        }
        // When the underlying interface disappears (e.g. Wi-Fi turned off
        // while a LAN TCP or punched QUIC connection is open), iOS marks
        // viability false long before .failed arrives; close immediately so
        // callers reconnect on the new network instead of hanging.
        conn.viabilityUpdateHandler = { [weak stream] isViable in
            if !isViable { stream?.close() }
        }
        return stream
    }

    private func markClosed() {
        lock.lock(); isClosed = true; lock.unlock()
    }

    public var closed: Bool {
        if let relay { return relay.isClosed }
        if let webrtc { return webrtc.isClosed }
        lock.lock(); defer { lock.unlock() }
        return isClosed
    }

    /// Receives up to max bytes (a relay may hand more); throws
    /// AlcoveError.closed at the end.
    func receive(max: Int) async throws -> Data {
        if let relay { return try await relay.receive() }
        if let webrtc { return try await webrtc.receive() }
        return try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Data, Error>) in
            conn.receive(minimumIncompleteLength: 1, maximumLength: max) { data, _, isComplete, error in
                if let data, !data.isEmpty {
                    cont.resume(returning: data)
                } else if let error {
                    cont.resume(throwing: error)
                } else {
                    _ = isComplete
                    cont.resume(throwing: AlcoveError.closed)
                }
            }
        }
    }

    /// Enqueues data; sends go out in the order they were enqueued. A failed
    /// send closes the connection.
    func enqueue(_ data: Data) {
        if let relay { relay.enqueue(data); return }
        if let webrtc { webrtc.enqueue(data); return }
        conn.send(content: data, completion: .contentProcessed { [weak self] err in
            if err != nil { self?.close() }
        })
    }

    /// Sends data and waits until the stack took it.
    func write(_ data: Data) async throws {
        if let relay {
            if relay.isClosed { throw AlcoveError.closed }
            relay.enqueue(data)
            return
        }
        if let webrtc {
            try webrtc.send(data)
            return
        }
        try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
            conn.send(content: data, completion: .contentProcessed { err in
                if let err { cont.resume(throwing: err) } else { cont.resume() }
            })
        }
    }

    public func close() {
        markClosed()
        if let relay { relay.close(); return }
        if let webrtc { webrtc.close(); return }
        conn.cancel()
    }
}

/// Runs a closure at most once (continuations resume exactly once).
final class Once: @unchecked Sendable {
    private let lock = NSLock()
    private var done = false
    func run(_ f: () -> Void) {
        lock.lock()
        if done { lock.unlock(); return }
        done = true
        lock.unlock()
        f()
    }
}

/// Buffered reads over a NWStream: exact byte counts for frames, lines for
/// the relay's control messages. One reader per stream.
final class StreamReader: @unchecked Sendable {
    let stream: NWStream
    private var buf = Data()
    private var head = 0

    init(_ stream: NWStream) { self.stream = stream }

    private var available: Int { buf.count - head }

    private func fill() async throws {
        let chunk = try await stream.receive(max: 64 * 1024)
        if head > 0 && head >= buf.count / 2 {
            buf = buf.subdata(in: (buf.startIndex + head)..<buf.endIndex)
            head = 0
        }
        buf.append(chunk)
    }

    func readExact(_ n: Int) async throws -> Data {
        while available < n { try await fill() }
        let start = buf.startIndex + head
        let out = buf.subdata(in: start..<(start + n))
        head += n
        return out
    }

    /// Reads one line without its "\n"; longer than max is an error.
    func readLine(max: Int) async throws -> Data {
        var scanned = 0
        while true {
            let start = buf.startIndex + head
            if let nl = buf[(start + scanned)..<buf.endIndex].firstIndex(of: 0x0A) {
                let line = buf.subdata(in: start..<nl)
                head = nl - buf.startIndex + 1
                return line
            }
            scanned = available
            if scanned > max { throw AlcoveError.protocolError(String(localized: "控制消息过长")) }
            try await fill()
        }
    }
}
