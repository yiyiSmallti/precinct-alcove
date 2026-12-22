import Darwin
import Foundation
import Network

/// One local UDP port for a whole punch: the STUN queries and the probes go
/// out of it, and QUIC takes the port over once an address answered. Plain
/// POSIX sockets, because Network.framework refuses a second connection from
/// a local port already in use (EADDRINUSE) even with
/// allowLocalEndpointReuse: STUN servers asked in parallel, or addresses
/// raced, from one port through NWConnection leave only the first working.
final class PunchSocket: @unchecked Sendable {
    let port: UInt16

    /// Everything below is touched on queue only.
    private let queue = DispatchQueue(label: "alcove.punch.socket")
    private var v4: Int32 = -1
    private var v6: Int32 = -1
    /// Loopback has its own socket: one bound to an interface does not
    /// reach it.
    private var loop: Int32 = -1
    private var sources: [DispatchSourceRead] = []
    private var stun: [Data: @Sendable (String) -> Void] = [:]
    private var onProbe: (@Sendable (String) -> Void)?
    private var probe = Data()
    private var closed = false

    /// Binds a random free port, out of via when given (around a VPN or a
    /// proxy app's tunnel). Nil when no port could be bound.
    static func open(via: NWInterface?) -> PunchSocket? {
        for _ in 0..<8 {
            if let s = PunchSocket(port: UInt16.random(in: 49152...65000), via: via) { return s }
        }
        return nil
    }

    private init?(port: UInt16, via: NWInterface?) {
        self.port = port
        let index = via.map { UInt32($0.index) }
        v4 = Self.bound(AF_INET, port: port, loopback: false, index: index)
        guard v4 >= 0 else { return nil }
        // Either may be missing; the punch then goes without it.
        v6 = Self.bound(AF_INET6, port: port, loopback: false, index: index)
        loop = Self.bound(AF_INET, port: port, loopback: true, index: nil)
        for fd in [v4, v6, loop] where fd >= 0 {
            let src = DispatchSource.makeReadSource(fileDescriptor: fd, queue: queue)
            src.setEventHandler { [weak self] in self?.read(fd) }
            sources.append(src)
            src.resume()
        }
    }

    deinit {
        // Not closed by its owner: the descriptors go with the sources.
        guard !closed else { return }
        let fds = [v4, v6, loop].filter { $0 >= 0 }
        for (src, fd) in zip(sources, fds) {
            src.setCancelHandler { Darwin.close(fd) }
            src.cancel()
        }
    }

    private static func bound(_ family: Int32, port: UInt16, loopback: Bool, index: UInt32?) -> Int32 {
        let fd = Darwin.socket(family, SOCK_DGRAM, IPPROTO_UDP)
        guard fd >= 0 else { return -1 }
        var one: Int32 = 1
        let intLen = socklen_t(MemoryLayout<Int32>.size)
        // The loopback socket shares the port with the wildcard one.
        _ = setsockopt(fd, SOL_SOCKET, SO_REUSEPORT, &one, intLen)
        _ = fcntl(fd, F_SETFL, fcntl(fd, F_GETFL, 0) | O_NONBLOCK)
        if family == AF_INET6 { _ = setsockopt(fd, IPPROTO_IPV6, IPV6_V6ONLY, &one, intLen) }
        if var idx = index, idx > 0 {
            let (level, name) = family == AF_INET6 ? (IPPROTO_IPV6, IPV6_BOUND_IF) : (IPPROTO_IP, IP_BOUND_IF)
            guard setsockopt(fd, level, name, &idx, socklen_t(MemoryLayout<UInt32>.size)) == 0 else {
                Darwin.close(fd)
                return -1
            }
        }
        let host = family == AF_INET6 ? "::" : (loopback ? "127.0.0.1" : "0.0.0.0")
        guard let ok = withAddress(host, port, { Darwin.bind(fd, $0, $1) }), ok == 0 else {
            Darwin.close(fd)
            return -1
        }
        return fd
    }

    /// Calls body with host (an IP literal) and port as a sockaddr.
    private static func withAddress<R>(_ host: String, _ port: UInt16, _ body: (UnsafePointer<sockaddr>, socklen_t) -> R) -> R? {
        var a4 = sockaddr_in()
        if inet_pton(AF_INET, host, &a4.sin_addr) == 1 {
            a4.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            a4.sin_family = sa_family_t(AF_INET)
            a4.sin_port = port.bigEndian
            return withUnsafePointer(to: &a4) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { body($0, socklen_t(MemoryLayout<sockaddr_in>.size)) }
            }
        }
        var a6 = sockaddr_in6()
        if inet_pton(AF_INET6, host, &a6.sin6_addr) == 1 {
            a6.sin6_len = UInt8(MemoryLayout<sockaddr_in6>.size)
            a6.sin6_family = sa_family_t(AF_INET6)
            a6.sin6_port = port.bigEndian
            return withUnsafePointer(to: &a6) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { body($0, socklen_t(MemoryLayout<sockaddr_in6>.size)) }
            }
        }
        return nil
    }

    /// On queue. A send that fails is a lost packet like any other.
    private func send(_ data: Data, to host: String, _ port: UInt16) {
        guard !closed else { return }
        let fd = host.contains(":") ? v6 : (host.hasPrefix("127.") ? loop : v4)
        guard fd >= 0 else { return }
        data.withUnsafeBytes { raw in
            _ = Self.withAddress(host, port) { Darwin.sendto(fd, raw.baseAddress, raw.count, 0, $0, $1) }
        }
    }

    /// On queue: takes every packet waiting on fd.
    private func read(_ fd: Int32) {
        var buf = [UInt8](repeating: 0, count: 1500)
        while !closed {
            var from = sockaddr_storage()
            var len = socklen_t(MemoryLayout<sockaddr_storage>.size)
            let n = withUnsafeMutablePointer(to: &from) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.recvfrom(fd, &buf, buf.count, 0, $0, &len) }
            }
            if n < 0 {
                // An ICMP error for an earlier packet is not the end of it.
                if errno == EAGAIN || errno == EWOULDBLOCK || errno == EBADF { return }
                continue
            }
            let pkt = Data(buf[0..<n])
            if !probe.isEmpty, pkt == probe {
                if let a = Self.text(from) { onProbe?(a) }
            } else if n >= 20, let hook = stun[pkt.subdata(in: 8..<20)], let mapped = STUN.parse(pkt, txid: pkt.subdata(in: 8..<20)) {
                stun[pkt.subdata(in: 8..<20)] = nil
                hook(mapped)
            }
        }
    }

    private static func text(_ from: sockaddr_storage) -> String? {
        var from = from
        var host = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
        return withUnsafePointer(to: &from) { p -> String? in
            switch Int32(p.pointee.ss_family) {
            case AF_INET:
                return p.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { s -> String? in
                    var a = s.pointee.sin_addr
                    guard inet_ntop(AF_INET, &a, &host, socklen_t(host.count)) != nil else { return nil }
                    return "\(String(cString: host)):\(UInt16(bigEndian: s.pointee.sin_port))"
                }
            case AF_INET6:
                return p.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) { s -> String? in
                    var a = s.pointee.sin6_addr
                    guard inet_ntop(AF_INET6, &a, &host, socklen_t(host.count)) != nil else { return nil }
                    return "[\(String(cString: host))]:\(UInt16(bigEndian: s.pointee.sin6_port))"
                }
            default: return nil
            }
        }
    }

    /// Asks the STUN server at an IPv4 address for this port's external
    /// address, sending three times within timeout.
    func stunQuery(_ server: String, _ serverPort: UInt16, timeout: TimeInterval = 1.5) async -> String? {
        let (req, txid) = STUN.request()
        let box = Waiter<String?>()
        let finish: @Sendable (String?) -> Void = { [weak self] v in
            box.resume(v)
            self?.queue.async { self?.stun[txid] = nil }
        }
        return await withTaskCancellationHandler {
            await withCheckedContinuation { c in
                box.set(c)
                queue.async { [self] in
                    guard !closed else { finish(nil); return }
                    stun[txid] = { finish($0) }
                    for i in 0..<3 {
                        queue.asyncAfter(deadline: .now() + Double(i) * timeout / 3) { [weak self] in
                            guard let self, self.stun[txid] != nil else { return }
                            self.send(req, to: server, serverPort)
                        }
                    }
                    queue.asyncAfter(deadline: .now() + timeout) { finish(nil) }
                }
            }
        } onCancel: { finish(nil) }
    }

    /// Sends this punch's probe to every target each interval until timeout,
    /// and returns the addresses the desktop's own probes came from, the
    /// first to arrive first. After the first it listens a moment longer for
    /// another way in. A probe that arrives proves the way is open: the
    /// desktop only sends to us from a mapping it opened toward us. Empty
    /// when none came.
    func reach(_ targets: [String], sid: Data, timeout: TimeInterval, interval: TimeInterval = 0.1, linger: TimeInterval = 0.1) async -> [String] {
        let box = Waiter<[String]>()
        let found = Found()
        let finish: @Sendable () -> Void = { box.resume(found.list) }
        let pkt = BirthdayPunch.probePacket(sid: sid)
        let dsts = targets.compactMap { splitHostPort($0) }
        return await withTaskCancellationHandler {
            await withCheckedContinuation { c in
                box.set(c)
                queue.async { [self] in
                    guard !closed, !dsts.isEmpty else { finish(); return }
                    probe = pkt
                    onProbe = { [queue] addr in
                        guard Puncher.targetOK(addr), found.add(addr) else { return }
                        if found.list.count == 1 { queue.asyncAfter(deadline: .now() + linger) { finish() } }
                    }
                    let until = Date().addingTimeInterval(timeout)
                    @Sendable func tick() {
                        guard !closed, Date() < until, !box.done else { finish(); return }
                        for (h, p) in dsts { send(pkt, to: h, p) }
                        queue.asyncAfter(deadline: .now() + interval) { tick() }
                    }
                    tick()
                }
            }
        } onCancel: { finish() }
    }

    /// Closes the sockets and returns once the port is free for QUIC.
    func close() async {
        await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
            queue.async { [self] in
                guard !closed else { c.resume(); return }
                closed = true
                onProbe = nil
                let group = DispatchGroup()
                for (src, fd) in zip(sources, [v4, v6, loop].filter { $0 >= 0 }) {
                    group.enter()
                    src.setCancelHandler { Darwin.close(fd); group.leave() }
                    src.cancel()
                }
                sources = []
                group.notify(queue: queue) { c.resume() }
            }
        }
    }
}

/// The addresses probes came from, in order.
private final class Found: @unchecked Sendable {
    private let lock = NSLock()
    private var items: [String] = []
    var list: [String] { lock.lock(); defer { lock.unlock() }; return items }
    func add(_ a: String) -> Bool {
        lock.lock(); defer { lock.unlock() }
        guard !items.contains(a), items.count < Signal.maxAddrs else { return false }
        items.append(a)
        return true
    }
}

/// A continuation whose result may come before it is waited for (a task
/// cancelled before it started).
final class Waiter<T: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var cont: CheckedContinuation<T, Never>?
    private var value: T?

    var done: Bool { lock.lock(); defer { lock.unlock() }; return value != nil }

    func set(_ c: CheckedContinuation<T, Never>) {
        lock.lock()
        if let v = value { lock.unlock(); c.resume(returning: v); return }
        cont = c
        lock.unlock()
    }

    /// Only the first result counts.
    func resume(_ v: T) {
        lock.lock()
        guard value == nil else { lock.unlock(); return }
        value = v
        let c = cont
        cont = nil
        lock.unlock()
        c?.resume(returning: v)
    }
}
