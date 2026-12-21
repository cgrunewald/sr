// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "SRClient",
    platforms: [.iOS(.v16), .macOS(.v13), .tvOS(.v16), .watchOS(.v9), .visionOS(.v1)],
    products: [
        .library(name: "SRClient", targets: ["SRClient"]),
        .library(name: "SRChatUI", targets: ["SRChatUI"]),
    ],
    targets: [
        .target(name: "SRClient"),
        .target(name: "SRChatUI", dependencies: ["SRClient"]),
        .testTarget(name: "SRClientTests", dependencies: ["SRClient"]),
        .testTarget(name: "SRChatUITests", dependencies: ["SRChatUI", "SRClient"]),
    ]
)
