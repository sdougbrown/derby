// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "RuneView",
    platforms: [
        .iOS(.v15),
    ],
    products: [
        .library(
            name: "RuneView",
            targets: ["RuneView"]
        ),
    ],
    targets: [
        .binaryTarget(
            name: "RuneViewBinary",
            path: "RuneView.xcframework"
        ),
        .target(
            name: "CRuneView",
            path: "Sources/CRuneView",
            publicHeadersPath: "include"
        ),
        .target(
            name: "RuneView",
            dependencies: ["CRuneView", "RuneViewBinary"],
            path: "Sources/RuneView",
            linkerSettings: [
                .linkedFramework("UIKit", .when(platforms: [.iOS])),
                .linkedFramework("UniformTypeIdentifiers", .when(platforms: [.iOS])),
                .linkedFramework("PhotosUI", .when(platforms: [.iOS])),
                .linkedFramework("QuartzCore", .when(platforms: [.iOS])),
                .linkedFramework("Metal", .when(platforms: [.iOS])),
                .linkedFramework("CoreText", .when(platforms: [.iOS])),
                .linkedFramework("CoreGraphics", .when(platforms: [.iOS])),
                .linkedFramework("CoreFoundation", .when(platforms: [.iOS])),
                .linkedFramework("Network", .when(platforms: [.iOS])),
            ]
        ),
        .testTarget(
            name: "RuneViewTests",
            dependencies: ["RuneView"],
            path: "Tests/RuneViewTests"
        ),
    ]
)
