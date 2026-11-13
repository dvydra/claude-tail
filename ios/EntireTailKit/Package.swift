// swift-tools-version:6.0
import PackageDescription

let package = Package(
    name: "EntireTailKit",
    platforms: [.iOS(.v18), .macOS(.v15)],
    products: [
        .library(name: "EntireTailKit", targets: ["EntireTailKit"]),
    ],
    targets: [
        .target(name: "EntireTailKit"),
        .testTarget(name: "EntireTailKitTests", dependencies: ["EntireTailKit"]),
    ]
)
