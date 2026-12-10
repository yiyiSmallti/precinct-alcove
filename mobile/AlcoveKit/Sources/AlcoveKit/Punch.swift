import CryptoKit
import Darwin
import Foundation
import Network

/// The phone's side of opt-in hole punching (docs/mesh-nat-traversal.md
/// §8.0, services/signal/PROTOCOL.md): when a desktop's addresses do not
/// answer and the desktop registered at the signaling service, the phone
/// asks the service once for the desktop's candidate addresses, then opens
/// QUIC straight to the desktop from a fixed local UDP port, and runs the
/// usual alcove-e2ee/1 handshake on its stream. Only system frameworks:
/// URLSessionWebSocketTask for signaling, Network.framework for UDP/QUIC.
public enum Signal {
    /// The project's signaling service (mesh.DefaultSignalURL).
    public static let defaultURL = "wss://signal.precinct.cloud"
    /// Cloudflare's public STUN service (mesh.DefaultSTUNServer).
    static let stunHost = "stun.cloudflare.com"
    static let stunPort: UInt16 = 3478
    /// The STUN server punches ask; tests point it at a fake one.
    nonisolated(unsafe) public static var stunServer: (host: String, port: UInt16) = (stunHost, stunPort)
    /// The protocol inside QUIC (punch.go's punchALPN).
    static let alpn = "alcove-punch/1"
    static let maxAddrs = 8
    static let clockSkew: TimeInterval = 120

    /// L(name): "alcove-signal/1 " + name + 0x00.
    static func label(_ name: String) -> Data { Data("alcove-signal/1 \(name)".utf8) + Data([0]) }

    /// What a paired phone derives from the desktop's public key.
    struct Keys {
        let rid: String
        let authKey: Data
        let sealKey: Data

        init(desktopKey pub: Data) {
            rid = Data(SHA256.hash(data: Signal.label("rid") + pub)).map { String(format: "%02x", $0) }.joined()
            authKey = Data(SHA256.hash(data: Signal.label("auth") + pub))
            sealKey = Data(SHA256.hash(data: Signal.label("seal") + pub))
        }

        /// HMAC-SHA256(authKey, L("punch") ‖ nonce ‖ sid).
        func proof(nonce: Data, sid: Data) -> Data {
            Data(HMAC<SHA256>.authenticationCode(for: Signal.label("punch") + nonce + sid, using: SymmetricKey(data: authKey)))
        }

        func aad(_ dir: String, _ sid: Data) -> Data { Signal.label(dir) + Data(rid.utf8) + sid }

        /// iv ‖ AES-256-GCM(sealKey, iv, list, aad); iv random unless given.
        func seal(_ dir: String, sid: Data, list: CandidateList, iv: Data? = nil) throws -> Data {
            let nonce = try AES.GCM.Nonce(data: iv ?? E2EE.randomBytes(12))
            let box = try AES.GCM.seal(list.json, using: SymmetricKey(data: sealKey), nonce: nonce, authenticating: aad(dir, sid))
            return Data(nonce) + box.ciphertext + box.tag
        }

        /// Opens a candidate list sealed for dir, sid, fresh within ±120 s.
        func open(_ dir: String, sid: Data, sealed: Data, now: Date = Date()) throws -> CandidateList {
            guard sealed.count >= 28, sealed.count <= 1024 else { throw PunchFailure(.noAnswer) }
            do {
                let box = try AES.GCM.SealedBox(
                    nonce: AES.GCM.Nonce(data: sealed.prefix(12)),
                    ciphertext: sealed.dropFirst(12).dropLast(16), tag: sealed.suffix(16))
                let plain = try AES.GCM.open(box, using: SymmetricKey(data: sealKey), authenticating: aad(dir, sid))
                let list = try JSONDecoder().decode(CandidateList.self, from: plain)
                guard list.v == 1, abs(now.timeIntervalSince1970 - Double(list.ts)) <= Signal.clockSkew,
                      list.addrs.count <= Signal.maxAddrs else { throw PunchFailure(.noAnswer) }
                return list
            } catch let e as PunchFailure {
                throw e
            } catch {
                throw PunchFailure(.noAnswer)
            }
        }
    }

    /// The plaintext inside sealed (PROTOCOL.md §6), plus the sender's NAT
    /// kind as its STUN probe saw it (Go's candidateList.NAT).
    struct CandidateList: Codable, Equatable {
        var v: Int
        var ts: Int64
        var addrs: [String]
        var nat: String?

        /// The JSON as Go writes it, fields in this order (the test vector
        /// depends on the exact bytes).
        var json: Data {
            let enc = JSONEncoder()
            enc.outputFormatting = [.withoutEscapingSlashes]
            let a = addrs.map { String(data: (try? enc.encode($0)) ?? Data("\"\"".utf8), encoding: .utf8)! }.joined(separator: ",")
            var s = "{\"v\":\(v),\"ts\":\(ts),\"addrs\":[\(a)]"
            if let nat, !nat.isEmpty { s += ",\"nat\":\"\(nat)\"" }
            return Data((s + "}").utf8)
        }
    }

    struct Msg: Codable {
        var t: String
        var v: Int?
        var nonce: Data?
        var ip: String?
        var sid: Data?
        var proof: Data?
        var sealed: Data?
        var code: String?
    }

    /// "<base>/v1/phone?rid=<rid>"; http(s) taken as ws(s).
    static func endpoint(_ base: String, rid: String) -> URL? {
        var b = base.trimmingCharacters(in: .whitespacesAndNewlines)
        while b.hasSuffix("/") { b.removeLast() }
        if b.hasPrefix("https://") { b = "wss://" + b.dropFirst(8) }
        else if b.hasPrefix("http://") { b = "ws://" + b.dropFirst(7) }
        else if !b.contains("://") { b = "wss://" + b }
        return URL(string: b + "/v1/phone?rid=" + rid)
    }
}

/// Why a punch did not produce a connection, told apart for the user
/// (docs/mesh-nat-traversal.md §8.3).
public struct PunchFailure: Error, Equatable, LocalizedError {
    public enum Kind: String, Sendable {
        case unreachable, offline, symmetric, blocked, noAnswer
    }
    public var kind: Kind
    /// The desktop's name, for the offline message.
    public var deviceName: String?

    public init(_ kind: Kind, deviceName: String? = nil) {
        self.kind = kind
        self.deviceName = deviceName
    }

    public var errorDescription: String? {
        switch kind {
        case .unreachable: return "打洞协调服务暂时连不上，只能试局域网和你填的地址"
        case .offline:
            let who = (deviceName ?? "").isEmpty ? "电脑" : "「\(deviceName!)」"
            return "\(who)现在不在线，或者没有打开「通过 Cloudflare 打洞连接」"
        case .symmetric: return "你们俩的网络不允许直接互连（对称 NAT），可以在电脑上设置中继"
        case .blocked: return "你这边的网络拦了直连需要的 UDP 流量"
        case .noAnswer: return "电脑那边的网络没有回应"
        }
    }

    /// Names why QUIC never got through from the two NAT kinds.
    static func classify(local: String?, remote: String?) -> PunchFailure {
        if local == "blocked" { return PunchFailure(.blocked) }
        if local == "symmetric" || remote == "symmetric" { return PunchFailure(.symmetric) }
        return PunchFailure(.noAnswer)
    }
}

/// One punch from the phone to a desktop.
enum Puncher {
    /// Opens a punched QUIC stream to the desktop whose identity key is
    /// desktopKey, through the signaling service at signalURL.
    static func dial(signalURL: String, desktopKey: Data, deviceName: String?,
                     stun: (host: String, port: UInt16) = Signal.stunServer,
                     timeout: TimeInterval = 12) async throws -> (String, NWStream) {
        let keys = Signal.Keys(desktopKey: desktopKey)
        let port = UInt16.random(in: 49152...65000)
        guard let url = Signal.endpoint(signalURL, rid: keys.rid) else { throw PunchFailure(.unreachable) }

        // The phone's own STUN only helps on Wi-Fi: on 4G/5G the IPv4 NAT is
        // nearly always symmetric and the port it reports is useless.
        let onWiFi = await currentPathIsNotCellular()
        async let localNAT: STUNResult = onWiFi ? STUNProbe.run(localPort: port, host: stun.0, port: stun.1) : STUNResult()

        let ws = URLSession.shared.webSocketTask(with: url)
        ws.resume()
        defer { ws.cancel(with: .normalClosure, reason: nil) }
        let deadline = Date().addingTimeInterval(timeout)
        let hello: Signal.Msg
        do { hello = try await receive(ws, until: Date().addingTimeInterval(8)) } catch {
            throw PunchFailure(.unreachable)
        }
        guard hello.t == "hello", let nonce = hello.nonce, nonce.count == 32 else { throw PunchFailure(.unreachable) }

        let nat = await localNAT
        var cands: [String] = []
        func add(_ a: String) { if !cands.contains(a) && cands.count < Signal.maxAddrs { cands.append(a) } }
        if let m = nat.mapped { add(m) }
        // The address the service saw is our own when it is IPv6 (no NAT):
        // it is the source address the system picks for us.
        if let ip = hello.ip, ip.contains(":") { add("[\(ip)]:\(port)") }
        let (v4, v6) = LocalAddrs.list()
        for ip in v6 { add("[\(ip)]:\(port)") }
        for ip in v4 { add("\(ip):\(port)") }
        add("127.0.0.1:\(port)")

        let sid = E2EE.randomBytes(16)
        let sealed: Data
        do {
            sealed = try keys.seal("offer", sid: sid, list: Signal.CandidateList(
                v: 1, ts: Int64(Date().timeIntervalSince1970), addrs: cands, nat: nat.kind))
        } catch { throw PunchFailure(.unreachable) }
        let punch = Signal.Msg(t: "punch", sid: sid, proof: keys.proof(nonce: nonce, sid: sid), sealed: sealed)
        do {
            try await ws.send(.string(String(data: JSONEncoder().encode(punch), encoding: .utf8)!))
        } catch { throw PunchFailure(.unreachable) }
        let reply: Signal.Msg
        do { reply = try await receive(ws, until: Date().addingTimeInterval(15.5)) } catch {
            throw PunchFailure(.offline, deviceName: deviceName)
        }
        ws.cancel(with: .normalClosure, reason: nil)
        switch reply.t {
        case "answer": break
        case "error" where reply.code == "unavailable" || reply.code == "timeout":
            throw PunchFailure(.offline, deviceName: deviceName)
        default:
            throw PunchFailure(.unreachable)
        }
        guard reply.sid == sid, let sealedAnswer = reply.sealed else { throw PunchFailure(.unreachable) }
        let remote = try keys.open("answer", sid: sid, sealed: sealedAnswer)
        let targets = remote.addrs.filter { targetOK($0) }

        do {
            let left = max(3, deadline.timeIntervalSinceNow)
            return try await QUICRace.first(targets, localPort: port, timeout: left)
        } catch {
            // Find out why for the user: ask STUN now even off Wi-Fi, a
            // couple of packets.
            let diag = nat.kind != nil ? nat : await STUNProbe.run(localPort: UInt16.random(in: 49152...65000), host: stun.0, port: stun.1)
            var f = PunchFailure.classify(local: diag.kind, remote: remote.nat)
            f.deviceName = deviceName
            throw f
        }
    }

    /// The next JSON message, skipping anything else, before the deadline.
    static func receive(_ ws: URLSessionWebSocketTask, until deadline: Date) async throws -> Signal.Msg {
        while true {
            let left = deadline.timeIntervalSinceNow
            guard left > 0 else { throw AlcoveError.timeout("协调服务") }
            let msg = try await withTimeout(left) { try await ws.receive() }
            if case .string(let s) = msg, let m = try? JSONDecoder().decode(Signal.Msg.self, from: Data(s.utf8)) {
                return m
            }
        }
    }

    /// No unspecified, multicast or broadcast addresses, no port 0.
    static func targetOK(_ addr: String) -> Bool {
        guard let (host, port) = splitHostPort(addr), port > 0 else { return false }
        if let v4 = IPv4Address(host) {
            let b = [UInt8](v4.rawValue)
            return !(b == [0, 0, 0, 0] || b == [255, 255, 255, 255] || (b[0] >= 224 && b[0] <= 239))
        }
        if let v6 = IPv6Address(host) {
            return !(v6 == .any || v6.isMulticast || v6.isLinkLocal)
        }
        return false
    }

    static func currentPathIsNotCellular() async -> Bool {
        await withCheckedContinuation { (c: CheckedContinuation<Bool, Never>) in
            let monitor = NWPathMonitor()
            let once = Once()
            monitor.pathUpdateHandler = { path in
                once.run {
                    monitor.cancel()
                    c.resume(returning: !path.usesInterfaceType(.cellular))
                }
            }
            monitor.start(queue: DispatchQueue(label: "alcove.path"))
        }
    }
}

/// Runs op, failing with a timeout after seconds.
func withTimeout<T: Sendable>(_ seconds: TimeInterval, _ op: @escaping @Sendable () async throws -> T) async throws -> T {
    try await withThrowingTaskGroup(of: T.self) { g in
        g.addTask { try await op() }
        g.addTask {
            try await Task.sleep(nanoseconds: UInt64(max(0, seconds) * 1e9))
            throw AlcoveError.timeout("等待")
        }
        defer { g.cancelAll() }
        return try await g.next()!
    }
}

/// QUIC connections to every target from one local port, started 150 ms
/// apart; the first that comes up wins and the rest are cancelled.
enum QUICRace {
    static func parameters(localPort: UInt16, v6: Bool) -> NWParameters {
        let q = NWProtocolQUIC.Options(alpn: [Signal.alpn])
        q.idleTimeout = 45_000
        // QUIC's TLS is only the transport here: the desktop's certificate
        // is a throwaway; the alcove-e2ee/1 handshake on the stream
        // authenticates it.
        sec_protocol_options_set_verify_block(q.securityProtocolOptions, { _, _, complete in complete(true) },
                                              DispatchQueue(label: "alcove.quic.verify"))
        let p = NWParameters(quic: q)
        p.requiredLocalEndpoint = .hostPort(host: v6 ? .ipv6(.any) : .ipv4(.any), port: NWEndpoint.Port(rawValue: localPort)!)
        p.allowLocalEndpointReuse = true
        return p
    }

    static func first(_ targets: [String], localPort: UInt16, timeout: TimeInterval) async throws -> (String, NWStream) {
        guard !targets.isEmpty else { throw PunchFailure(.noAnswer) }
        return try await withThrowingTaskGroup(of: (String, NWStream)?.self) { g in
            for (i, addr) in targets.enumerated() {
                g.addTask {
                    if i > 0 { try? await Task.sleep(nanoseconds: UInt64(i) * 150_000_000) }
                    guard !Task.isCancelled, let (host, port) = splitHostPort(addr),
                          let nwPort = NWEndpoint.Port(rawValue: port) else { return nil }
                    let conn = NWConnection(host: NWEndpoint.Host(host), port: nwPort,
                                            using: parameters(localPort: localPort, v6: host.contains(":")))
                    let s = try? await NWStream.start(conn, name: addr, timeout: max(1, timeout - Double(i) * 0.15))
                    return s.map { (addr, $0) }
                }
            }
            var won: (String, NWStream)?
            while let r = try await g.next() {
                if let r {
                    if won == nil { won = r; g.cancelAll() } else { r.1.close() }
                }
            }
            guard let won else { throw PunchFailure(.noAnswer) }
            return won
        }
    }
}

/// What a STUN probe found: the external IPv4 address of a local port and
/// the NAT kind (Go's natProbe).
struct STUNResult: Sendable {
    var mapped: String?
    var kind: String?
}

enum STUNProbe {
    /// Asks up to two of the STUN server's IPv4 addresses from localPort.
    static func run(localPort: UInt16, host: String, port: UInt16) async -> STUNResult {
        let servers = Array(resolveIPv4(host).prefix(2))
        guard !servers.isEmpty else { return STUNResult() }
        var got: [String] = []
        await withTaskGroup(of: String?.self) { g in
            for s in servers {
                g.addTask { await query(localPort: localPort, server: s, port: port) }
            }
            for await r in g { if let r { got.append(r) } }
        }
        guard let first = got.first else { return STUNResult(mapped: nil, kind: "blocked") }
        if got.count == 2 {
            let p0 = splitHostPort(got[0])?.1, p1 = splitHostPort(got[1])?.1
            return STUNResult(mapped: first, kind: p0 == p1 ? "cone" : "symmetric")
        }
        return STUNResult(mapped: first, kind: nil)
    }

    static func resolveIPv4(_ host: String) -> [String] {
        if IPv4Address(host) != nil { return [host] }
        var hints = addrinfo(ai_flags: 0, ai_family: AF_INET, ai_socktype: SOCK_DGRAM, ai_protocol: 0,
                             ai_addrlen: 0, ai_canonname: nil, ai_addr: nil, ai_next: nil)
        var res: UnsafeMutablePointer<addrinfo>?
        guard getaddrinfo(host, nil, &hints, &res) == 0, let first = res else { return [] }
        defer { freeaddrinfo(res) }
        var out: [String] = []
        var p: UnsafeMutablePointer<addrinfo>? = first
        while let ai = p {
            if let sa = ai.pointee.ai_addr, ai.pointee.ai_family == AF_INET {
                var buf = [CChar](repeating: 0, count: Int(INET_ADDRSTRLEN))
                sa.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { sin in
                    var a = sin.pointee.sin_addr
                    _ = inet_ntop(AF_INET, &a, &buf, socklen_t(INET_ADDRSTRLEN))
                }
                let s = String(cString: buf)
                if !out.contains(s) { out.append(s) }
            }
            p = ai.pointee.ai_next
        }
        return out
    }

    /// One Binding request (sent three times within 0.9 s); the mapped
    /// address as "a.b.c.d:port".
    static func query(localPort: UInt16, server: String, port: UInt16) async -> String? {
        let p = NWParameters.udp
        p.requiredLocalEndpoint = .hostPort(host: .ipv4(.any), port: NWEndpoint.Port(rawValue: localPort)!)
        p.allowLocalEndpointReuse = true
        let conn = NWConnection(host: NWEndpoint.Host(server), port: NWEndpoint.Port(rawValue: port)!, using: p)
        let (req, txid) = STUN.request()
        let once = Once()
        let result: String? = await withCheckedContinuation { (c: CheckedContinuation<String?, Never>) in
            let q = DispatchQueue(label: "alcove.stun")
            func finish(_ v: String?) { once.run { conn.cancel(); c.resume(returning: v) } }
            func receive() {
                conn.receiveMessage { data, _, _, err in
                    if let data, let r = STUN.parse(data, txid: txid) { finish(r); return }
                    if err != nil { return }
                    receive()
                }
            }
            conn.stateUpdateHandler = { state in
                switch state {
                case .ready:
                    receive()
                    for i in 0..<3 {
                        q.asyncAfter(deadline: .now() + Double(i) * 0.3) { conn.send(content: req, completion: .idempotent) }
                    }
                case .failed, .cancelled: finish(nil)
                default: break
                }
            }
            conn.start(queue: q)
            q.asyncAfter(deadline: .now() + 0.9) { finish(nil) }
        }
        return result
    }
}

/// A minimal RFC 5389 Binding request and response (Go's stun.go).
enum STUN {
    static let magic: UInt32 = 0x2112A442

    static func request() -> (Data, Data) {
        let txid = E2EE.randomBytes(12)
        var d = Data([0x00, 0x01, 0x00, 0x00])
        withUnsafeBytes(of: magic.bigEndian) { d.append(contentsOf: $0) }
        d.append(txid)
        return (d, txid)
    }

    /// The (XOR-)MAPPED-ADDRESS of a Binding success for txid, IPv4 only.
    static func parse(_ b: Data, txid: Data) -> String? {
        let b = [UInt8](b)
        guard b.count >= 20, b[0] == 0x01, b[1] == 0x01,
              b[4] == 0x21, b[5] == 0x12, b[6] == 0xA4, b[7] == 0x42, Data(b[8..<20]) == txid else { return nil }
        let n = Int(b[2]) << 8 | Int(b[3])
        guard 20 + n <= b.count else { return nil }
        var i = 20
        var plain: String?
        while i + 4 <= 20 + n {
            let typ = Int(b[i]) << 8 | Int(b[i + 1])
            let l = Int(b[i + 2]) << 8 | Int(b[i + 3])
            let v = i + 4
            guard v + l <= b.count else { break }
            if (typ == 0x0020 || typ == 0x0001), l >= 8, b[v + 1] == 0x01 {
                let xor = typ == 0x0020
                let port = (UInt16(b[v + 2]) << 8 | UInt16(b[v + 3])) ^ (xor ? 0x2112 : 0)
                let k: [UInt8] = xor ? [0x21, 0x12, 0xA4, 0x42] : [0, 0, 0, 0]
                let ip = (0..<4).map { String(b[v + 4 + $0] ^ k[$0]) }.joined(separator: ".")
                if xor { return "\(ip):\(port)" }
                plain = "\(ip):\(port)"
            }
            i = v + ((l + 3) & ~3)
        }
        return plain
    }
}

/// This phone's own addresses: private IPv4 and global IPv6 (getifaddrs).
enum LocalAddrs {
    static func list() -> (v4: [String], v6: [String]) {
        var v4: [String] = [], v6: [String] = []
        var ifap: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&ifap) == 0, let first = ifap else { return ([], []) }
        defer { freeifaddrs(ifap) }
        var p: UnsafeMutablePointer<ifaddrs>? = first
        while let ifa = p {
            p = ifa.pointee.ifa_next
            let flags = Int32(ifa.pointee.ifa_flags)
            guard flags & IFF_UP != 0, flags & IFF_LOOPBACK == 0, let sa = ifa.pointee.ifa_addr else { continue }
            var buf = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
            switch Int32(sa.pointee.sa_family) {
            case AF_INET:
                sa.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { sin in
                    var a = sin.pointee.sin_addr
                    _ = inet_ntop(AF_INET, &a, &buf, socklen_t(INET6_ADDRSTRLEN))
                }
                let s = String(cString: buf)
                if !s.hasPrefix("169.254."), !v4.contains(s) { v4.append(s) }
            case AF_INET6:
                sa.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) { sin in
                    var a = sin.pointee.sin6_addr
                    _ = inet_ntop(AF_INET6, &a, &buf, socklen_t(INET6_ADDRSTRLEN))
                }
                let s = String(cString: buf)
                // Global unicast only (2000::/3): link-local needs a zone.
                if let f = s.first, f == "2" || f == "3", !v6.contains(s) { v6.append(s) }
            default: break
            }
        }
        return (v4, Array(v6.prefix(3)))
    }
}
