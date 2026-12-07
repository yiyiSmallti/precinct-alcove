import CryptoKit
import Foundation

/// This phone's device identity in the mesh: a random id, a display name and
/// a persistent Ed25519 key (the same roles as Alcove's identity package).
public struct DeviceIdentity: Sendable {
    public var deviceID: String
    public var deviceName: String
    public let signingKey: Curve25519.Signing.PrivateKey

    public init(deviceID: String, deviceName: String, signingKey: Curve25519.Signing.PrivateKey) {
        self.deviceID = deviceID
        self.deviceName = deviceName
        self.signingKey = signingKey
    }

    /// A new identity: 16 random bytes as hex, like Alcove's identity ids.
    public static func generate(name: String) -> DeviceIdentity {
        var raw = [UInt8](repeating: 0, count: 16)
        _ = SecRandomCopyBytes(kSecRandomDefault, raw.count, &raw)
        return DeviceIdentity(deviceID: hex(raw), deviceName: name, signingKey: Curve25519.Signing.PrivateKey())
    }

    public var publicKey: Data { signingKey.publicKey.rawRepresentation }
    public var fingerprint: String { Fingerprints.fingerprint(publicKey) }
}

/// Human-checkable codes derived from device keys, matching
/// identity.Fingerprint and identity.SafetyNumber on the desktop.
public enum Fingerprints {
    /// XXXX-XXXX-XXXX-XXXX from SHA-256 of the public key.
    public static func fingerprint(_ pub: Data) -> String {
        let h = hex(Array(SHA256.hash(data: pub).prefix(8))).uppercased()
        return group(h, size: 4)
    }

    /// The same 20 characters on both devices, whoever started the pairing.
    public static func safetyNumber(_ a: Data, _ b: Data) -> String {
        let (first, second) = a.lexicographicallyPrecedes(b) || a == b ? (a, b) : (b, a)
        var h = SHA256()
        h.update(data: Data("alcove-safety-v1:".utf8))
        h.update(data: first)
        h.update(data: second)
        let code = hex(Array(h.finalize().prefix(10))).uppercased()
        return group(code, size: 5)
    }

    private static func group(_ s: String, size: Int) -> String {
        var parts: [String] = []
        var i = s.startIndex
        while i < s.endIndex {
            let j = s.index(i, offsetBy: size, limitedBy: s.endIndex) ?? s.endIndex
            parts.append(String(s[i..<j]))
            i = j
        }
        return parts.joined(separator: "-")
    }
}

func hex<S: Sequence>(_ bytes: S) -> String where S.Element == UInt8 {
    bytes.map { String(format: "%02x", $0) }.joined()
}
