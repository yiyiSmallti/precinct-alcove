import CryptoKit
import Foundation

/// Client side of alcove-e2ee/1 (internal/mesh/crypto/e2ee.go): an
/// ephemeral X25519 exchange authenticated by both devices' Ed25519 keys,
/// then AES-256-GCM frames with per-direction salts and counters. The phone
/// always dials and never runs the server side. It pairs with one-time
/// codes, or, once a desktop handed it the account, proves the account to
/// the account's other desktops (account claim, voucher and account MAC).
public enum E2EE {
    public static let protocolVersion = "alcove-e2ee/1"
    static let maxHandshakeFrame = 64 * 1024
    static let maxDataFrame = 16 * 1024 * 1024
    static let maxChunk = 32 * 1024

    struct Hello: Codable {
        var p: String
        var e: Data
        var n: Data
        /// The knock (client hello only): proves the phone knows the
        /// desktop's public key, which the desktop requires before it answers
        /// a connection from a public address. See knock(serverKey:eph:nonce:).
        var k: Data?
    }

    /// k = HMAC-SHA256(key = SHA256("alcove-knock/1" ‖ desktop Ed25519 public key),
    ///                 msg = phone ephemeral public key ‖ phone nonce),
    /// as crypto.KnockMAC in internal/mesh/crypto/e2ee.go.
    static func knock(serverKey: Data, eph: Data, nonce: Data) -> Data {
        let key = SymmetricKey(data: Data(SHA256.hash(data: Data("alcove-knock/1".utf8) + serverKey)))
        return Data(HMAC<SHA256>.authenticationCode(for: eph + nonce, using: key))
    }

    struct AuthPayload: Codable {
        var deviceId: String
        var deviceName: String?
        var pubKey: Data
        var sig: Data
        var pairToken: String?
        var directAddrs: [String]?
        var accountMac: Data?
        var claimFollows: Bool?
        /// Set by the phone: it only controls other devices and never accepts
        /// connections, so the desktop does not offer to switch to it.
        var controller: Bool?
    }

    /// ClientAuth as the phone sends it: AuthPayload plus its account claim.
    struct ClientAuth: Encodable {
        var deviceId: String
        var deviceName: String?
        var pubKey: Data
        var sig: Data
        var pairToken: String?
        var authClaim: AccountClaim?
        var accountMac: Data?
        var controller: Bool?
    }

    /// HMAC-SHA256(S, "alcove-acct-v1:" ‖ role ‖ ":" ‖ transcript), as
    /// computeAccountMAC in internal/mesh/crypto/e2ee.go.
    static func accountMAC(_ secret: Data, role: String, transcript: Data) -> Data {
        Data(HMAC<SHA256>.authenticationCode(for: Data("alcove-acct-v1:\(role):".utf8) + transcript, using: SymmetricKey(data: secret)))
    }

    struct Ack: Codable {
        var ok: Bool
        var error: String?
        var accountMac: Data?
        var claimWanted: Bool?
    }

    /// Runs the initiator side over a connected stream. expectID/expectKey
    /// pin the desktop the pairing code or the trust store named.
    static func handshake(
        stream: NWStream, reader: StreamReader, local: DeviceIdentity,
        pairToken: String?, expectID: String, expectKey: Data, account: PhoneAccount? = nil
    ) async throws -> SecureChannel {
        let eph = Curve25519.KeyAgreement.PrivateKey()
        let ephPub = eph.publicKey.rawRepresentation
        let nonce = randomBytes(32)
        let cHello = try JSONEncoder().encode(Hello(
            p: protocolVersion, e: ephPub, n: nonce,
            k: expectKey.count == 32 ? knock(serverKey: expectKey, eph: ephPub, nonce: nonce) : nil))
        try await stream.write(frame(cHello))

        let sHelloBytes = try await readFrame(reader, max: maxHandshakeFrame)
        let sHello: Hello
        do { sHello = try JSONDecoder().decode(Hello.self, from: sHelloBytes) } catch {
            throw AlcoveError.protocolError(String(localized: "对方的握手消息无法解析"))
        }
        guard sHello.p == protocolVersion, sHello.n.count == 32 else {
            throw AlcoveError.protocolError(String(localized: "对方的加密协议版本不兼容"))
        }
        let serverEph: Curve25519.KeyAgreement.PublicKey
        do { serverEph = try .init(rawRepresentation: sHello.e) } catch {
            throw AlcoveError.protocolError(String(localized: "对方的临时公钥无效"))
        }
        let shared = try eph.sharedSecretFromKeyAgreement(with: serverEph)
        let ikm = shared.withUnsafeBytes { SymmetricKey(data: Data($0)) }

        let transcript = transcriptHash(cHello, sHelloBytes)
        let hsC2S = derive(ikm, transcript, "alcove-e2ee/1/hs-c2s", 32)
        let hsS2C = derive(ikm, transcript, "alcove-e2ee/1/hs-s2c", 32)

        // ServerAuth: the desktop proves its key over this transcript.
        let sAuthEnc = try await readFrame(reader, max: maxHandshakeFrame)
        let sAuthPlain = try openHandshake(hsS2C, seq: 1, sAuthEnc, aad: transcript)
        let sAuth: AuthPayload
        do { sAuth = try JSONDecoder().decode(AuthPayload.self, from: sAuthPlain) } catch {
            throw AlcoveError.protocolError(String(localized: "对方的身份消息无法解析"))
        }
        guard !sAuth.deviceId.isEmpty, sAuth.pubKey.count == 32, sAuth.sig.count == 64 else {
            throw AlcoveError.protocolError(String(localized: "对方的身份消息不完整"))
        }
        let serverKey = try Curve25519.Signing.PublicKey(rawRepresentation: sAuth.pubKey)
        guard serverKey.isValidSignature(sAuth.sig, for: signInput("server", transcript)) else {
            throw AlcoveError.protocolError(String(localized: "对方的签名校验失败"))
        }
        guard sAuth.deviceId == expectID else {
            throw AlcoveError.protocolError(String(localized: "连上的不是这台电脑（设备 ID 不符）"))
        }
        guard sAuth.pubKey == expectKey else {
            throw AlcoveError.protocolError(String(localized: "电脑的公钥与配对时不符，可能被冒充，已断开"))
        }

        // ClientAuth.
        let sig = try local.signingKey.signature(for: signInput("client", transcript))
        let cAuth = ClientAuth(
            deviceId: local.deviceID, deviceName: local.deviceName, pubKey: local.publicKey, sig: sig,
            pairToken: pairToken?.isEmpty == false ? pairToken : nil,
            authClaim: try account.map { try AccountClaim.sign($0, local: local) },
            accountMac: account.map { accountMAC($0.secret, role: "client", transcript: transcript) },
            controller: true)
        let cAuthPlain = try JSONEncoder().encode(cAuth)
        try await stream.write(frame(sealHandshake(hsC2S, seq: 1, cAuthPlain, aad: transcript)))

        let ackEnc = try await readFrame(reader, max: maxHandshakeFrame)
        let ackPlain = try openHandshake(hsS2C, seq: 2, ackEnc, aad: transcript)
        guard let ack = try? JSONDecoder().decode(Ack.self, from: ackPlain) else {
            throw AlcoveError.protocolError(String(localized: "对方的确认消息无法解析"))
        }
        guard ack.ok else {
            throw AlcoveError.rejected(describeRejection(ack.error))
        }
        guard ack.claimWanted != true else {
            throw AlcoveError.protocolError(String(localized: "对方要求身份提供方的凭证，手机端不持有"))
        }
        // A desktop that accepted the phone on its account proof proves the
        // same secret back; a wrong proof means it is not the account's.
        if let account, let mac = ack.accountMac,
           mac != accountMAC(account.secret, role: "server", transcript: transcript) {
            throw AlcoveError.protocolError(String(localized: "对方没能证明是同一账号的电脑，已断开"))
        }

        let c2s = deriveBytes(ikm, transcript, "alcove-e2ee/1/app-c2s", 36)
        let s2c = deriveBytes(ikm, transcript, "alcove-e2ee/1/app-s2c", 36)
        let peer = RemotePeer(
            deviceID: sAuth.deviceId,
            deviceName: sAuth.deviceName ?? "",
            publicKey: sAuth.pubKey,
            fingerprint: Fingerprints.fingerprint(sAuth.pubKey),
            safetyNumber: Fingerprints.safetyNumber(local.publicKey, sAuth.pubKey),
            directAddrs: sAuth.directAddrs ?? [])
        return SecureChannel(
            stream: stream, reader: reader, peer: peer,
            writeKey: SymmetricKey(data: c2s.prefix(32)), writeSalt: c2s.subdata(in: 32..<36),
            readKey: SymmetricKey(data: s2c.prefix(32)), readSalt: s2c.subdata(in: 32..<36))
    }

    static func describeRejection(_ msg: String?) -> String {
        switch msg ?? "" {
        case "invalid or expired pairing token": return String(localized: "配对码已失效或已被使用，请在电脑上重新生成")
        case "device is not trusted": return String(localized: "这台电脑已不信任这部手机，请重新配对")
        case let m where m.contains("revoked"): return String(localized: "这部手机已被电脑移除，请重新配对")
        case let m where m.contains("public key does not match"): return String(localized: "手机的密钥与电脑记录的不符，请重新配对")
        case let m where m.contains("voucher from an untrusted"):
            return String(localized: "这台电脑还不信任把账号交给这部手机的那台电脑：先让两台电脑互相信任，或扫这台电脑的配对码")
        case let m where m.contains("account claim"):
            return String(localized: "这台电脑没认可这部手机的账号：确认两台电脑登录的是同一账号、信任口令相同，且开着「同账号自动信任」")
        case "": return String(localized: "未说明原因")
        case let m: return m
        }
    }

    static func transcriptHash(_ cHello: Data, _ sHello: Data) -> Data {
        var h = SHA256()
        h.update(data: Data(protocolVersion.utf8))
        h.update(data: Data([0]))
        h.update(data: cHello)
        h.update(data: Data([0]))
        h.update(data: sHello)
        return Data(h.finalize())
    }

    static func signInput(_ role: String, _ transcript: Data) -> Data {
        var d = Data("\(protocolVersion):\(role):".utf8)
        d.append(transcript)
        return d
    }

    static func derive(_ ikm: SymmetricKey, _ salt: Data, _ info: String, _ n: Int) -> SymmetricKey {
        HKDF<SHA256>.deriveKey(inputKeyMaterial: ikm, salt: salt, info: Data(info.utf8), outputByteCount: n)
    }

    static func deriveBytes(_ ikm: SymmetricKey, _ salt: Data, _ info: String, _ n: Int) -> Data {
        derive(ikm, salt, info, n).withUnsafeBytes { Data($0) }
    }

    static func handshakeNonce(_ seq: UInt64) throws -> AES.GCM.Nonce {
        var n = Data(count: 4)
        withUnsafeBytes(of: seq.bigEndian) { n.append(contentsOf: $0) }
        return try AES.GCM.Nonce(data: n)
    }

    static func sealHandshake(_ key: SymmetricKey, seq: UInt64, _ plain: Data, aad: Data) throws -> Data {
        let box = try AES.GCM.seal(plain, using: key, nonce: handshakeNonce(seq), authenticating: aad)
        return box.ciphertext + box.tag
    }

    static func openHandshake(_ key: SymmetricKey, seq: UInt64, _ ct: Data, aad: Data) throws -> Data {
        guard ct.count >= 16 else { throw AlcoveError.protocolError(String(localized: "握手消息过短")) }
        do {
            let box = try AES.GCM.SealedBox(nonce: handshakeNonce(seq), ciphertext: ct.prefix(ct.count - 16), tag: ct.suffix(16))
            return try AES.GCM.open(box, using: key, authenticating: aad)
        } catch {
            throw AlcoveError.protocolError(String(localized: "握手消息解密失败"))
        }
    }

    static func frame(_ payload: Data) -> Data {
        var d = Data(capacity: 4 + payload.count)
        withUnsafeBytes(of: UInt32(payload.count).bigEndian) { d.append(contentsOf: $0) }
        d.append(payload)
        return d
    }

    static func readFrame(_ r: StreamReader, max: Int) async throws -> Data {
        let hdr = try await r.readExact(4)
        let n = hdr.withUnsafeBytes { $0.loadUnaligned(as: UInt32.self) }.bigEndian
        guard Int(n) <= max else { throw AlcoveError.protocolError(String(localized: "帧长度 \(n) 超出上限")) }
        return try await r.readExact(Int(n))
    }

    static func randomBytes(_ n: Int) -> Data {
        var b = [UInt8](repeating: 0, count: n)
        _ = SecRandomCopyBytes(kSecRandomDefault, n, &b)
        return Data(b)
    }
}

/// The desktop as the handshake authenticated it.
public struct RemotePeer: Sendable, Equatable {
    public var deviceID: String
    public var deviceName: String
    public var publicKey: Data
    public var fingerprint: String
    public var safetyNumber: String
    public var directAddrs: [String]
}

/// An established alcove-e2ee/1 session: AES-256-GCM frames, nonce = 4-byte
/// salt + 8-byte big-endian counter per direction, no associated data.
final class SecureChannel: MessageChannel, @unchecked Sendable {
    let stream: NWStream
    let peer: RemotePeer
    private let reader: StreamReader
    private let writeKey: SymmetricKey
    private let writeSalt: Data
    private let readKey: SymmetricKey
    private let readSalt: Data
    private let writeLock = NSLock()
    private var writeSeq: UInt64 = 0
    private var readSeq: UInt64 = 0 // the single reader only

    init(stream: NWStream, reader: StreamReader, peer: RemotePeer,
         writeKey: SymmetricKey, writeSalt: Data, readKey: SymmetricKey, readSalt: Data) {
        self.stream = stream
        self.reader = reader
        self.peer = peer
        self.writeKey = writeKey
        self.writeSalt = writeSalt
        self.readKey = readKey
        self.readSalt = readSalt
    }

    private func nonce(_ salt: Data, _ seq: UInt64) throws -> AES.GCM.Nonce {
        var n = salt
        withUnsafeBytes(of: seq.bigEndian) { n.append(contentsOf: $0) }
        return try AES.GCM.Nonce(data: n)
    }

    /// Encrypts and enqueues p in frames of at most 32 KiB. Sealing and
    /// enqueueing happen under one lock, so frames leave in counter order.
    func send(_ p: Data) throws {
        writeLock.lock()
        defer { writeLock.unlock() }
        if stream.closed { throw AlcoveError.closed }
        var off = p.startIndex
        repeat {
            let end = min(off + E2EE.maxChunk, p.endIndex)
            let chunk = p.subdata(in: off..<end)
            let n = try nonce(writeSalt, writeSeq)
            // The counter is spent once used to seal, even if the frame
            // never fully leaves: reusing it would reuse the nonce.
            writeSeq += 1
            let box = try AES.GCM.seal(chunk, using: writeKey, nonce: n)
            stream.enqueue(E2EE.frame(box.ciphertext + box.tag))
            off = end
        } while off < p.endIndex
    }

    /// Reads and decrypts the next frame.
    func receive() async throws -> Data {
        let ct = try await E2EE.readFrame(reader, max: E2EE.maxDataFrame)
        guard ct.count >= 16 else { throw AlcoveError.protocolError(String(localized: "数据帧过短")) }
        let n = try nonce(readSalt, readSeq)
        let plain: Data
        do {
            let box = try AES.GCM.SealedBox(nonce: n, ciphertext: ct.prefix(ct.count - 16), tag: ct.suffix(16))
            plain = try AES.GCM.open(box, using: readKey)
        } catch {
            throw AlcoveError.protocolError(String(localized: "数据帧 \(readSeq) 解密失败"))
        }
        readSeq += 1
        return plain
    }

    func close() { stream.close() }
}
