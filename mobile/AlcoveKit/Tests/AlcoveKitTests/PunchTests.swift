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
        XCTAssertEqual(PunchFailure(.offline, deviceName: "书房的 Mac").errorDescription, "「书房的 Mac」现在不在线，或者没有打开「通过 Cloudflare 打洞连接」")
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
}
