import Foundation

/// Only allow fixed labels into the on-device log. Underlying errors may
/// contain endpoint addresses, system messages or relay credentials.
public struct ConnectionIssue: Sendable, Equatable {
    public enum Phase { case dial, handshake, connected, networkLost }
    public let path: String?
    public let reason: String

    public init(_ error: Error?, phase: Phase, transport: TransportKind? = nil) {
        let relay = error as? RelayClosed
        if let transport { path = transport.label }
        else if relay != nil { path = TransportKind.alcoveRelay("").label }
        else if error is PunchFailure { path = TransportKind.punched("").label }
        else { path = nil }

        if phase == .networkLost { reason = "当前无网络连接" }
        else if case AlcoveError.rejected? = error { reason = "连接被拒绝" }
        else if case AlcoveError.timeout? = error { reason = phase == .handshake ? "加密握手超时" : "网络超时" }
        else if phase == .handshake { reason = "加密握手失败" }
        else if relay?.code == "timeout" { reason = "网络超时" }
        else if relay != nil { reason = "中继连接中断" }
        else if let punch = error as? PunchFailure {
            switch punch.kind {
            case .offline: reason = "电脑离线"
            case .unreachable: reason = "协调服务不可达"
            case .blocked: reason = "UDP 被阻止"
            case .vpn: reason = "VPN 阻止直连"
            case .symmetric: reason = "对称 NAT 无法打洞"
            case .noAnswer: reason = "电脑未响应"
            }
        } else if phase == .dial { reason = "无法连接电脑" }
        else { reason = "连接中断" }
    }

    public var message: String {
        [path, reason].compactMap { $0 }.map { NSLocalizedString($0, comment: "") }.joined(separator: " · ")
    }
}
