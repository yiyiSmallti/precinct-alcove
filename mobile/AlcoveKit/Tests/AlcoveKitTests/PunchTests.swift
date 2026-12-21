import CryptoKit
import Foundation
import XCTest
@testable import AlcoveKit

private func hex(_ s: String) -> Data {
    var d = Data()
    var i = s.startIndex
    while i < s.endIndex {
        let j = s.index(i, offsetBy: 2)
        d.append(UInt8(s[i..<j], radix: 16)!)
        i = j
    }
    return d
}

private func hexString(_ d: Data) -> String { d.map { String(format: "%02x", $0) }.joined() }

final class PunchTests: XCTestCase {
    /// services/signal/PROTOCOL.md §10: the phone derives, MACs and seals
    /// exactly as the service and the Go client.
    func testSignalVectors() throws {
        let seed = hex("0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20")
        let pub = try Curve25519.Signing.PrivateKey(rawRepresentation: seed).publicKey.rawRepresentation
        XCTAssertEqual(hexString(pub), "79b5562e8fe654f94078b112e8a98ba7901f853ae695bed7e0e3910bad049664")
        let k = Signal.Keys(desktopKey: pub)
        XCTAssertEqual(k.rid, "45bddbe59a62759eb793529c824578ad433a2d76bf89bb3b8b65e27b9cdc4859")
        XCTAssertEqual(hexString(k.authKey), "cfaa62b0983398fce8ef824df28a0dd02526bfe30bc586986b521230a8f24bc1")
        XCTAssertEqual(hexString(k.sealKey), "95717c0db647c83fbe8c37526790d429585b025cba7c3ee5b83b9c622b6c233b")
        let nonce = Data(repeating: 0xaa, count: 32)
        let sid = Data(repeating: 0x55, count: 16)
        XCTAssertEqual(hexString(k.proof(nonce: nonce, sid: sid)), "145f8ef4c9932b02fa6bea81054ac3ae8f982efe3a7ea1d2ed19f7c0caff80a4")

        let list = Signal.CandidateList(v: 1, ts: 1765324800, addrs: ["203.0.113.7:41641", "[2001:db8::7]:41641", "192.168.1.20:41641"])
        let sealed = try k.seal("offer", sid: sid, list: list, iv: Data(repeating: 0x0c, count: 12))
        XCTAssertEqual(sealed.base64EncodedString(),
                       "DAwMDAwMDAwMDAwMT/H3wYMVXIlFbL83SknhMMlZ2p+I0ERYS2wk0iedz3CCJeDgfm5XSkA3M22+INT0TnH6SIu0y9YluDaRUosr4C8/2NETjLgtX7/3TE50j46+PsBfaWTeNOGpnHILg1MlT/orz7SUA6OiDT4cxPLiVg==")

        let at = Date(timeIntervalSince1970: 1765324800 + 30)
        XCTAssertEqual(try k.open("offer", sid: sid, sealed: sealed, now: at), list)
        XCTAssertThrowsError(try k.open("answer", sid: sid, sealed: sealed, now: at), "an offer opened as an answer")
        XCTAssertThrowsError(try k.open("offer", sid: Data(repeating: 0x56, count: 16), sealed: sealed, now: at))
        XCTAssertThrowsError(try k.open("offer", sid: sid, sealed: sealed, now: Date(timeIntervalSince1970: 1765324800 + 121)), "stale")
        let other = Signal.Keys(desktopKey: Data(repeating: 7, count: 32))
        XCTAssertThrowsError(try other.open("offer", sid: sid, sealed: sealed, now: at))
    }

    func testAnswerWithNATRoundtrips() throws {
        let k = Signal.Keys(desktopKey: Data(repeating: 9, count: 32))
        let sid = E2EE.randomBytes(16)
        let list = Signal.CandidateList(v: 1, ts: Int64(Date().timeIntervalSince1970), addrs: ["198.51.100.4:29443"], nat: "symmetric")
        XCTAssertEqual(try k.open("answer", sid: sid, sealed: try k.seal("answer", sid: sid, list: list)), list)
        let nine = Signal.CandidateList(v: 1, ts: Int64(Date().timeIntervalSince1970), addrs: Array(repeating: "198.51.100.4:1", count: 9))
        XCTAssertThrowsError(try k.open("answer", sid: sid, sealed: try k.seal("answer", sid: sid, list: nine)))
    }

    func testEndpoint() {
        XCTAssertEqual(Signal.endpoint("wss://signal.precinct.cloud", rid: "r")?.absoluteString, "wss://signal.precinct.cloud/v1/phone?rid=r")
        XCTAssertEqual(Signal.endpoint("https://s.example.com/", rid: "r")?.absoluteString, "wss://s.example.com/v1/phone?rid=r")
        XCTAssertEqual(Signal.endpoint("ws://127.0.0.1:8787", rid: "r")?.absoluteString, "ws://127.0.0.1:8787/v1/phone?rid=r")
    }

    func testSTUNParse() {
        let (req, txid) = STUN.request()
        XCTAssertEqual(req.count, 20)
        // A Binding success with XOR-MAPPED-ADDRESS 203.0.113.9:40000.
        var resp = Data([0x01, 0x01, 0x00, 0x0c, 0x21, 0x12, 0xA4, 0x42]) + txid
        let port: UInt16 = 40000 ^ 0x2112
        let attr: [UInt8] = [0x00, 0x20, 0x00, 0x08, 0x00, 0x01, UInt8(port >> 8), UInt8(port & 0xff)]
        let ip: [UInt8] = [203, 0, 113, 9]
        let key: [UInt8] = [0x21, 0x12, 0xA4, 0x42]
        resp += Data(attr) + Data(zip(ip, key).map { $0 ^ $1 })
        XCTAssertEqual(STUN.parse(resp, txid: txid), "203.0.113.9:40000")
        XCTAssertNil(STUN.parse(resp, txid: E2EE.randomBytes(12)), "another transaction")
        XCTAssertNil(STUN.parse(req, txid: txid), "a request")
        for n in 0..<resp.count { _ = STUN.parse(resp.prefix(n), txid: txid) }
    }

    func testTargets() {
        XCTAssertTrue(Puncher.targetOK("203.0.113.9:29443"))
        XCTAssertTrue(Puncher.targetOK("[2001:db8::1]:29443"))
        XCTAssertTrue(Puncher.targetOK("127.0.0.1:5000"))
        for bad in ["0.0.0.0:1", "224.0.0.1:5", "255.255.255.255:9", "[ff02::1]:3", "[fe80::1]:4", "203.0.113.9:0", "nonsense"] {
            XCTAssertFalse(Puncher.targetOK(bad), bad)
        }
    }

    func testFailureWording() {
        XCTAssertEqual(PunchFailure.classify(local: "blocked", remote: "cone").kind, .blocked)
        XCTAssertEqual(PunchFailure.classify(local: nil, remote: "symmetric").kind, .symmetric)
        XCTAssertEqual(PunchFailure.classify(local: "symmetric", remote: nil).kind, .symmetric)
        XCTAssertEqual(PunchFailure.classify(local: "cone", remote: "cone").kind, .noAnswer)
        XCTAssertEqual(PunchFailure(.offline, deviceName: "书房的 Mac").errorDescription, "「书房的 Mac」现在不在线，或者没有打开「通过 Alcove 服务从外网连接」")
        XCTAssertTrue(PunchFailure(.unreachable).errorDescription!.contains("协调服务"))
    }

    /// Records saved before hole punching decode; the snapshot's settings
    /// turn it on and off.
    func testTrustedDesktopSignal() throws {
        let old = #"[{"deviceID":"d","deviceName":"Mac","publicKey":"AAAA","fingerprint":"f","safetyNumber":"s","directAddrs":["192.168.1.2:29443"],"pairedAt":"2026-12-01T00:00:00Z"}]"#
        let list = try TrustStore.decode(Data(old.utf8))
        XCTAssertNil(list[0].signalURL)
        XCTAssertFalse(list[0].reachableOutside)
        let on = DesktopSettings(raw: JSONValue.parse(Data(#"{"remote":{"punch":true}}"#.utf8))!)
        let d = list[0].withSignal(from: on)
        XCTAssertEqual(d.signalURL, Signal.defaultURL)
        XCTAssertTrue(d.reachableOutside)
        let custom = DesktopSettings(raw: JSONValue.parse(Data(#"{"remote":{"punch":true,"signalUrl":"wss://s.example.com"}}"#.utf8))!)
        XCTAssertEqual(d.withSignal(from: custom).signalURL, "wss://s.example.com")
        let off = DesktopSettings(raw: JSONValue.parse(Data(#"{"remote":{}}"#.utf8))!)
        XCTAssertNil(d.withSignal(from: off).signalURL)
    }

    func testInviteCarriesSignal() throws {
        let inv = #"{"v":1,"id":"d","name":"Mac","pub":"\#(Data(repeating: 1, count: 32).base64EncodedString())","tok":"t","sig":"wss://signal.precinct.cloud","exp":"2999-01-01T00:00:00Z"}"#
        let code = PairingInvite.prefix + Data(inv.utf8).base64EncodedString()
            .replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
        XCTAssertEqual(try PairingInvite.decode(code).sig, "wss://signal.precinct.cloud")
    }

    /// Proxy apps' fake IPs and VPN tunnels never become candidates or
    /// targets; a VPN that lets nothing around it gets its own message.
    func testFakeIPsAndVPN() {
        for a in ["198.18.0.1", "198.19.255.254", "28.3.4.5", "fdfe:dcba:9876::1", "::ffff:198.18.0.9"] {
            XCTAssertTrue(FakeIP.contains(a), a)
        }
        for a in ["198.17.0.1", "198.20.0.1", "192.168.1.5", "2001:db8::1", "29.0.0.1"] {
            XCTAssertFalse(FakeIP.contains(a), a)
        }
        XCTAssertFalse(Puncher.targetOK("198.18.0.202:3478"))
        XCTAssertTrue(Puncher.targetOK("203.0.113.5:3478"))
        XCTAssertTrue(TunnelName.contains("utun3") && TunnelName.contains("ipsec0"))
        XCTAssertFalse(TunnelName.contains("en0") || TunnelName.contains("pdp_ip0"))
        XCTAssertFalse(LocalAddrs.list().v4.contains { FakeIP.contains($0) })
        XCTAssertEqual(PunchFailure.classify(local: "blocked", remote: nil, vpnLocked: true).kind, .vpn)
        XCTAssertTrue(PunchFailure(.vpn).errorDescription!.contains("VPN"))
    }

    func testDNSParse() throws {
        let (req, id) = try XCTUnwrap(DNS.request("stun.cloudflare.com"))
        XCTAssertEqual(req.count, 12 + 1 + 4 + 1 + 10 + 1 + 3 + 1 + 4)
        // The question echoed, then one A answer with a compressed name.
        var resp = [UInt8](req)
        resp[2] = 0x81; resp[3] = 0x80; resp[7] = 1
        resp += [0xC0, 0x0C, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 162, 159, 207, 0]
        XCTAssertEqual(DNS.parseA(Data(resp), id: id), ["162.159.207.0"])
        XCTAssertNil(DNS.parseA(Data(resp), id: id &+ 1))
    }

    /// On a machine with a proxy in TUN mode (ALCOVE_LIVE_NET=1): DNS and
    /// STUN go around the tunnel and see real addresses.
    func testLiveAroundTunnel() async throws {
        try XCTSkipIf(ProcessInfo.processInfo.environment["ALCOVE_LIVE_NET"] == nil, "set ALCOVE_LIVE_NET=1")
        let path = await PathInfo.current()
        print("path: vpn \(path.vpn), physical \(String(describing: path.physical))")
        let sys = STUNProbe.resolveIPv4("stun.cloudflare.com")
        let dns = await STUNProbe.resolve("stun.cloudflare.com", via: path.physical)
        print("system resolver: \(sys); around the tunnel: \(dns)")
        XCTAssertFalse(dns.isEmpty)
        XCTAssertFalse(dns.contains { FakeIP.contains($0) })
        let sock = try XCTUnwrap(PunchSocket.open(via: path.physical))
        let t = Date()
        let r = await STUNProbe.run(sock, host: "stun.cloudflare.com", port: 3478, via: path.physical)
        print("live STUN took \(Int(Date().timeIntervalSince(t) * 1000)) ms, kind \(r.kind ?? "unknown")")
        await sock.close()
        print("STUN around the tunnel: \(r)")
        XCTAssertNotNil(r.mapped)
        XCTAssertFalse(FakeIP.contains(splitHostPort(r.mapped ?? "")?.0 ?? ""))
    }

    /// PROTOCOL.md §11: the relay proof; the join URL; limit messages.
    func testRelay() {
        var seed = Data()
        for i in 1...32 { seed.append(UInt8(i)) }
        let pub = try! Curve25519.Signing.PrivateKey(rawRepresentation: seed).publicKey.rawRepresentation
        let k = Signal.Keys(desktopKey: pub)
        let proof = k.relayProof(nonce: Data(repeating: 0xaa, count: 32)).map { String(format: "%02x", $0) }.joined()
        XCTAssertEqual(proof, "1a7f0a6cc20c26ba697feb31bccad9cb77781a8d0b7e0a845a3d3d49f28b89ce")
        let sid = String(repeating: "5", count: 32), tok = String(repeating: "a", count: 64)
        XCTAssertEqual(Signal.relayEndpoint("https://signal.example.com/", rid: k.rid, sid: sid, token: tok)?.absoluteString,
                       "wss://signal.example.com/v1/relay?rid=\(k.rid)&sid=\(sid)&token=\(tok)")
        XCTAssertTrue(Signal.isHex(sid, count: 32))
        XCTAssertFalse(Signal.isHex("5555", count: 32) || Signal.isHex(String(repeating: "G", count: 32), count: 32))
        XCTAssertTrue(RelayClosed(code: "quota").errorDescription!.contains("256 MB"))
        XCTAssertTrue(RelayClosed(code: "rate_limited").errorDescription!.contains("太快"))
        XCTAssertEqual(TransportKind.alcoveRelay("wss://x").label, "经 Alcove 中继（端到端加密）")
    }

    /// PROTOCOL.md §12: the account group's derivations, list proof and
    /// card; forged cards are refused.
    func testAccountGroup() throws {
        let k = AccountGroup.Keys(secret: Data(repeating: 0x42, count: 32))
        func hx(_ d: Data) -> String { d.map { String(format: "%02x", $0) }.joined() }
        XCTAssertEqual(k.gid, "fa842a9b657ac16e3783caea0a799378591c87148329120da2611a6c4717fc52")
        XCTAssertEqual(hx(k.groupKey), "46a5c777599b58c57e5cf4baab05349384adc187a85cc6ac660668d9daece472")
        XCTAssertEqual(hx(k.sealKey), "4985842dc1b1ede5b9cc47fc77093155338ca2a92da553a1fe213db20ec8535e")
        XCTAssertEqual(hx(k.listProof(nonce: Data(repeating: 0xaa, count: 32))), "7d70750c866e862336fc3d04a1c3da3eda60175fc1a0ca74c51044439476cb6e")
        let rid = "45bddbe59a62759eb793529c824578ad433a2d76bf89bb3b8b65e27b9cdc4859"
        let card = Data(base64Encoded: "DAwMDAwMDAwMDAwModbl8oy+n0LjlBVKZ3+Habr8zgQiaBIL4lDFFQWLU0/fTjDrB05lFBr7MhE4lRzuv/JbyECpqMX+zurpMWu0V/UWGpJ8se+6YrrTtlsOSUIXwjsnTKrPBSiGw5tMnGcMpYLx1OyB07p8Moga7xYCkMpznQNu98juwhLVwPtReVlx4O0fs0i/kotNPC2vk4TF3ZGPVv9QHuS3RkYU9wk=")!
        let m = try XCTUnwrap(k.openCard(rid: rid, sealed: card))
        XCTAssertEqual(m.name, "Studio Mac")
        XCTAssertEqual(m.deviceID, "3f2a9c1e5b7d40a8b6e1c2d3f4a5b6c7")
        // Moved to another rid, or opened under another secret: refused.
        XCTAssertNil(k.openCard(rid: String(repeating: "0", count: 64), sealed: card))
        XCTAssertNil(AccountGroup.Keys(secret: Data(repeating: 0x43, count: 32)).openCard(rid: rid, sealed: card))
        var bad = card; bad[bad.count - 1] ^= 1
        XCTAssertNil(k.openCard(rid: rid, sealed: bad))
        XCTAssertEqual(AccountGroup.endpoint("https://s.example.com/", gid: k.gid)?.absoluteString,
                       "wss://s.example.com/v1/group?gid=\(k.gid)")
    }

    /// The phone's account claim and account MAC match Go's
    /// auth.claimPayload and crypto.computeAccountMAC (vectors from Go).
    func testAccountClaim() throws {
        let key = try Curve25519.Signing.PrivateKey(rawRepresentation: Data(count: 32))
        let local = DeviceIdentity(deviceID: "ph0ne", deviceName: "p", signingKey: key)
        let akey = "905ebc8e3bae7b004dd036f344ed0bc7989a0e7d9c02e1b90cfc05f7fc570a7e"
        let v = AccountGrant.Voucher(accountKey: akey, deviceId: "ph0ne", devicePubKey: local.publicKey.base64EncodedString(),
                                     voucherId: "desk", voucherKey: "", issuedAt: "2025-12-10T08:00:00Z", signature: "")
        let g = AccountGrant(granted: true, provider: "github", issuer: "https://github.com", subject: "583231",
                             display: "u", accountKey: akey, secret: Data(count: 32), groupSecrets: [Data(count: 32)], voucher: v)
        let desk = TrustedDesktop(deviceID: "desk", deviceName: "Studio", publicKey: Data(count: 32), fingerprint: "",
                                  safetyNumber: "", directAddrs: [], relayAddr: nil, signalURL: "https://s.example.com",
                                  pairedAt: Date(), lastSeen: nil)
        let a = try XCTUnwrap(PhoneAccount(g, from: desk, local: local))
        XCTAssertEqual(a.signalURL, "https://s.example.com")
        // A grant made for another phone, or by another desktop, is refused.
        XCTAssertNil(PhoneAccount(g, from: desk, local: DeviceIdentity.generate(name: "x")))
        var other = desk; other.deviceID = "else"
        XCTAssertNil(PhoneAccount(g, from: other, local: local))

        let c = try AccountClaim.sign(a, local: local, at: Date(timeIntervalSince1970: 1765353600.7))
        XCTAssertEqual(c.issuedAt, "2025-12-10T08:00:00Z")
        let want = "alcove-claim-v1|github|https://github.com|583231|\(akey)|ph0ne|O2onvM62pC1io6jQKm8Nc2UyFXcd4kOmOsBIoYtZ2ik=|1765353600"
        let payload = AccountClaim.payload([a.provider, a.issuer, a.subject, a.accountKey, "ph0ne", c.devicePubKey], unix: 1765353600)
        XCTAssertEqual(String(decoding: payload, as: UTF8.self), want)
        XCTAssertTrue(key.publicKey.isValidSignature(try XCTUnwrap(Data(base64Encoded: c.signature)), for: payload))
        // Go's own signature over the same payload verifies too.
        XCTAssertTrue(key.publicKey.isValidSignature(Data(base64Encoded: "TuTkDKeNp2buguvSKjnqpA6ZlIg+Z9TvrMgXZk/mI8BYdgZt2iKWYKq1LTJUseeR+zn5USJR1eoeuOpmxMToBA==")!, for: payload))
        let v2 = AccountClaim.payload(["github", "https://a|b", "583231", "ea24bd66a4565360434e0241ceb5a4d297c03f3ac3a26cffcf204ff2f499fa6c", "ph0ne", c.devicePubKey], unix: 1765353600)
        XCTAssertEqual(String(decoding: v2, as: UTF8.self),
                       "alcove-claim-v2|6:github11:https://a|b6:58323164:ea24bd66a4565360434e0241ceb5a4d297c03f3ac3a26cffcf204ff2f499fa6c5:ph0ne44:O2onvM62pC1io6jQKm8Nc2UyFXcd4kOmOsBIoYtZ2ik=1765353600")
        XCTAssertEqual(E2EE.accountMAC(Data(count: 32), role: "client", transcript: Data([1, 2, 3])).map { String(format: "%02x", $0) }.joined(),
                       "3556c70323e133b362e3c677d050faa56b638758ec7e718a0eb6feda733c1e8a")
        // The claim goes out as auth.SignedAccountClaim's JSON.
        let o = try XCTUnwrap(JSONSerialization.jsonObject(with: JSONEncoder().encode(c)) as? [String: Any])
        XCTAssertEqual(Set(o.keys), ["provider", "issuer", "subject", "display", "accountKey", "deviceId", "devicePubKey", "issuedAt", "signature", "voucher"])
    }

    func testSnapshotBotsAndBotMessagePush() throws {
        let snapJSON = #"{"device":{"deviceId":"d1","deviceName":"Mac"},"role":"full","workspaces":[],"tasks":{},"bots":[{"id":"b1","name":"研究助手","signature":"帮我查资料","avatar":"🔍","source":"self","home":"d1","status":"online"}]}"#
        let snap = try GoJSON.decoder.decode(RemoteSnapshot.self, from: Data(snapJSON.utf8))
        XCTAssertEqual(snap.bots.count, 1)
        XCTAssertEqual(snap.bots[0].id, "b1")
        XCTAssertEqual(snap.bots[0].name, "研究助手")
        XCTAssertEqual(snap.bots[0].avatar, "🔍")

        // Backwards compatible when an older desktop omits bots.
        let oldJSON = #"{"device":{"deviceId":"d1","deviceName":"Mac"},"role":"full","workspaces":[],"tasks":{}}"#
        let oldSnap = try GoJSON.decoder.decode(RemoteSnapshot.self, from: Data(oldJSON.utf8))
        XCTAssertTrue(oldSnap.bots.isEmpty)

        // Live botMessage notification over remote.event.
        let line = #"{"jsonrpc":"2.0","method":"remote.event","params":{"botId":"b1","home":"d1","botMessage":{"id":"m1","from":"bot","kind":"message","text":"收到","ts":"2026-12-10T18:00:00Z"}}}"#
        guard case .botMessage(let push)? = RemoteNotification.decode(method: RemoteMethod.notifyEvent, line: Data(line.utf8)) else {
            return XCTFail("expected .botMessage")
        }
        XCTAssertEqual(push.botID, "b1")
        XCTAssertEqual(push.message.id, "m1")
        XCTAssertEqual(push.message.from, "bot")
        XCTAssertEqual(push.message.text, "收到")
    }

    func testBirthdayPunchHelpersAndEcho() async throws {
        let sid = Data((0..<16).map { UInt8($0) })
        let pkt = BirthdayPunch.probePacket(sid: sid)
        XCTAssertEqual(pkt.count, 24)
        XCTAssertEqual(pkt.prefix(8), Data([0x00, 0x61, 0x6c, 0x63, 0x6f, 0x76, 0x65, 0x50]))

        XCTAssertTrue(BirthdayPunch.isPublicIPv4("116.178.11.227"))
        XCTAssertFalse(BirthdayPunch.isPublicIPv4("192.168.1.55"))
        XCTAssertFalse(BirthdayPunch.isPublicIPv4("10.0.0.1"))
        XCTAssertFalse(BirthdayPunch.isPublicIPv4("100.64.0.1"))
        XCTAssertFalse(BirthdayPunch.isPublicIPv4("198.18.0.1"))
        XCTAssertFalse(BirthdayPunch.isPublicIPv4("127.0.0.1"))

        let pub = BirthdayPunch.firstPublicIPv4(["192.168.1.55:29443", "116.178.11.227:13270"])
        XCTAssertEqual(pub?.addr, "116.178.11.227:13270")
        XCTAssertEqual(pub?.host, "116.178.11.227")
        XCTAssertEqual(pub?.port, 13270)

        // Start a local UDP responder that echoes the first probe packet back.
        let srv = Darwin.socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP)
        XCTAssertGreaterThanOrEqual(srv, 0)
        defer { Darwin.close(srv) }
        var local = sockaddr_in()
        local.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        local.sin_family = sa_family_t(AF_INET)
        local.sin_port = 0
        local.sin_addr = in_addr(s_addr: UInt32(0x7f000001).bigEndian)
        let bindOK = withUnsafePointer(to: &local) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                Darwin.bind(srv, sa, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        XCTAssertEqual(bindOK, 0)
        var boundLen = socklen_t(MemoryLayout<sockaddr_in>.size)
        _ = withUnsafeMutablePointer(to: &local) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                Darwin.getsockname(srv, sa, &boundLen)
            }
        }
        let srvPort = UInt16(bigEndian: local.sin_port)
        DispatchQueue.global().async {
            var buf = [UInt8](repeating: 0, count: 64)
            var from = sockaddr_in()
            var fromLen = socklen_t(MemoryLayout<sockaddr_in>.size)
            let n = withUnsafeMutablePointer(to: &from) { ptr in
                ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                    Darwin.recvfrom(srv, &buf, buf.count, 0, sa, &fromLen)
                }
            }
            if n > 0 {
                _ = withUnsafePointer(to: &from) { ptr in
                    ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                        Darwin.sendto(srv, &buf, n, 0, sa, fromLen)
                    }
                }
            }
        }
        let winPort = await BirthdayPunch.findPort(
            host: "127.0.0.1", port: srvPort, sid: sid, waves: 1, socketsPerWave: 8, waveDuration: 0.5)
        XCTAssertNotNil(winPort)
        XCTAssertGreaterThan(winPort ?? 0, 0)
    }

    /// Several peers talk to the one port at once, and the port is free for
    /// QUIC afterwards. (Through NWConnection, only the first got it.)
    func testPunchSocketSharesOnePort() async throws {
        let sock = try XCTUnwrap(PunchSocket.open(via: nil))
        let sid = Data((0..<16).map { UInt8($0 + 1) })
        let servers = try (0..<3).map { _ in try UDPServer() }
        // STUN in parallel: every server answers with the port it saw.
        async let a = sock.stunQuery("127.0.0.1", servers[0].port)
        async let b = sock.stunQuery("127.0.0.1", servers[1].port)
        let seen = await [a, b]
        XCTAssertEqual(seen, Array(repeating: "127.0.0.1:\(sock.port)", count: 2))

        // The first target never answers; a later one does.
        servers[0].silent = true
        servers[1].silent = true
        let ways = await sock.reach(servers.map { "127.0.0.1:\($0.port)" }, sid: sid, timeout: 5)
        XCTAssertEqual(ways, ["127.0.0.1:\(servers[2].port)"])

        // Nothing answers: empty at the timeout; cancelled: at once.
        servers[2].silent = true
        let target = "127.0.0.1:\(servers[0].port)"
        // A last echo from the successful punch can still be in flight.
        // Each new attempt has its own session id on the wire.
        let silentSID = Data(repeating: 0x42, count: 16)
        let none = await sock.reach([target], sid: silentSID, timeout: 0.3)
        XCTAssertEqual(none, [])
        let start = Date()
        let task = Task { await sock.reach([target], sid: sid, timeout: 30) }
        task.cancel()
        _ = await task.value
        XCTAssertLessThan(Date().timeIntervalSince(start), 10)

        await sock.close()
        let fd = Darwin.socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP)
        defer { Darwin.close(fd) }
        XCTAssertEqual(UDPServer.bind(fd, port: sock.port), 0, "the port is free after close")
    }

    /// A DNS or STUN query whose answer is not wanted any more ends at once
    /// rather than at its timeout, so the first resolver to answer decides.
    func testCancelledExchangeEndsAtOnce() async throws {
        let server = try UDPServer()
        server.silent = true
        let start = Date()
        let first: Int? = await withTaskGroup(of: Int?.self) { g in
            g.addTask {
                _ = await UDPExchange.run(host: "127.0.0.1", port: server.port, via: nil, request: Data([1]), timeout: 60) { _ in 1 }
                return nil
            }
            g.addTask { 2 }
            for await r in g { if let r { g.cancelAll(); return r } }
            return nil
        }
        XCTAssertEqual(first, 2)
        XCTAssertLessThan(Date().timeIntervalSince(start), 20)
    }

    func testLocalCursorNeedsDesktopAcknowledgement() throws {
        let request = ScreenStartRequest(localCursor: true)
        let encoded = try JSONEncoder().encode(request)
        XCTAssertEqual(try JSONDecoder().decode(ScreenStartRequest.self, from: encoded).localCursor, true)
        let old = #"{"displayId":1,"width":1280,"height":720,"fps":15,"videoCodec":"h264","permissions":{"accessibility":true,"screenRecording":true}}"#
        let response = try JSONDecoder().decode(ScreenStartResponse.self, from: Data(old.utf8))
        XCTAssertNil(response.localCursor)
        let current = old.dropLast() + #","localCursor":true}"#
        XCTAssertEqual(try JSONDecoder().decode(ScreenStartResponse.self, from: Data(current.utf8)).localCursor, true)
    }

    func testScreenTransportGuardAndPayloads() throws {
        XCTAssertTrue(TransportKind.direct("192.168.1.55:29443").isDirectOrPunched)
        XCTAssertTrue(TransportKind.punched("116.178.11.227:13270").isDirectOrPunched)
        XCTAssertFalse(TransportKind.relay("r.example.com:443").isDirectOrPunched)
        XCTAssertFalse(TransportKind.alcoveRelay("wss://signal.precinct.cloud").isDirectOrPunched)
        XCTAssertFalse(TransportKind.demo.isDirectOrPunched)

        let vJSON = #"{"jsonrpc":"2.0","method":"remote.screen.video","params":{"seq":1,"ptsUs":42000,"keyframe":true,"width":1920,"height":1080,"sps":"Z0IA","pps":"aM4=","data":"AAAAAmWI"}}"#
        guard case .screenVideo(let v) = RemoteNotification.decode(method: RemoteMethod.notifyScreenVideo, line: Data(vJSON.utf8)) else {
            return XCTFail("failed to decode screenVideo")
        }
        XCTAssertEqual(v.seq, 1)
        XCTAssertEqual(v.ptsUs, 42000)
        XCTAssertEqual(v.keyframe, true)
        XCTAssertEqual(v.width, 1920)
        XCTAssertEqual(v.height, 1080)

        let aJSON = #"{"jsonrpc":"2.0","method":"remote.screen.audio","params":{"seq":2,"ptsUs":42000,"sampleRate":48000,"channels":2,"data":"3q2+7w=="}}"#
        guard case .screenAudio(let a) = RemoteNotification.decode(method: RemoteMethod.notifyScreenAudio, line: Data(aJSON.utf8)) else {
            return XCTFail("failed to decode screenAudio")
        }
        XCTAssertEqual(a.seq, 2)
        XCTAssertEqual(a.sampleRate, 48000)
        XCTAssertEqual(a.channels, 2)
    }
}

/// A loopback UDP server: answers STUN Binding requests with the source it
/// saw and echoes anything else, unless silent.
private final class UDPServer: @unchecked Sendable {
    let port: UInt16
    private let fd: Int32
    private let lock = NSLock()
    private var quiet = false
    private let source: DispatchSourceRead

    var silent: Bool {
        get { lock.lock(); defer { lock.unlock() }; return quiet }
        set { lock.lock(); quiet = newValue; lock.unlock() }
    }

    static func bind(_ fd: Int32, port: UInt16) -> Int32 {
        var a = sockaddr_in()
        a.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        a.sin_family = sa_family_t(AF_INET)
        a.sin_port = port.bigEndian
        a.sin_addr = in_addr(s_addr: UInt32(0x7f000001).bigEndian)
        return withUnsafePointer(to: &a) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) }
        }
    }

    init() throws {
        let fd = Darwin.socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP)
        guard fd >= 0, Self.bind(fd, port: 0) == 0 else { throw AlcoveError.closed }
        var a = sockaddr_in()
        var len = socklen_t(MemoryLayout<sockaddr_in>.size)
        _ = withUnsafeMutablePointer(to: &a) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.getsockname(fd, $0, &len) }
        }
        self.fd = fd
        port = UInt16(bigEndian: a.sin_port)
        source = DispatchSource.makeReadSource(fileDescriptor: fd, queue: DispatchQueue(label: "test.udp"))
        source.setEventHandler { [weak self] in self?.answer() }
        source.setCancelHandler { Darwin.close(fd) }
        source.resume()
    }

    deinit { source.cancel() }

    private func answer() {
        var buf = [UInt8](repeating: 0, count: 1500)
        var from = sockaddr_in()
        var len = socklen_t(MemoryLayout<sockaddr_in>.size)
        let n = withUnsafeMutablePointer(to: &from) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.recvfrom(fd, &buf, buf.count, 0, $0, &len) }
        }
        guard n > 0, !silent else { return }
        var out = Array(buf[0..<n])
        if n == 20, out[0] == 0, out[1] == 1 {
            let p = UInt16(bigEndian: from.sin_port)
            let ip = withUnsafeBytes(of: from.sin_addr.s_addr) { Array($0) }
            out[0] = 1
            out[3] = 12
            out += [0, 1, 0, 8, 0, 1, UInt8(p >> 8), UInt8(p & 0xff)] + ip
        }
        _ = withUnsafePointer(to: &from) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.sendto(fd, out, out.count, 0, $0, len) }
        }
    }
}

extension PunchTests {
    func testLateWebRTCTimerCannotCloseOpenChannel() {
        let live = WebRTCSocket()
        live.handleOpen()
        live.expireOpen()
        XCTAssertFalse(live.isClosed)
        live.close()
        XCTAssertTrue(live.isClosed)
        let stalled = WebRTCSocket()
        stalled.expireOpen()
        stalled.handleOpen()
        XCTAssertTrue(stalled.isClosed)
    }

    func testPunchRaceDoesNotWaitForSlowLoser() async throws {
        let late = NWStream(webrtc: WebRTCSocket())
        let winner = NWStream(webrtc: WebRTCSocket())
        let (gate, start) = AsyncStream<Void>.makeStream()
        let result = try await Puncher.race([
            {
                start.yield()
                // Simulate a callback that returns a stream despite cancellation.
                try? await Task.sleep(for: .seconds(5))
                return ("late", late)
            },
            {
                for await _ in gate { break }
                return ("winner", winner)
            }
        ], timeout: 1)
        XCTAssertEqual(result.0, "winner")
        for _ in 0..<100 where !late.closed { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertTrue(late.closed)
        XCTAssertFalse(winner.closed)
        winner.close()
    }

    func testPunchRaceFailureAndDeadline() async throws {
        let result = try await Puncher.race([
            { throw AlcoveError.closed },
            { ("quic", NWStream(webrtc: WebRTCSocket())) }
        ], timeout: 1)
        XCTAssertEqual(result.0, "quic")
        result.1.close()
        do {
            _ = try await Puncher.race([{
                try await Task.sleep(for: .seconds(5))
                return ("late", NWStream(webrtc: WebRTCSocket()))
            }], timeout: 0.05)
            XCTFail("ignored punch deadline")
        } catch is PunchFailure { }
    }
}

extension PunchTests {
    func testTraversalCacheScope() {
        let cache = TraversalCache()
        let a = Data(repeating: 1, count: 32)
        let b = Data(repeating: 2, count: 32)
        cache.update(key: a, host: "203.0.113.10")
        XCTAssertEqual(cache.host(for: a), "203.0.113.10")
        XCTAssertNil(cache.host(for: b))
        for ip in ["127.0.0.1", "10.10.0.1", "100.64.1.1", "198.18.0.1", "host.example", "::1"] {
            cache.update(key: a, host: ip)
            XCTAssertNil(cache.host(for: a))
        }
    }

    func testTrickleOfferBeforeCandidates() async throws {
        let (socket, offer) = try await WebRTCSocket.startOffer(stunServer: "", trickle: true)
        defer { socket.close() }
        XCTAssertTrue(offer.contains("m=application"))
        XCTAssertFalse(offer.contains("a=candidate:"))
        XCTAssertFalse(offer.contains("a=end-of-candidates"))
    }
}
