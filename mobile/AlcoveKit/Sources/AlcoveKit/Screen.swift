import Foundation

/// One display available for screen sharing on the connected desktop.
public struct ScreenDisplay: Codable, Sendable, Equatable, Identifiable {
    public var id: UInt32
    public var name: String
    public var width: Int
    public var height: Int
    public var main: Bool?
}

/// macOS Screen Recording and Accessibility permission state on the desktop.
public struct ScreenPermissions: Codable, Sendable, Equatable {
    public var screenRecording: Bool
    public var accessibility: Bool

    public init(screenRecording: Bool = false, accessibility: Bool = false) {
        self.screenRecording = screenRecording
        self.accessibility = accessibility
    }
}

public struct ScreenListResponse: Codable, Sendable, Equatable {
    public var supported: Bool
    public var displays: [ScreenDisplay]
    public var permissions: ScreenPermissions
    public var reason: String?
}

public struct ScreenStartRequest: Codable, Sendable, Equatable {
    public var displayId: UInt32?
    public var maxWidth: Int?
    public var fps: Int?
    public var bitrateKbps: Int?
    public var audio: Bool

    public init(displayId: UInt32? = nil, maxWidth: Int? = 0, fps: Int? = 60, bitrateKbps: Int? = 0, audio: Bool = true) {
        self.displayId = displayId
        self.maxWidth = maxWidth
        self.fps = fps
        self.bitrateKbps = bitrateKbps
        self.audio = audio
    }
}

public struct ScreenStartResponse: Codable, Sendable, Equatable {
    public var displayId: UInt32
    public var width: Int
    public var height: Int
    public var fps: Int
    public var videoCodec: String
    public var audioCodec: String?
    public var sampleRate: Int?
    public var channels: Int?
    public var permissions: ScreenPermissions
}

public struct ScreenInputRequest: Codable, Sendable, Equatable {
    public var kind: String
    public var x: Double?
    public var y: Double?
    public var deltaX: Double?
    public var deltaY: Double?
    public var keyCode: UInt16?
    public var modifiers: UInt32?
    public var text: String?

    public init(kind: String, x: Double? = nil, y: Double? = nil, deltaX: Double? = nil, deltaY: Double? = nil,
                keyCode: UInt16? = nil, modifiers: UInt32? = nil, text: String? = nil) {
        self.kind = kind
        self.x = x
        self.y = y
        self.deltaX = deltaX
        self.deltaY = deltaY
        self.keyCode = keyCode
        self.modifiers = modifiers
        self.text = text
    }
}

public struct ScreenVideoPush: Codable, Sendable {
    public var seq: UInt64
    public var ptsUs: Int64
    public var keyframe: Bool?
    public var width: Int?
    public var height: Int?
    public var sps: Data?
    public var pps: Data?
    public var data: Data
}

public struct ScreenAudioPush: Codable, Sendable {
    public var seq: UInt64
    public var ptsUs: Int64
    public var sampleRate: Int?
    public var channels: Int?
    public var data: Data
}

public struct ScreenStatePush: Codable, Sendable, Equatable {
    public var running: Bool
    public var error: String?
    public var permissions: ScreenPermissions?
}

public extension RemoteSession {
    /// Ensures the active transport is strictly direct or P2P-punched.
    /// Remote desktop never falls back to a relay.
    private func requireDirectTransport() throws {
        guard transport.isDirectOrPunched else {
            throw AlcoveError.refused(String(localized: "远程桌面仅支持直连（局域网或 P2P 打洞），不支持中继连接"))
        }
    }

    func screenList() async throws -> ScreenListResponse {
        try requireDirectTransport()
        return try await rpc.call(RemoteMethod.screenList, RPCConnection.Empty(), as: ScreenListResponse.self)
    }

    func screenStart(_ req: ScreenStartRequest = ScreenStartRequest()) async throws -> ScreenStartResponse {
        try requireDirectTransport()
        return try await rpc.call(RemoteMethod.screenStart, req, as: ScreenStartResponse.self)
    }

    func screenStop() async throws {
        try requireDirectTransport()
        _ = try await rpc.call(RemoteMethod.screenStop, RPCConnection.Empty(), as: OKResponse.self)
    }

    func screenKeyframe() async throws {
        try requireDirectTransport()
        _ = try await rpc.call(RemoteMethod.screenKeyframe, RPCConnection.Empty(), as: OKResponse.self)
    }

    func screenInput(_ req: ScreenInputRequest) async throws {
        try requireDirectTransport()
        _ = try await rpc.call(RemoteMethod.screenInput, req, as: OKResponse.self)
    }
}

private struct OKResponse: Codable { var ok: Bool? }
