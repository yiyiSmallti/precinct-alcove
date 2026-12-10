import CryptoKit
import Foundation

/// The account group (Go's group.go, services/signal/PROTOCOL.md §8): the
/// account's desktops list themselves under a group id derived from the
/// account secret, each with a card only the account's devices can open.
/// A device of the account lists the group and connects to a member as if
/// it had scanned its pairing code; the member still decides in the
/// handshake whether to trust it. The service is only a directory.
public enum AccountGroup {
    /// What the account secret S derives (§8.2).
    struct Keys {
        let gid: String
        let groupKey: Data
        let sealKey: Data

        init(secret: Data) {
            func h(_ name: String) -> Data { Data(SHA256.hash(data: Signal.label(name) + secret)) }
            gid = h("group").map { String(format: "%02x", $0) }.joined()
            groupKey = h("group-auth")
            sealKey = h("group-seal")
        }

        /// HMAC(groupKey, L("list") ‖ nonce).
        func listProof(nonce: Data) -> Data {
            Data(HMAC<SHA256>.authenticationCode(for: Signal.label("list") + nonce, using: SymmetricKey(data: groupKey)))
        }

        func aad(rid: String) -> Data { Signal.label("card") + Data(gid.utf8) + Data(rid.utf8) }

        /// Opens member rid's card; nil when it does not open, or when the
        /// key in it does not derive rid (a card moved to another member,
        /// sealed under another secret, or lying about its key).
        func openCard(rid: String, sealed: Data) -> Member? {
            guard sealed.count >= 28, sealed.count <= 512,
                  let box = try? AES.GCM.SealedBox(combined: sealed),
                  let plain = try? AES.GCM.open(box, using: SymmetricKey(data: sealKey), authenticating: aad(rid: rid)),
                  let o = try? JSONSerialization.jsonObject(with: plain) as? [String: Any],
                  o["v"] as? Int == 1,
                  let id = o["deviceId"] as? String, !id.isEmpty,
                  let pubB64 = o["pub"] as? String, let pub = Data(base64Encoded: pubB64), pub.count == 32,
                  Signal.Keys(desktopKey: pub).rid == rid else { return nil }
            return Member(deviceID: id, name: o["name"] as? String ?? "", publicKey: pub)
        }
    }

    /// A desktop of the account online now.
    public struct Member: Sendable, Equatable, Identifiable {
        public var deviceID: String
        public var name: String
        public var publicKey: Data
        public var id: String { deviceID }
    }

    /// "<base>/v1/group?gid=<gid>".
    static func endpoint(_ base: String, gid: String) -> URL? {
        guard let phone = Signal.endpoint(base, rid: "")?.absoluteString else { return nil }
        return URL(string: phone.replacingOccurrences(of: "/v1/phone?rid=", with: "/v1/group?gid=") + gid)
    }

    /// Lists the account's desktops online at the signaling service, in
    /// every group of secrets (current first; two while the email auth
    /// service rotates its key), merged by rid. Cards that do not open or
    /// do not match their rid are skipped, and so is selfKey's own entry.
    public static func list(signalURL: String, secrets: [Data], selfKey: Data? = nil) async throws -> [Member] {
        var seen = Set<String>()
        var out: [Member] = []
        for (i, secret) in secrets.enumerated() {
            let got: [(String, Member)]
            do { got = try await listOne(signalURL: signalURL, keys: Keys(secret: secret), selfKey: selfKey) } catch {
                if i == 0 { throw error }
                continue
            }
            for (rid, m) in got where seen.insert(rid).inserted { out.append(m) }
        }
        return out
    }

    static func listOne(signalURL: String, keys: Keys, selfKey: Data?) async throws -> [(String, Member)] {
        guard let url = endpoint(signalURL, gid: keys.gid) else { throw PunchFailure(.unreachable) }
        let ws = URLSession.shared.webSocketTask(with: url)
        ws.resume()
        defer { ws.cancel(with: .normalClosure, reason: nil) }
        let hello: Signal.Msg
        do { hello = try await Puncher.receive(ws, until: Date().addingTimeInterval(8)) } catch {
            throw PunchFailure(.unreachable)
        }
        guard hello.t == "hello", let nonce = hello.nonce, nonce.count == 32 else { throw PunchFailure(.unreachable) }
        let req = "{\"t\":\"list\",\"proof\":\"\(keys.listProof(nonce: nonce).base64EncodedString())\"}"
        do { try await ws.send(.string(req)) } catch { throw PunchFailure(.unreachable) }
        let reply: [String: Any]
        do { reply = try await RelayDialer.receiveObject(ws, until: Date().addingTimeInterval(10.5)) } catch {
            throw PunchFailure(.unreachable)
        }
        switch reply["t"] as? String {
        case "members": break
        case "error" where reply["code"] as? String == "unavailable": return []
        default: throw PunchFailure(.unreachable)
        }
        let selfRID = selfKey.map { Signal.Keys(desktopKey: $0).rid }
        var out: [(String, Member)] = []
        for m in reply["members"] as? [[String: Any]] ?? [] {
            guard let rid = m["rid"] as? String, rid != selfRID,
                  let b64 = m["card"] as? String, let card = Data(base64Encoded: b64),
                  let member = keys.openCard(rid: rid, sealed: card) else { continue }
            out.append((rid, member))
        }
        return out
    }
}
