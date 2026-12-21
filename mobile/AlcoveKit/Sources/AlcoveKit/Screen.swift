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

public struct ScreenRelayOffer: Codable, Sendable, Equatable {
    public let address: String
    public let ticket: String

    var valid: Bool {
        guard let (host, port) = splitHostPort(address), address == "\(host):\(port)",
              BirthdayPunch.isPublicIPv4(host) else { return false }
        return ticket.utf8.count == 32 && ticket.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }
}

public struct ScreenListResponse: Codable, Sendable, Equatable {
    public var supported: Bool
    public var displays: [ScreenDisplay]
    public var permissions: ScreenPermissions
    public var reason: String?
    public var screenRelay: ScreenRelayOffer?
}

public struct ScreenStartRequest: Codable, Sendable, Equatable {
    public var displayId: UInt32?
    public var maxWidth: Int?
    public var fps: Int?
    public var bitrateKbps: Int?
    public var audio: Bool
    public var localCursor: Bool?

    public var frameFeedback: Bool?

    public static func interactive(displayID: UInt32?) -> ScreenStartRequest {
        var req = ScreenStartRequest(displayId: displayID, maxWidth: 1920, fps: 60, bitrateKbps: 4000, audio: true, localCursor: false)
        req.frameFeedback = true
        return req
    }

    public init(displayId: UInt32? = nil, maxWidth: Int? = 0, fps: Int? = 60, bitrateKbps: Int? = 0, audio: Bool = true, localCursor: Bool? = nil) {
        self.displayId = displayId
        self.maxWidth = maxWidth
        self.fps = fps
        self.bitrateKbps = bitrateKbps
        self.audio = audio
        self.localCursor = localCursor
    }
}

public struct ScreenStartResponse: Codable, Sendable, Equatable {
    public var displayId: UInt32
    public var width: Int
    public var height: Int
    public var fps: Int
    public var orderedInput: Bool?
    public var videoCodec: String
    public var localCursor: Bool?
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
    public var probeID: UInt64?
    public var roundTripMs: Int?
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
    var canStreamScreen: Bool { transport.isDirectOrPunched || isScreenRelay }

    private func requireScreenTransport() throws {
        guard canStreamScreen else {
            throw AlcoveError.refused(String(localized: "远程桌面需要直连、打洞或高速中继"))
        }
    }

    /// Sent by the reader, independent of the UI thread and the decoder.
    func acknowledgeFrame(_ id: UInt64) {
        guard canStreamScreen, id > 0 else { return }
        struct FrameAck: Encodable {
            let kind = "frameAck"
            let probeID: UInt64
        }
        rpc.notify(RemoteMethod.screenInput, FrameAck(probeID: id))
    }

    func screenList(allowFastRelay: Bool = false) async throws -> ScreenListResponse {
        if allowFastRelay && transport.isRelayed && !isScreenRelay {
            return try await rpc.call(RemoteMethod.screenList, ["wantScreenRelay": true], as: ScreenListResponse.self)
        }
        return try await rpc.call(RemoteMethod.screenList, RPCConnection.Empty(), as: ScreenListResponse.self)
    }

    func screenStart(_ req: ScreenStartRequest = ScreenStartRequest()) async throws -> ScreenStartResponse {
        try requireScreenTransport()
        return try await rpc.call(RemoteMethod.screenStart, req, as: ScreenStartResponse.self, timeout: isScreenRelay ? 8 : 30)
    }

    func screenStop() async throws {
        try requireScreenTransport()
        _ = try await rpc.call(RemoteMethod.screenStop, RPCConnection.Empty(), as: OKResponse.self)
    }

    func screenKeyframe() async throws {
        try requireScreenTransport()
        _ = try await rpc.call(RemoteMethod.screenKeyframe, RPCConnection.Empty(), as: OKResponse.self)
    }

    func screenInput(_ req: ScreenInputRequest) async throws {
        try requireScreenTransport()
        _ = try await rpc.call(RemoteMethod.screenInput, req, as: OKResponse.self)
    }
}

private struct OKResponse: Codable { var ok: Bool? }
