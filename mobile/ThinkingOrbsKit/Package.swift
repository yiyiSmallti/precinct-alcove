// swift-tools-version: 5.9
// ThinkingOrbsKit draws the dotted thinking orbs the app shows while a turn
// works. Vendored from Libraries.dev (packages/thinking-orbs/ports/ios, MIT,
// see LICENSE); the upstream golden-vector tests are not carried over.
import PackageDescription

let package = Package(
    name: "ThinkingOrbsKit",
    platforms: [.iOS(.v15), .macOS(.v12)],
    products: [
        .library(name: "ThinkingOrbsKit", targets: ["ThinkingOrbsKit"])
    ],
    targets: [
        .target(name: "ThinkingOrbsKit")
    ]
)
