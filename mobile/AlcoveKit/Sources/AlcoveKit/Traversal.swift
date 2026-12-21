import Foundation

/// Scope custom STUN to a paired desktop. Never put it in a log, invite,
/// shared preference, or user-visible transport address.
final class TraversalCache: @unchecked Sendable {
    static let shared = TraversalCache()
    private let lock = NSLock()
    private var hosts: [Data: (String, Date)] = [:]

    func update(key: Data, host: String?) {
        guard key.count == 32 else { return }
        lock.withLock {
            hosts[key] = host.flatMap { BirthdayPunch.isPublicIPv4($0) ? ($0, Date().addingTimeInterval(3600)) : nil }
        }
    }

    func host(for key: Data) -> String? {
        lock.withLock {
            guard let (host, until) = hosts[key], until > Date() else { return nil }
            return host
        }
    }
}

extension RemoteSession {
    /// No additional wait on the initial connection. Retries (including
    /// direct-only upgrades during screen sharing) reuse the learned host.
    func refreshTraversal() {
        struct Reply: Decodable { let stunIPv4: String? }
        Task { [weak self] in
            guard let self, let reply = try? await self.rpc.call("remote.ping", ["traversal": true],
                                                                 as: Reply.self, timeout: 4) else { return }
            TraversalCache.shared.update(key: self.peer.publicKey, host: reply.stunIPv4)
        }
    }
}
