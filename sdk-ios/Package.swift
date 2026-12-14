// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "InfoOverload",
    platforms: [.iOS(.v14), .macOS(.v12)],
    products: [
        .library(name: "InfoOverload", targets: ["InfoOverload"]),
    ],
    targets: [
        .target(name: "InfoOverload"),
        .testTarget(name: "InfoOverloadTests", dependencies: ["InfoOverload"]),
    ]
)
