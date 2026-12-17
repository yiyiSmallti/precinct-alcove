import Foundation
import Network

/// A compact, comparable view of the system's active network path.
/// Only fields that affect whether an existing connection is still valid
/// (connectivity, primary physical interface, and VPN state) are included,
/// so noisy `NWPathMonitor` updates on the same interface do not trigger
/// redundant reconnects.
public struct NetworkPathSnapshot: Equatable, Sendable {
    public enum InterfaceKind: String, Equatable, Sendable {
        case wifi
        case cellular
        case wired
        case other
        case none
    }

    public var satisfied: Bool
    public var interfaceKind: InterfaceKind
    public var interfaceName: String?
    public var usesVPN: Bool

    public init(satisfied: Bool, interfaceKind: InterfaceKind, interfaceName: String? = nil, usesVPN: Bool = false) {
        self.satisfied = satisfied
        self.interfaceKind = interfaceKind
        self.interfaceName = interfaceName
        self.usesVPN = usesVPN
    }

    public init(path: NWPath) {
        let isSatisfied = path.status == .satisfied
        let physical = path.availableInterfaces.first {
            [.wifi, .cellular, .wiredEthernet].contains($0.type)
        }
        let kind: InterfaceKind
        if !isSatisfied {
            kind = .none
        } else if let physical {
            switch physical.type {
            case .wifi: kind = .wifi
            case .cellular: kind = .cellular
            case .wiredEthernet: kind = .wired
            default: kind = .other
            }
        } else if path.usesInterfaceType(.wifi) {
            kind = .wifi
        } else if path.usesInterfaceType(.cellular) {
            kind = .cellular
        } else if path.usesInterfaceType(.wiredEthernet) {
            kind = .wired
        } else if path.usesInterfaceType(.other) {
            kind = .other
        } else {
            kind = .none
        }

        self.satisfied = isSatisfied
        self.interfaceKind = kind
        self.interfaceName = isSatisfied ? physical?.name : nil
        self.usesVPN = isSatisfied && path.usesInterfaceType(.other)
    }

    public var displayLabel: String {
        guard satisfied else { return String(localized: "无网络") }
        let base: String
        switch interfaceKind {
        case .wifi: base = "Wi-Fi"
        case .cellular: base = String(localized: "蜂窝数据")
        case .wired: base = String(localized: "有线网络")
        case .other: base = String(localized: "其他网络")
        case .none: base = String(localized: "未知网络")
        }
        var parts = [base]
        if let name = interfaceName, !name.isEmpty {
            parts[0] += " (\(name))"
        }
        if usesVPN {
            parts.append("VPN")
        }
        return parts.joined(separator: " · ")
    }
}

/// A meaningful transition between consecutive network path snapshots.
public enum NetworkPathChange: Equatable, Sendable {
    /// Initial baseline or an unchanged path.
    case none
    /// The device lost network connectivity.
    case lost
    /// Connectivity is available on a new path (e.g. Wi-Fi <-> cellular,
    /// offline -> online, interface change, or VPN toggle).
    case switched(NetworkPathSnapshot)
}

/// Deterministic state machine that filters redundant `NWPathMonitor` updates
/// and ignores the initial baseline snapshot.
public struct NetworkPathTracker: Sendable {
    public private(set) var current: NetworkPathSnapshot?

    public init() {}

    public mutating func update(_ next: NetworkPathSnapshot) -> NetworkPathChange {
        guard let previous = current else {
            current = next
            return .none
        }
        if previous == next {
            return .none
        }
        current = next
        return next.satisfied ? .switched(next) : .lost
    }
}

/// Watches `NWPathMonitor` for meaningful network changes (such as switching
/// between LAN Wi-Fi and cellular data) and notifies a callback.
public final class NetworkPathMonitor: @unchecked Sendable {
    private let queue = DispatchQueue(label: "alcove.network.monitor")
    private let lock = NSLock()
    private var monitor: NWPathMonitor?
    private var tracker = NetworkPathTracker()

    public init() {}

    deinit {
        stop()
    }

    public func start(
        onSnapshot: (@Sendable (NetworkPathSnapshot) -> Void)? = nil,
        onChange: @escaping @Sendable (NetworkPathChange) -> Void
    ) {
        lock.lock()
        if monitor != nil {
            lock.unlock()
            return
        }
        let m = NWPathMonitor()
        monitor = m
        tracker = NetworkPathTracker()
        lock.unlock()

        m.pathUpdateHandler = { [weak self] path in
            guard let self else { return }
            let snap = NetworkPathSnapshot(path: path)
            self.lock.lock()
            let change = self.tracker.update(snap)
            self.lock.unlock()
            onSnapshot?(snap)
            if change != .none {
                onChange(change)
            }
        }
        m.start(queue: queue)
    }

    public func stop() {
        lock.lock()
        let m = monitor
        monitor = nil
        lock.unlock()
        m?.cancel()
    }
}
