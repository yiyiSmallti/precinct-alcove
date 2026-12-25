// swift-tools-version: 6.0
// AlcoveKit is the iOS app's client side of Alcove's multi-device protocol
// (alcove-e2ee/1 + alcove-remote/1). alcove-mobile-probe drives it from the
// command line so e2e/mobile_test.go can check it against a real Alcove core.
import PackageDescription

let package = Package(
    name: "AlcoveKit",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [
        .library(name: "AlcoveKit", targets: ["AlcoveKit"]),
        .library(name: "AlcoveShared", targets: ["AlcoveShared"]),
        .executable(name: "alcove-mobile-probe", targets: ["alcove-mobile-probe"]),
    ],
    dependencies: [
        .package(url: "https://github.com/HaishinKit/libdatachannel-xcframework.git", from: "0.25.0"),
    ],
    targets: [
        // What the notification and widget extensions need, without the
        // transports.
        .target(name: "AlcoveShared"),
        .target(
            name: "AlcoveKit",
            dependencies: [
                "AlcoveShared",
                .product(name: "libdatachannel", package: "libdatachannel-xcframework"),
            ]
        ),
        .executableTarget(name: "alcove-mobile-probe", dependencies: ["AlcoveKit"]),
        .testTarget(name: "AlcoveKitTests", dependencies: ["AlcoveKit"]),
    ],
    swiftLanguageModes: [.v5]
)
