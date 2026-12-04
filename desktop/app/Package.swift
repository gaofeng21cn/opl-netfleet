// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "OPLNetFleet",
    platforms: [
        .macOS(.v13)
    ],
    products: [
        .executable(name: "OPLNetFleet", targets: ["OPLNetFleet"])
    ],
    dependencies: [
        .package(url: "https://github.com/sparkle-project/Sparkle", from: "2.10.1"),
        .package(url: "https://github.com/gaofeng21cn/opl-mac-menubar-kit", from: "0.2.0")
    ],
    targets: [
        .executableTarget(
            name: "OPLNetFleet",
            dependencies: [
                .product(name: "Sparkle", package: "Sparkle"),
                .product(name: "OPLMacMenuBarKit", package: "opl-mac-menubar-kit")
            ],
            path: ".",
            exclude: [
                "Info.plist",
                ".gitignore",
            ],
            sources: [
                "AppUpdater.swift",
                "NativeSplitChrome.swift",
                "main.swift",
            ],
            linkerSettings: [
                .unsafeFlags([
                    "-Xlinker", "-rpath", "-Xlinker", "@executable_path/../Frameworks",
                ])
            ]
        )
    ]
)
