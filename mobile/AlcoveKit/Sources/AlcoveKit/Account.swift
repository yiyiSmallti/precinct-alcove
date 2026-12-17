import CryptoKit
import Foundation
import Security

/// What a desktop hands this phone when the user gives it the account
/// ("把我的账号给这部手机", Go's mesh.AccountGrant): the account without any
/// identity provider token, the account secret S, and a voucher binding
/// this phone's key to the account, signed by that desktop.
public struct AccountGrant: Codable, Sendable, Equatable {
    public var granted: Bool
    public var reason: String?
    public var provider: String?
    public var issuer: String?
    public var subject: String?
    public var display: String?
    public var accountKey: String?
    /// The handshake's account proof secret.
    public var secret: Data?
    /// The account group's S values, current first (two while the email
    /// auth service rotates its key).
    public var groupSecrets: [Data]?
    public var voucher: Voucher?

    /// auth.AccountVoucher. Kept as received: the desktops that check it
    /// re-derive the signed bytes from these fields.
    public struct Voucher: Codable, Sendable, Equatable {
        public var accountKey: String
        public var deviceId: String
        public var devicePubKey: String
        public var voucherId: String
        public var voucherKey: String
        public var issuedAt: String
        public var signature: String
    }
}

/// The account this phone was handed, kept in the Keychain.
public struct PhoneAccount: Codable, Sendable, Equatable {
    public var provider: String
    public var issuer: String
    public var subject: String
    public var display: String
    public var accountKey: String
    public var secret: Data
    /// What the account's desktops list themselves under; see
    /// AccountGrant.groupSecrets.
    public var groupSecrets: [Data]
    public var voucher: AccountGrant.Voucher
    /// The desktop that handed it over, and the signaling service its
    /// group is listed at.
    public var grantedBy: String
    public var grantedByName: String
    public var signalURL: String?

    /// The account from a grant made for this phone; nil when the grant is
    /// incomplete or made for another device.
    public init?(_ g: AccountGrant, from desk: TrustedDesktop, local: DeviceIdentity) {
        guard g.granted, let provider = g.provider, let subject = g.subject, let key = g.accountKey,
              let secret = g.secret, secret.count == 32, let v = g.voucher,
              v.deviceId == local.deviceID, v.devicePubKey == local.publicKey.base64EncodedString(),
              v.accountKey == key, v.voucherId == desk.deviceID else { return nil }
        self.provider = provider
        issuer = g.issuer ?? ""
        self.subject = subject
        display = g.display ?? ""
        accountKey = key
        self.secret = secret
        groupSecrets = (g.groupSecrets ?? []).filter { $0.count == 32 }
        voucher = v
        grantedBy = desk.deviceID
        grantedByName = desk.deviceName
        signalURL = desk.signalURL
    }

    /// The label shown for the account: its display name, or its subject.
    public var label: String { display.isEmpty ? subject : display }
}

/// auth.SignedAccountClaim as the phone presents it: signed by the phone's
/// own key, with the voucher alongside.
struct AccountClaim: Codable, Equatable {
    var provider: String
    var issuer: String
    var subject: String
    var display: String
    var accountKey: String
    var deviceId: String
    var devicePubKey: String
    var issuedAt: String
    var signature: String
    var voucher: AccountGrant.Voucher?

    /// auth.claimPayload: the '|'-joined form when no field contains '|',
    /// otherwise the length-prefixed one.
    static func payload(_ fields: [String], unix: Int64) -> Data {
        if !fields.contains(where: { $0.contains("|") }) {
            return Data((["alcove-claim-v1"] + fields + [String(unix)]).joined(separator: "|").utf8)
        }
        var out = Data("alcove-claim-v2|".utf8)
        for f in fields { out += Data("\(f.utf8.count):\(f)".utf8) }
        out += Data(String(unix).utf8)
        return out
    }

    static func sign(_ a: PhoneAccount, local: DeviceIdentity, at date: Date = Date()) throws -> AccountClaim {
        let unix = Int64(date.timeIntervalSince1970.rounded(.down))
        let pub = local.publicKey.base64EncodedString()
        let fields = [a.provider, a.issuer, a.subject, a.accountKey, local.deviceID, pub]
        let sig = try local.signingKey.signature(for: payload(fields, unix: unix))
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return AccountClaim(
            provider: a.provider, issuer: a.issuer, subject: a.subject, display: a.display,
            accountKey: a.accountKey, deviceId: local.deviceID, devicePubKey: pub,
            issuedAt: f.string(from: Date(timeIntervalSince1970: TimeInterval(unix))),
            signature: sig.base64EncodedString(), voucher: a.voucher)
    }
}

extension TrustStore {
    static let accountKeychainAccount = "account-grant"

    /// The account this phone was handed, if any.
    public static func loadAccount() -> PhoneAccount? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keyService,
            kSecAttrAccount as String: accountKeychainAccount,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var item: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess, let data = item as? Data else { return nil }
        return try? JSONDecoder().decode(PhoneAccount.self, from: data)
    }

    /// Keeps the account (it holds the account secret) in the Keychain,
    /// this device only.
    public static func saveAccount(_ a: PhoneAccount) throws {
        let data = try JSONEncoder().encode(a)
        deleteAccount()
        let add: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keyService,
            kSecAttrAccount as String: accountKeychainAccount,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
            kSecValueData as String: data,
        ]
        let st = SecItemAdd(add as CFDictionary, nil)
        guard st == errSecSuccess else { throw AlcoveError.protocolError(String(localized: "无法把账号存入钥匙串（\(st)）")) }
    }

    public static func deleteAccount() {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keyService,
            kSecAttrAccount as String: accountKeychainAccount,
        ]
        SecItemDelete(query as CFDictionary)
    }
}

extension RemoteSession {
    /// Asks the desktop whether the user handed it this phone's account.
    /// A desktop too old to know the request answers "not granted".
    public func accountGrant() async throws -> AccountGrant {
        struct Empty: Encodable {}
        do {
            return try await rpc.call("mesh.accountGrant", Empty(), as: AccountGrant.self, timeout: 10)
        } catch AlcoveError.rpc(code: -32601, message: _) {
            return AccountGrant(granted: false, reason: String(localized: "这台电脑的 Alcove 版本太旧，先更新"))
        }
    }
}

extension Connector {
    /// Connects to a desktop of the account found in its group, proving the
    /// account in the handshake, and returns the trust record to keep. The
    /// desktop decides: it accepts the phone only if the desktop that
    /// vouched for it is one it trusts.
    public static func join(_ member: AccountGroup.Member, account: PhoneAccount, local: DeviceIdentity) async throws -> (TrustedDesktop, RemoteSession) {
        let session = try await open(
            local: local, deviceID: member.deviceID, deviceName: member.name, publicKey: member.publicKey,
            directAddrs: [], relayAddr: nil, signalURL: account.signalURL, pairToken: nil, account: account)
        let now = Date()
        let desk = TrustedDesktop(
            deviceID: session.peer.deviceID,
            deviceName: session.peer.deviceName.isEmpty ? member.name : session.peer.deviceName,
            publicKey: session.peer.publicKey,
            fingerprint: session.peer.fingerprint,
            safetyNumber: session.peer.safetyNumber,
            directAddrs: session.peer.directAddrs,
            relayAddr: nil,
            signalURL: account.signalURL,
            pairedAt: now, lastSeen: now)
        return (desk, session)
    }
}
