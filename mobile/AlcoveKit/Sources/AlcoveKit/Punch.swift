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
    /// Secondary STUN servers used when stunHost only resolves to a single
    /// IPv4 address, so STUNProbe can distinguish cone from symmetric NAT.
    static let secondaryStunHosts = ["stun.miwifi.com", "stun.freeswitch.org"]
    /// The STUN server punches ask; tests point it at a fake one.
    nonisolated(unsafe) public static var stunServer: (host: String, port: UInt16) = (stunHost, stunPort)
    /// The protocol inside QUIC (punch.go's punchALPN).
    static let alpn = "alcove-punch/1"
    static let maxAddrs = 8
    static let maxSealedBytes = 8 * 1024
    static let clockSkew: TimeInterval = 120
    /// Allow WebRTC ICE alongside the physical-interface QUIC attempts.
    nonisolated(unsafe) public static var useWebRTC: Bool = true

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
            guard sealed.count >= 28, sealed.count <= Signal.maxSealedBytes else { throw PunchFailure(.noAnswer) }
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
    /// kind as its STUN probe saw it (Go's candidateList.NAT) and optional
    /// WebRTC SDP (Go's candidateList.SDP).
    struct CandidateList: Codable, Equatable {
        var v: Int
        var ts: Int64
        var addrs: [String]
        var nat: String?
        var sdp: String?

        init(v: Int, ts: Int64, addrs: [String], nat: String? = nil, sdp: String? = nil) {
            self.v = v
            self.ts = ts
            self.addrs = addrs
            self.nat = nat
            self.sdp = sdp
        }

        enum CodingKeys: String, CodingKey { case v, ts, addrs, nat, sdp }

        init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            v = try c.decode(Int.self, forKey: .v)
            ts = try c.decode(Int64.self, forKey: .ts)
            addrs = (try? c.decodeIfPresent([String].self, forKey: .addrs)) ?? []
            nat = try c.decodeIfPresent(String.self, forKey: .nat)
            sdp = try c.decodeIfPresent(String.self, forKey: .sdp)
        }

        /// The JSON as Go writes it, fields in this order (the test vector
        /// depends on the exact bytes).
        var json: Data {
            let enc = JSONEncoder()
            enc.outputFormatting = [.withoutEscapingSlashes]
            let a = addrs.map { String(data: (try? enc.encode($0)) ?? Data("\"\"".utf8), encoding: .utf8)! }.joined(separator: ",")
            var s = "{\"v\":\(v),\"ts\":\(ts),\"addrs\":[\(a)]"
            if let nat, !nat.isEmpty { s += ",\"nat\":\"\(nat)\"" }
            if let sdp, !sdp.isEmpty, let encoded = try? enc.encode(sdp), let str = String(data: encoded, encoding: .utf8) {
                s += ",\"sdp\":\(str)"
            }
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
        var trickle: Bool?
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
        /// A VPN or proxy app on the phone (Shadowrocket, Clash, …) lets
        /// no connection go around it.
        case vpn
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
        case .unreachable: return String(localized: "打洞协调服务暂时连不上，只能试局域网和你填的地址")
        case .offline:
            let who = (deviceName ?? "").isEmpty ? String(localized: "this.computer", defaultValue: "电脑") : "「\(deviceName!)」"
            return String(localized: "\(who)现在不在线，或者没有打开「通过 Alcove 服务从外网连接」")
        case .symmetric: return String(localized: "你们俩的网络不允许直接互连（对称 NAT）")
        case .blocked: return String(localized: "你这边的网络拦了直连需要的 UDP 流量")
        case .noAnswer: return String(localized: "电脑那边的网络没有回应")
        case .vpn: return String(localized: "手机上开着的 VPN/代理（比如 Shadowrocket、Clash）不让连接绕开它，打洞走不通。可以先关掉它再连，或者在它的设置里关掉「包含所有网络」")
        }
    }

    /// Names why QUIC never got through from the two NAT kinds.
    static func classify(local: String?, remote: String?, vpnLocked: Bool = false) -> PunchFailure {
        if vpnLocked { return PunchFailure(.vpn) }
        if local == "blocked" { return PunchFailure(.blocked) }
        if local == "symmetric" || remote == "symmetric" { return PunchFailure(.symmetric) }
        return PunchFailure(.noAnswer)
    }
}

/// One punch from the phone to a desktop.
enum Puncher {
    /// Opens a punched QUIC stream to the desktop whose identity key is
    /// desktopKey, through the signaling service at signalURL. onAnswer runs
    /// when the desktop's addresses are in and the probing starts.
    static func dial(signalURL: String, desktopKey: Data, deviceName: String?,
                     stun: (host: String, port: UInt16) = Signal.stunServer,
                     timeout: TimeInterval = 12,
                     onAnswer: @escaping @Sendable () -> Void = {}) async throws -> (String, NWStream) {
        let answered = Once()
        let signalAnswer: @Sendable () -> Void = { answered.run(onAnswer) }
        let quic: Attempt = {
            try await dialLegacyQUIC(signalURL: signalURL, desktopKey: desktopKey, deviceName: deviceName,
                                     stun: stun, timeout: timeout, onAnswer: signalAnswer)
        }
        var attempts = [quic]
        if Signal.useWebRTC {
            attempts.append {
                // A fast QUIC path needs just one signaling exchange. On a
                // slower path start ICE without waiting for QUIC to time out.
                try await Task.sleep(for: .milliseconds(300))
                return try await dialWebRTC(signalURL: signalURL, desktopKey: desktopKey, deviceName: deviceName,
                                            stun: stun, timeout: min(timeout, 8), onAnswer: signalAnswer)
            }
        }
        return try await race(attempts, timeout: timeout)
    }

    typealias Attempt = @Sendable () async throws -> (String, NWStream)

    /// One owner for every stream. Late successes get closed by finish()
    /// without making the winning path wait for DNS, ICE or a slow interface.
    static func race(_ attempts: [Attempt], timeout: TimeInterval) async throws -> (String, NWStream) {
        try Task.checkCancellation()
        let dials = StaggeredDial([])
        defer { dials.finish() }
        for attempt in attempts {
            dials.add(punchAfter: 0) {
                let (addr, stream) = try await attempt()
                return (.punched(addr), stream)
            }
        }
        let timer = Task {
            try await Task.sleep(nanoseconds: UInt64(max(0, timeout) * 1e9))
            dials.finish()
        }
        defer { timer.cancel() }
        var last: Error = PunchFailure(.noAnswer)
        while let result = await dials.next() {
            switch result {
            case .success(let (kind, stream)):
                if Task.isCancelled { stream.close(); throw CancellationError() }
                return (kind.endpoint, stream)
            case .failure(let error):
                last = error
            }
        }
        try Task.checkCancellation()
        throw last
    }

    /// Establishes a direct P2P WebRTC DataChannel (ICE + free STUN) through
    /// the signaling service using the encrypted `sealed` offer/answer payload.
    static func dialWebRTC(signalURL: String, desktopKey: Data, deviceName: String?,
                           stun: (host: String, port: UInt16) = Signal.stunServer,
                           timeout: TimeInterval = 12,
                           legacy: Bool = false,
                           onAnswer: @escaping @Sendable () -> Void = {}) async throws -> (String, NWStream) {
        let keys = Signal.Keys(desktopKey: desktopKey)
        guard let url = Signal.endpoint(signalURL, rid: keys.rid) else { throw PunchFailure(.unreachable) }

        let deadline = Date().addingTimeInterval(timeout)
        let stunAddr = "\(stun.host):\(stun.port)"
        // URLSession signaling may use the system VPN, while ICE must use a
        // physical interface. Without bindAddress, a TUN proxy can capture
        // libdatachannel's UDP socket and advertise an unusable proxy path.
        let path = await PathInfo.current()
        let physical = path.physicalInterfaces.first ?? path.physical
        let bindAddress = physical.flatMap {
            let addrs = LocalAddrs.list(on: $0)
            return addrs.v4.first ?? addrs.v6.first
        }
        if path.vpn && bindAddress == nil {
            throw PunchFailure(.vpn, deviceName: deviceName)
        }

        let ws = URLSession.shared.webSocketTask(with: url)
        ws.resume()
        defer { ws.cancel(with: .normalClosure, reason: nil) }

        let hello: Signal.Msg
        do { hello = try await receive(ws, until: min(deadline, Date().addingTimeInterval(8))) } catch {
            throw PunchFailure(.unreachable)
        }
        guard hello.t == "hello", let nonce = hello.nonce, nonce.count == 32 else {
            throw PunchFailure(.unreachable)
        }

        let trickle = hello.trickle == true && !legacy
        let extra = TraversalCache.shared.host(for: desktopKey)
        let webrtcSock: WebRTCSocket
        let offerSDP: String
        do {
            (webrtcSock, offerSDP) = try await WebRTCSocket.startOffer(
                stunServer: stunAddr, gatherTimeout: min(3.5, max(0, deadline.timeIntervalSinceNow)),
                bindAddress: bindAddress, trickle: trickle, extraSTUN: extra)
        } catch {
            throw PunchFailure(.blocked)
        }

        let sid = E2EE.randomBytes(16)
        let sealed: Data
        do {
            sealed = try keys.seal("offer", sid: sid, list: Signal.CandidateList(
                v: 1, ts: Int64(Date().timeIntervalSince1970), addrs: [], sdp: offerSDP))
        } catch {
            webrtcSock.close()
            throw PunchFailure(.unreachable)
        }

        let punch = Signal.Msg(t: "punch", sid: sid, proof: keys.proof(nonce: nonce, sid: sid), sealed: sealed, trickle: trickle ? true : nil)
        do {
            try await ws.send(.string(String(data: JSONEncoder().encode(punch), encoding: .utf8)!))
        } catch {
            webrtcSock.close()
            throw PunchFailure(.unreachable)
        }

        let reply: Signal.Msg
        do { reply = try await receive(ws, until: deadline) } catch {
            webrtcSock.close()
            throw PunchFailure(.noAnswer, deviceName: deviceName)
        }
        switch reply.t {
        case "answer": break
        case "error" where reply.code == "legacy" && trickle && deadline.timeIntervalSinceNow > 1:
            webrtcSock.close()
            return try await dialWebRTC(signalURL: signalURL, desktopKey: desktopKey, deviceName: deviceName,
                                        stun: stun, timeout: deadline.timeIntervalSinceNow, legacy: true, onAnswer: onAnswer)
        case "error" where reply.code == "unavailable" || reply.code == "timeout":
            webrtcSock.close()
            throw PunchFailure(.offline, deviceName: deviceName)
        default:
            webrtcSock.close()
            throw PunchFailure(.unreachable)
        }
        guard reply.sid == sid, let sealedAnswer = reply.sealed else {
            webrtcSock.close()
            throw PunchFailure(.unreachable)
        }

        let remote: Signal.CandidateList
        do {
            remote = try keys.open("answer", sid: sid, sealed: sealedAnswer)
        } catch {
            webrtcSock.close()
            throw error
        }
        guard let answerSDP = remote.sdp, !answerSDP.isEmpty else {
            // Older desktop that does not speak WebRTC SDP yet: let Outside.dial
            // fall back to the relay cleanly.
            webrtcSock.close()
            throw PunchFailure(.noAnswer, deviceName: deviceName)
        }
        onAnswer()

        let left = max(0, deadline.timeIntervalSinceNow)
        do {
            try webrtcSock.applyAnswer(answerSDP)
            let exchange = trickle && reply.trickle == true
                ? webrtcSock.exchangeCandidates(ws, keys: keys, sid: sid, deadline: deadline) : []
            defer { for task in exchange { task.cancel() } }
            return ("webrtc", try await webrtcSock.waitForOpen(timeout: left))
        } catch {
            webrtcSock.close()
            throw PunchFailure(.noAnswer, deviceName: deviceName)
        }
    }

    static func dialLegacyQUIC(signalURL: String, desktopKey: Data, deviceName: String?,
                               stun: (host: String, port: UInt16) = Signal.stunServer,
                               timeout: TimeInterval = 12,
                               onAnswer: @escaping @Sendable () -> Void = {}) async throws -> (String, NWStream) {
        let path = await PathInfo.current()
        var interfaces = path.physicalInterfaces
        if interfaces.isEmpty, let physical = path.physical { interfaces = [physical] }

        // Keep TUN and proxy routes intact for ordinary traffic. Each
        // physical interface gets its own UDP socket and NAT mapping so Wi-Fi
        // and cellular can race independently. The unbound attempt stays as a
        // final compatibility path for VPNs that support peer traffic.
        if !interfaces.isEmpty {
            // A desktop has four active probe slots. Give the preferred
            // interface a head start so quick reconnects do not fill them.
            let attempts: [Attempt] = interfaces.prefix(3).enumerated().map { index, interface in
                { @Sendable in
                    if index > 0 { try await Task.sleep(for: .milliseconds(index * 550)) }
                    return try await dialLegacyQUICOnPath(path: path, via: interface, signalURL: signalURL,
                                                   desktopKey: desktopKey, deviceName: deviceName, stun: stun,
                                                   timeout: timeout, onAnswer: onAnswer)
                }
            }
            do {
                return try await race(attempts, timeout: timeout)
            } catch {
                try Task.checkCancellation()
                if path.vpn { throw error }
            }
        }

        // An unbound socket is guaranteed to follow the TUN route here. It
        // cannot punch the peer's public UDP endpoint and may report the
        // proxy's mapping as if it were the phone's. Fail quickly so the
        // normal connection flow can keep its low-bandwidth fallback alive.
        if path.vpn {
            throw PunchFailure(.vpn, deviceName: deviceName)
        }
        return try await dialLegacyQUICOnPath(path: path, via: nil, signalURL: signalURL,
                                              desktopKey: desktopKey, deviceName: deviceName,
                                              stun: stun, timeout: timeout, onAnswer: onAnswer)
    }

    private static func dialLegacyQUICOnPath(path: PathInfo, via: NWInterface?, signalURL: String,
                                             desktopKey: Data, deviceName: String?,
                                             stun: (host: String, port: UInt16), timeout: TimeInterval,
                                             onAnswer: @escaping @Sendable () -> Void) async throws -> (String, NWStream) {
        guard let sock = PunchSocket.open(via: via) else { throw PunchFailure(.blocked, deviceName: deviceName) }
        do {
            let r = try await dial(sock, path, via, signalURL, desktopKey, deviceName, stun, timeout, onAnswer)
            await sock.close()
            return r
        } catch {
            await sock.close()
            throw error
        }
    }

    private static func dial(_ sock: PunchSocket, _ path: PathInfo, _ via: NWInterface?, _ signalURL: String, _ desktopKey: Data, _ deviceName: String?,
                             _ stun: (host: String, port: UInt16), _ timeout: TimeInterval,
                             _ onAnswer: @escaping @Sendable () -> Void) async throws -> (String, NWStream) {
        let keys = Signal.Keys(desktopKey: desktopKey)
        let port = sock.port
        guard let url = Signal.endpoint(signalURL, rid: keys.rid) else { throw PunchFailure(.unreachable) }

        // Always probe STUN in parallel with the signaling WebSocket — even
        // on 4G/5G: many carriers use cone NAT, and even behind symmetric
        // NAT giving the desktop our public IPv4 lets it open its own
        // address-restricted cone NAT pinhole toward us.
        async let localNAT: STUNResult = STUNProbe.run(sock, host: stun.0, port: stun.1, via: via,
                                                       extra: TraversalCache.shared.host(for: desktopKey))

        let ws = URLSession.shared.webSocketTask(with: url)
        ws.resume()
        defer { ws.cancel(with: .normalClosure, reason: nil) }
        let deadline = Date().addingTimeInterval(timeout)
        let hello: Signal.Msg
        do { hello = try await receive(ws, until: min(deadline, Date().addingTimeInterval(8))) } catch {
            throw PunchFailure(.unreachable)
        }
        guard hello.t == "hello", let nonce = hello.nonce, nonce.count == 32 else { throw PunchFailure(.unreachable) }

        let nat = await localNAT
        var cands: [String] = []
        func add(_ a: String) { if !cands.contains(a) && cands.count < Signal.maxAddrs { cands.append(a) } }
        if let m = nat.mapped { add(m) }
        // The address the service saw is our own when it is IPv6 (no NAT):
        // it is the source address the system picks for us. For IPv4, when
        // STUN did not answer, still offer it so the desktop punches a
        // pinhole toward our public IPv4. Not with a VPN on: then it is the
        // VPN's exit (the WebSocket goes through it).
        if !path.vpn, let ip = hello.ip {
            if ip.contains(":"), targetOK("[\(ip)]:\(port)") {
                add("[\(ip)]:\(port)")
            } else if !ip.contains(":"), nat.mapped == nil, targetOK("\(ip):\(port)") {
                add("\(ip):\(port)")
            }
        }
        let (v4, v6) = LocalAddrs.list(on: via)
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
        do { reply = try await receive(ws, until: deadline) } catch {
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

        onAnswer()

        do {
            let left = max(0, deadline.timeIntervalSinceNow)
            let end = Date().addingTimeInterval(left)
            let publicV4 = BirthdayPunch.firstPublicIPv4(targets)
            let tryBirthday = publicV4 != nil && (nat.kind == "symmetric" || nat.kind == nil)
            return try await withThrowingTaskGroup(of: (String, NWStream)?.self) { g in
                g.addTask {
                    // Probes find an address that works, then one QUIC
                    // connection at a time takes the port over.
                    let ways = await sock.reach(targets, sid: sid, timeout: left)
                    guard !ways.isEmpty, !Task.isCancelled else { return nil }
                    await sock.close()
                    for (i, addr) in ways.enumerated() {
                        let rem = end.timeIntervalSinceNow
                        guard rem > 0, !Task.isCancelled else { return nil }
                        let last = i == ways.count - 1
                        if let s = try? await QUICDial.connect(addr, localPort: port, timeout: last ? rem : min(rem, 3), via: via) {
                            return (addr, s)
                        }
                    }
                    return nil
                }
                if tryBirthday, let pub = publicV4 {
                    let delayNs: UInt64 = nat.kind == "symmetric" ? 250_000_000 : 800_000_000
                    g.addTask {
                        try? await Task.sleep(nanoseconds: delayNs)
                        guard !Task.isCancelled else { return nil }
                        guard let winPort = await BirthdayPunch.findPort(
                            host: pub.host, port: pub.port, sid: sid, via: via) else { return nil }
                        guard !Task.isCancelled else { return nil }
                        let rem = max(1.5, end.timeIntervalSinceNow)
                        return (try? await QUICDial.connect(pub.addr, localPort: winPort, timeout: rem, via: via)).map { (pub.addr, $0) }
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
        } catch {
            // Told to the user: whether a VPN lets nothing go around it.
            var locked = false
            if path.vpn, nat.kind == "blocked", !Task.isCancelled {
                locked = await DNS.queryA(Signal.stunHost, server: "223.5.5.5", via: via).noPath
            }
            var f = PunchFailure.classify(local: nat.kind, remote: remote.nat, vpnLocked: locked)
            f.deviceName = deviceName
            throw f
        }
    }

    /// The next JSON message, skipping anything else, before the deadline.
    static func receive(_ ws: URLSessionWebSocketTask, until deadline: Date) async throws -> Signal.Msg {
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
            if case .string(let s) = msg, let m = try? JSONDecoder().decode(Signal.Msg.self, from: Data(s.utf8)) {
                return m
            }
        }
    }

    /// No unspecified, multicast, broadcast or proxy fake-IP addresses, no
    /// port 0.
    static func targetOK(_ addr: String) -> Bool {
        guard let (host, port) = splitHostPort(addr), port > 0, !FakeIP.contains(host) else { return false }
        if let v4 = IPv4Address(host) {
            let b = [UInt8](v4.rawValue)
            return !(b == [0, 0, 0, 0] || b == [255, 255, 255, 255] || (b[0] >= 224 && b[0] <= 239))
        }
        if let v6 = IPv6Address(host) {
            return !(v6 == .any || v6.isMulticast || v6.isLinkLocal)
        }
        return false
    }
}

/// The phone's way out now: cellular or not, and whether a VPN or a proxy
/// app's tunnel carries it.
struct PathInfo: @unchecked Sendable {
    var cellular = false
    var vpn = false
    /// The Wi-Fi, cellular or wired interface the phone would use without a
    /// VPN, for the punch to go out of directly.
    var physical: NWInterface?
    /// Every usable physical interface. Each one has a separate NAT mapping.
    var physicalInterfaces: [NWInterface] = []

    /// Keeps a connection to host off VPN and proxy tunnels, out of the
    /// physical interface via when there is one. Banning the tunnel's type
    /// alone is not enough where the tunnel holds the routes (macOS).
    /// Loopback is left alone.
    static func around(_ p: NWParameters, host: String, via: NWInterface?) {
        if host == "127.0.0.1" || host == "::1" || host == "localhost" { return }
        p.prohibitedInterfaceTypes = [.other]
        if let via { p.requiredInterface = via }
    }

    static func current() async -> PathInfo {
        await withCheckedContinuation { (c: CheckedContinuation<PathInfo, Never>) in
            let monitor = NWPathMonitor()
            let once = Once()
            monitor.pathUpdateHandler = { path in
                once.run {
                    monitor.cancel()
                    // A proxy's raw utun (Clash on macOS) is not reported as
                    // the path's interface but still takes the routes:
                    // always name the physical one.
                    let interfaces = path.availableInterfaces.filter {
                        [.wifi, .cellular, .wiredEthernet].contains($0.type)
                    }
                    let physical = interfaces.first
                    c.resume(returning: PathInfo(cellular: physical.map { $0.type == .cellular } ?? path.usesInterfaceType(.cellular),
                                                 vpn: path.usesInterfaceType(.other), physical: physical,
                                                 physicalInterfaces: interfaces))
                }
            }
            monitor.start(queue: DispatchQueue(label: "alcove.path"))
        }
    }
}

/// The address ranges proxies' fake-IP DNS hands out (Go's fakeIPRanges):
/// 198.18.0.0/15, 28.0.0.0/8 and fdfe:dcba:9876::/48. A hole punched to or
/// through one of them belongs to the proxy.
enum FakeIP {
    static func contains(_ host: String) -> Bool {
        if let v4 = IPv4Address(host) {
            let b = [UInt8](v4.rawValue)
            return (b[0] == 198 && (b[1] == 18 || b[1] == 19)) || b[0] == 28
        }
        if let v6 = IPv6Address(host) {
            let b = [UInt8](v6.rawValue)
            if b[0..<10].allSatisfy({ $0 == 0 }), b[10] == 0xff, b[11] == 0xff {
                return contains("\(b[12]).\(b[13]).\(b[14]).\(b[15])")
            }
            return b[0..<6] == [0xfd, 0xfe, 0xdc, 0xba, 0x98, 0x76]
        }
        return false
    }
}

/// Interface names of VPNs' and proxy apps' tunnels on Apple systems.
enum TunnelName {
    static func contains(_ name: String) -> Bool {
        ["utun", "ipsec", "tun", "tap", "wg"].contains { name.hasPrefix($0) }
    }
}

/// Runs op, failing with a timeout after seconds. When `onTimeout` is
/// supplied it runs before throwing so blocking non-cancellable APIs (such as
/// `URLSessionWebSocketTask.receive`) unblock immediately instead of hanging
/// the task group.
func withTimeout<T: Sendable>(
    _ seconds: TimeInterval,
    onTimeout: (@Sendable () -> Void)? = nil,
    _ op: @escaping @Sendable () async throws -> T
) async throws -> T {
    try await withThrowingTaskGroup(of: T.self) { g in
        g.addTask { try await op() }
        g.addTask {
            try await Task.sleep(nanoseconds: UInt64(max(0, seconds) * 1e9))
            onTimeout?()
            throw AlcoveError.timeout(String(localized: "等待"))
        }
        defer { g.cancelAll() }
        return try await g.next()!
    }
}

/// A QUIC connection to one address from a given local port. One at a time:
/// Network.framework lets only one connection use a local port.
enum QUICDial {
    static func parameters(localPort: UInt16, host: String, via: NWInterface?) -> NWParameters {
        let v6 = host.contains(":")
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
        // Around a VPN or a proxy app's tunnel, straight out of Wi-Fi or
        // cellular: a hole punched through the proxy is the proxy's.
        PathInfo.around(p, host: host, via: via)
        return p
    }

    static func connect(_ addr: String, localPort: UInt16, timeout: TimeInterval, via: NWInterface? = nil) async throws -> NWStream {
        guard let (host, port) = splitHostPort(addr), let nwPort = NWEndpoint.Port(rawValue: port) else { throw PunchFailure(.noAnswer) }
        let conn = NWConnection(host: NWEndpoint.Host(host), port: nwPort, using: parameters(localPort: localPort, host: host, via: via))
        return try await NWStream.start(conn, name: addr, timeout: timeout, failOnWaiting: false)
    }
}

/// What a STUN probe found: the external IPv4 address of a local port and
/// the NAT kind (Go's natProbe).
struct STUNResult: Sendable {
    var mapped: String?
    var kind: String?
}

enum STUNProbe {
    private enum Event: Sendable {
        case asked
        case answer(String?, String?)
        case enough
    }

    /// Once one server answered, how long the other may still take: it only
    /// tells the NAT kind, and the desktop waits for our address meanwhile.
    static let secondAnswerWait: TimeInterval = 0.4
    /// Bounds the whole probe, slow DNS included.
    static let limit: TimeInterval = 3

    /// Asks two STUN servers at once from sock's port: two of host's
    /// addresses, or host and a secondary one when it has a single address.
    static func run(_ sock: PunchSocket, host: String, port: UInt16, via: NWInterface? = nil, extra: String? = nil) async -> STUNResult {
        let (events, sink) = AsyncStream.makeStream(of: Event.self)
        let primary = Task { await resolve(host, via: via) }
        let secondary = Task { () -> [String] in
            guard host == Signal.stunHost, port == Signal.stunPort else { return [] }
            for sec in Signal.secondaryStunHosts {
                let ips = await resolve(sec, via: via)
                if !ips.isEmpty { return ips }
                if Task.isCancelled { break }
            }
            return []
        }
        @Sendable func ask(_ server: String?, _ targetPort: UInt16) async {
            guard let server, !Task.isCancelled else { sink.yield(.answer(nil, nil)); return }
            sink.yield(.asked)
            sink.yield(.answer(server, await sock.stunQuery(server, targetPort)))
        }
        var tasks = [
            Task { await ask(await primary.value.first, port) },
            Task {
                let own = await primary.value
                if own.count > 1 { await ask(own[1], port) } else { await ask(await secondary.value.first { !own.contains($0) }, port) }
            },
            Task {
                try? await Task.sleep(nanoseconds: UInt64(limit * 1e9))
                sink.yield(.enough)
            },
        ]
        if let extra, host == Signal.stunHost, port == Signal.stunPort, BirthdayPunch.isPublicIPv4(extra) {
            for p: UInt16 in [29445, 3478] { tasks.append(Task { await ask(extra, p) }) }
        }
        // Tasks, not a group: a group would wait for a getaddrinfo that hangs.
        defer {
            sink.finish()
            primary.cancel()
            secondary.cancel()
            for t in tasks { t.cancel() }
        }
        var got: [String] = [], left = tasks.count - 1, asked = false
        var sources = Set<String>()
        loop: for await e in events {
            switch e {
            case .asked: asked = true
            case .enough: break loop
            case .answer(let source, let a):
                left -= 1
                // Two ports on the same host count as one observation.
                let fresh = source.flatMap { ip in a.map { (ip, $0) } }
                if let (ip, value) = fresh, sources.insert(ip).inserted { got.append(value) }
                if left == 0 || got.count == 2 { break loop }
                if got.count == 1 && fresh != nil {
                    tasks.append(Task {
                        try? await Task.sleep(nanoseconds: UInt64(secondAnswerWait * 1e9))
                        sink.yield(.enough)
                    })
                }
            }
        }
        guard let first = got.first else { return STUNResult(mapped: nil, kind: asked ? "blocked" : nil) }
        guard got.count == 2 else { return STUNResult(mapped: first, kind: nil) }
        return STUNResult(mapped: first, kind: got[0] == got[1] ? "cone" : "symmetric")
    }

    /// The STUN server's real IPv4 addresses. A proxy app's fake-IP DNS
    /// answers 198.18.x.x, which leads into the proxy: then the name is
    /// asked of public DNS servers directly, around the tunnel.
    static func resolve(_ host: String, via: NWInterface? = nil) async -> [String] {
        if IPv4Address(host) != nil { return FakeIP.contains(host) ? [] : [host] }
        let sys = await lookUp(host)
        let real = sys.filter { !FakeIP.contains($0) }
        if !real.isEmpty, real.count == sys.count { return real }
        let raced: [String] = await withTaskGroup(of: [String].self) { g in
            for server in ["1.1.1.1", "223.5.5.5"] {
                g.addTask {
                    await DNS.queryA(host, server: server, via: via).value?.filter { !FakeIP.contains($0) } ?? []
                }
            }
            for await r in g {
                if !r.isEmpty {
                    g.cancelAll()
                    return r
                }
            }
            return []
        }
        if !raced.isEmpty { return raced }
        // Cloudflare's anycast address for its STUN service (seen
        // 2026-12-10), when every way of asking was intercepted.
        return host == "stun.cloudflare.com" ? ["162.159.207.0"] : real
    }

    /// resolveIPv4 off the threads Swift tasks run on: it blocks.
    private static func lookUp(_ host: String) async -> [String] {
        await withCheckedContinuation { c in
            DispatchQueue.global(qos: .userInitiated).async { c.resume(returning: resolveIPv4(host)) }
        }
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
}

/// One UDP request and its answer, around any VPN or proxy tunnel (only
/// Wi-Fi, cellular or wired).
enum UDPExchange {
    struct Outcome<T: Sendable>: Sendable {
        var value: T?
        /// The connection never got a way out: the only one there is goes
        /// through a VPN.
        var noPath = false
    }

    static func run<T: Sendable>(host: String, port: UInt16, via: NWInterface?, request: Data,
                                 timeout: TimeInterval, parse: @escaping @Sendable (Data) -> T?) async -> Outcome<T> {
        let p = NWParameters.udp
        PathInfo.around(p, host: host, via: via)
        let conn = NWConnection(host: NWEndpoint.Host(host), port: NWEndpoint.Port(rawValue: port)!, using: p)
        let ready = Once()
        let q = DispatchQueue(label: "alcove.udp")
        let wentOut = QueueFlag() // touched on q only
        let box = Waiter<Outcome<T>>()
        // On q.
        @Sendable func finish(_ v: T?) { conn.cancel(); box.resume(Outcome(value: v, noPath: !wentOut.on)) }
        // A task cancelled (another resolver answered first) ends at once:
        // the group it is in waits for it.
        return await withTaskCancellationHandler {
            await withCheckedContinuation { (c: CheckedContinuation<Outcome<T>, Never>) in
                box.set(c)
                @Sendable func receive() {
                    conn.receiveMessage { data, _, _, err in
                        if let data, let r = parse(data) { finish(r); return }
                        if err != nil { return }
                        receive()
                    }
                }
                conn.stateUpdateHandler = { state in
                    switch state {
                    case .ready:
                        ready.run {
                            wentOut.on = true
                            receive()
                            for i in 0..<3 {
                                q.asyncAfter(deadline: .now() + Double(i) * timeout / 3) { conn.send(content: request, completion: .idempotent) }
                            }
                        }
                    case .failed, .cancelled: finish(nil)
                    default: break
                    }
                }
                conn.start(queue: q)
                q.asyncAfter(deadline: .now() + timeout) { finish(nil) }
            }
        } onCancel: { q.async { finish(nil) } }
    }
}

/// A flag set and read on one dispatch queue.
final class QueueFlag: @unchecked Sendable {
    var on = false
}

/// A DNS A query straight to a public resolver (around a proxy app's
/// fake-IP DNS).
enum DNS {
    static func queryA(_ name: String, server: String, via: NWInterface?) async -> UDPExchange.Outcome<[String]> {
        guard let (req, id) = request(name) else { return UDPExchange.Outcome() }
        return await UDPExchange.run(host: server, port: 53, via: via, request: req, timeout: 1.5) { parseA($0, id: id) }
    }

    static func request(_ name: String) -> (Data, UInt16)? {
        let id = UInt16.random(in: 0...UInt16.max)
        var d = Data([UInt8(id >> 8), UInt8(id & 0xff), 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0])
        for label in name.split(separator: ".") {
            let b = Array(label.utf8)
            guard !b.isEmpty, b.count < 64 else { return nil }
            d.append(UInt8(b.count))
            d.append(contentsOf: b)
        }
        d.append(contentsOf: [0, 0, 1, 0, 1])
        return (d, id)
    }

    /// The IPv4 addresses of an answer to query id (nil if it is not one).
    static func parseA(_ data: Data, id: UInt16) -> [String]? {
        let b = [UInt8](data)
        guard b.count >= 12, UInt16(b[0]) << 8 | UInt16(b[1]) == id, b[2] & 0x80 != 0 else { return nil }
        let qd = Int(b[4]) << 8 | Int(b[5]), an = Int(b[6]) << 8 | Int(b[7])
        var i = 12
        func skipName() -> Bool {
            while i < b.count {
                let l = Int(b[i])
                if l == 0 { i += 1; return true }
                if l & 0xC0 == 0xC0 { i += 2; return i <= b.count }
                i += 1 + l
            }
            return false
        }
        for _ in 0..<qd {
            guard skipName(), i + 4 <= b.count else { return nil }
            i += 4
        }
        var out: [String] = []
        for _ in 0..<an {
            guard skipName(), i + 10 <= b.count else { break }
            let typ = Int(b[i]) << 8 | Int(b[i + 1])
            let len = Int(b[i + 8]) << 8 | Int(b[i + 9])
            i += 10
            guard i + len <= b.count else { break }
            if typ == 1, len == 4 { out.append(b[i..<i + 4].map(String.init).joined(separator: ".")) }
            i += len
        }
        return out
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
    static func list(on interface: NWInterface? = nil) -> (v4: [String], v6: [String]) {
        var v4: [String] = [], v6: [String] = []
        var ifap: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&ifap) == 0, let first = ifap else { return ([], []) }
        defer { freeifaddrs(ifap) }
        var p: UnsafeMutablePointer<ifaddrs>? = first
        while let ifa = p {
            p = ifa.pointee.ifa_next
            let flags = Int32(ifa.pointee.ifa_flags)
            let name = String(cString: ifa.pointee.ifa_name)
            guard flags & IFF_UP != 0, flags & IFF_LOOPBACK == 0, let sa = ifa.pointee.ifa_addr,
                  !TunnelName.contains(name), interface == nil || name == interface!.name else { continue }
            var buf = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
            switch Int32(sa.pointee.sa_family) {
            case AF_INET:
                sa.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { sin in
                    var a = sin.pointee.sin_addr
                    _ = inet_ntop(AF_INET, &a, &buf, socklen_t(INET6_ADDRSTRLEN))
                }
                let s = String(cString: buf)
                if !s.hasPrefix("169.254."), !FakeIP.contains(s), !v4.contains(s) { v4.append(s) }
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

/// Birthday-paradox UDP hole punching for symmetric NAT (NAT4) against a
/// desktop behind a restricted-cone NAT (NAT3): opens waves of lightweight
/// POSIX UDP sockets, sends the 24-byte probe packet (\0alcoveP + sid), and
/// returns the local port of the first socket that receives the desktop's
/// probe echo back, so QUICRace can immediately reuse that punched port.
enum BirthdayPunch {
    static let probeMagic = Data([0x00, 0x61, 0x6c, 0x63, 0x6f, 0x76, 0x65, 0x50])

    static func probePacket(sid: Data) -> Data { probeMagic + sid }

    static func isPublicIPv4(_ host: String) -> Bool {
        guard let v4 = IPv4Address(host), !FakeIP.contains(host) else { return false }
        let b = [UInt8](v4.rawValue)
        if b[0] == 0 || b[0] == 10 || b[0] == 127 || b[0] >= 224 { return false }
        if b[0] == 169 && b[1] == 254 { return false }
        if b[0] == 172 && (b[1] >= 16 && b[1] <= 31) { return false }
        if b[0] == 192 && b[1] == 168 { return false }
        if b[0] == 100 && (b[1] >= 64 && b[1] <= 127) { return false }
        return true
    }

    static func firstPublicIPv4(_ targets: [String]) -> (addr: String, host: String, port: UInt16)? {
        for addr in targets {
            guard let (host, port) = splitHostPort(addr), port > 0, isPublicIPv4(host) else { continue }
            return (addr, host, port)
        }
        return nil
    }

    /// Runs waves of UDP probes to (host, port) and returns the first local
    /// port whose NAT mapping received a matching probe echo back.
    static func findPort(host: String, port: UInt16, sid: Data, via: NWInterface? = nil,
                         waves: Int = 4, socketsPerWave: Int = 64, waveDuration: TimeInterval = 0.7) async -> UInt16? {
        guard let v4 = IPv4Address(host) else { return nil }
        let pkt = probePacket(sid: sid)
        let ifIndex = via.map { UInt32($0.index) }
        let addrBytes = [UInt8](v4.rawValue)
        let stop = AtomicStop()
        return await withTaskCancellationHandler {
            await withCheckedContinuation { (cont: CheckedContinuation<UInt16?, Never>) in
                DispatchQueue.global(qos: .userInitiated).async {
                    let found = runWaves(
                        addrBytes: addrBytes, port: port, pkt: pkt, ifIndex: ifIndex,
                        waves: waves, socketsPerWave: socketsPerWave, waveDuration: waveDuration, stop: stop)
                    cont.resume(returning: found)
                }
            }
        } onCancel: {
            stop.cancel()
        }
    }

    private final class AtomicStop: @unchecked Sendable {
        private let lock = NSLock()
        private var cancelled = false
        var isCancelled: Bool { lock.lock(); defer { lock.unlock() }; return cancelled }
        func cancel() { lock.lock(); cancelled = true; lock.unlock() }
    }

    private static func runWaves(addrBytes: [UInt8], port: UInt16, pkt: Data, ifIndex: UInt32?,
                                 waves: Int, socketsPerWave: Int, waveDuration: TimeInterval,
                                 stop: AtomicStop) -> UInt16? {
        var dst = sockaddr_in()
        dst.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        dst.sin_family = sa_family_t(AF_INET)
        dst.sin_port = port.bigEndian
        let ipVal = (UInt32(addrBytes[0]) << 24) | (UInt32(addrBytes[1]) << 16)
            | (UInt32(addrBytes[2]) << 8) | UInt32(addrBytes[3])
        dst.sin_addr = in_addr(s_addr: ipVal.bigEndian)

        for _ in 0..<waves {
            if stop.isCancelled { return nil }
            if let win = runOneWave(dst: dst, pkt: pkt, ifIndex: ifIndex,
                                    count: socketsPerWave, duration: waveDuration, stop: stop) {
                return win
            }
        }
        return nil
    }

    private static func runOneWave(dst: sockaddr_in, pkt: Data, ifIndex: UInt32?,
                                   count: Int, duration: TimeInterval, stop: AtomicStop) -> UInt16? {
        var dstAddr = dst
        var fds: [Int32] = []
        fds.reserveCapacity(count)
        defer { for fd in fds { Darwin.close(fd) } }

        for _ in 0..<count {
            let fd = Darwin.socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP)
            if fd < 0 { break }
            var one: Int32 = 1
            _ = setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, socklen_t(MemoryLayout<Int32>.size))
            _ = setsockopt(fd, SOL_SOCKET, SO_REUSEPORT, &one, socklen_t(MemoryLayout<Int32>.size))
            let flags = fcntl(fd, F_GETFL, 0)
            if flags >= 0 { _ = fcntl(fd, F_SETFL, flags | O_NONBLOCK) }
            if var idx = ifIndex, idx > 0 {
                _ = setsockopt(fd, IPPROTO_IP, IP_BOUND_IF, &idx, socklen_t(MemoryLayout<UInt32>.size))
            }
            var local = sockaddr_in()
            local.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            local.sin_family = sa_family_t(AF_INET)
            local.sin_port = 0
            local.sin_addr = in_addr(s_addr: INADDR_ANY)
            let bound = withUnsafePointer(to: &local) { ptr in
                ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                    Darwin.bind(fd, sa, socklen_t(MemoryLayout<sockaddr_in>.size))
                }
            }
            if bound != 0 {
                Darwin.close(fd)
                continue
            }
            fds.append(fd)
        }
        guard !fds.isEmpty else { return nil }

        let sendAll = {
            pkt.withUnsafeBytes { raw in
                guard let base = raw.baseAddress else { return }
                withUnsafePointer(to: &dstAddr) { dptr in
                    dptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                        let saLen = socklen_t(MemoryLayout<sockaddr_in>.size)
                        for fd in fds {
                            _ = Darwin.sendto(fd, base, pkt.count, 0, sa, saLen)
                        }
                    }
                }
            }
        }
        sendAll()

        var pfds = fds.map { pollfd(fd: $0, events: Int16(POLLIN), revents: 0) }
        var buf = [UInt8](repeating: 0, count: 64)
        let start = Date()
        let deadline = start.addingTimeInterval(duration)
        var resent = false

        while !stop.isCancelled && Date() < deadline {
            if !resent && Date().timeIntervalSince(start) >= 0.25 {
                resent = true
                sendAll()
            }
            for i in 0..<pfds.count { pfds[i].revents = 0 }
            let n = pfds.withUnsafeMutableBufferPointer { bp in
                Darwin.poll(bp.baseAddress, nfds_t(bp.count), 40)
            }
            if n <= 0 { continue }
            for i in 0..<pfds.count where (pfds[i].revents & Int16(POLLIN)) != 0 {
                let fd = pfds[i].fd
                let got = Darwin.recv(fd, &buf, buf.count, 0)
                if got == pkt.count && Data(buf[0..<got]) == pkt {
                    var sin = sockaddr_in()
                    var len = socklen_t(MemoryLayout<sockaddr_in>.size)
                    let ok = withUnsafeMutablePointer(to: &sin) { ptr in
                        ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                            Darwin.getsockname(fd, sa, &len)
                        }
                    }
                    if ok == 0 {
                        let localPort = UInt16(bigEndian: sin.sin_port)
                        if localPort > 0 { return localPort }
                    }
                }
            }
        }
        return nil
    }
}
