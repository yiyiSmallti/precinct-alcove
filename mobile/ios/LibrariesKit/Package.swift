// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "LibrariesKit",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [
        .library(name: "LibrariesKit", targets: [
            "BorderBeamKit", "BotAvatarsKit", "DistortionWavesKit",
            "MetalFxKit", "VoiceGlowKit", "VoiceRingKit"
        ])
    ],
    targets: [
        .target(name: "BorderBeamKit", resources: [
            .copy("Resources/beam-spec.json"), .process("BeamShaders.metal")
        ]),
        .target(name: "BotAvatarsKit"),
        .target(name: "DistortionWavesKit", resources: [.process("DistortionWaveShaders.metal")]),
        .target(name: "MetalFxKit", resources: [.process("MetalFxShaders.metal")]),
        .target(name: "VoiceGlowKit", resources: [.process("VoiceGlowShaders.metal")]),
        .target(name: "VoiceCore", resources: [.process("Render/Refract.metal")]),
        .target(name: "VoiceRingKit", dependencies: ["VoiceCore"])
    ]
)
