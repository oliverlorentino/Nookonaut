// swift-tools-version: 5.9
import PackageDescription

// The Xcode target compiles these same files. No Apple SDK needed for the core tests.
let package = Package(
    name: "NookCore",
    platforms: [.iOS(.v17), .macOS(.v13)],
    targets: [
        .target(name: "NookCore", path: "Nook/Core"),
        .testTarget(name: "NookCoreTests", dependencies: ["NookCore"], path: "Tests")
    ]
)
