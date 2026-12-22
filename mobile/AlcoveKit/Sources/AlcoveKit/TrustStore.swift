import CryptoKit
import Foundation
import Security

/// Where the phone keeps what pairing gave it: its own Ed25519 key in the
/// Keychain (this device only, after first unlock) and the trusted desktops
/// as JSON next to the app's data.
public enum TrustStore {
    static let keyService = "com.precinct.alcove.mobile"
    static let keyAccount = "device-ed25519-key"

    public static func encode(_ list: [TrustedDesktop]) throws -> Data {
        try GoJSON.encoder.encode(list)
    }

    public static func decode(_ data: Data) throws -> [TrustedDesktop] {
        try GoJSON.decoder.decode([TrustedDesktop].self, from: data)
    }

    /// Loads the device key from the Keychain, creating it on first use.
    public static func loadOrCreateKey() throws -> Curve25519.Signing.PrivateKey {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keyService,
            kSecAttrAccount as String: keyAccount,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        if status == errSecSuccess, let data = item as? Data {
            return try Curve25519.Signing.PrivateKey(rawRepresentation: data)
        }
        guard status == errSecItemNotFound else {
            // Never replace a key we failed to read: that would silently
            // break every pairing.
            throw AlcoveError.protocolError(String(localized: "无法读取钥匙串中的设备密钥（\(status)）"))
        }
        let key = Curve25519.Signing.PrivateKey()
        let add: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keyService,
            kSecAttrAccount as String: keyAccount,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
            kSecValueData as String: key.rawRepresentation,
        ]
        let st = SecItemAdd(add as CFDictionary, nil)
        guard st == errSecSuccess else { throw AlcoveError.protocolError(String(localized: "无法把设备密钥存入钥匙串（\(st)）")) }
        return key
    }

    /// Removes the device key (used when the user resets the app's pairing).
    public static func deleteKey() {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keyService,
            kSecAttrAccount as String: keyAccount,
        ]
        SecItemDelete(query as CFDictionary)
    }
}
