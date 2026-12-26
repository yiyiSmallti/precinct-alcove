import Foundation

/// A reply with no tag means the owner removed the photo. Never restore
/// an image by the contact's name or ID alone.
struct ContactPhotos {
    private var byID: [String: BotSummary] = [:]

    init(_ contacts: [BotSummary]) {
        for b in contacts {
            guard let tag = b.avatarTag, !tag.isEmpty, let png = b.avatarPNG,
                  !png.isEmpty, png.utf8.count <= 56_000 else { continue }
            byID[b.id] = b
        }
    }

    var tags: [String: String] { byID.compactMapValues(\.avatarTag) }

    func restore(into contacts: inout [BotSummary]) {
        for i in contacts.indices where contacts[i].avatarPNG == nil {
            let b = contacts[i]
            if let cached = byID[b.id], cached.home == b.home, cached.avatarTag == b.avatarTag {
                contacts[i].avatarPNG = cached.avatarPNG
            }
        }
    }
}

extension BotSummary {
    /// The program is a badge, even if the owner chose a flat face or a photo.
    public var localAgentID: String? {
        guard source == "local-agent" else { return nil }
        if let avatar, avatar.hasPrefix("agent:"), avatar.count > 6 { return String(avatar.dropFirst(6)) }
        return id
    }

    public var portraitKey: String {
        if avatar == "bloub:plush/nexo" { return "bloub:plush/nexo" }
        if let face = StoneFace.parse(avatar) {
            if let avatar, avatar.hasPrefix(StoneFace.flatPrefix) { return avatar }
            return "plush:" + face.colour.rawValue
        }
        if id == butlerBotID { return "id:index" }
        if let localAgentID { return "agent:" + localAgentID }
        return "plush:" + StoneFace.forID(id).colour.rawValue
    }
}
