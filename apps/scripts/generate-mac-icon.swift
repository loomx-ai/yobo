import AppKit

let brand = URL(fileURLWithPath: #filePath)
    .deletingLastPathComponent()
    .appendingPathComponent("../../assets/brand").standardizedFileURL
let source = NSImage(contentsOf: brand.appendingPathComponent("yobo-logo.png"))!
let icon = NSBitmapImageRep(
    bitmapDataPlanes: nil, pixelsWide: 1024, pixelsHigh: 1024,
    bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
    isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0
)!
let context = NSGraphicsContext(bitmapImageRep: icon)!
NSGraphicsContext.saveGraphicsState()
NSGraphicsContext.current = context
context.imageInterpolation = .high
// Match the visible footprint of macOS icons within the full Dock image slot.
let tile = NSRect(x: 100, y: 100, width: 824, height: 824)
NSBezierPath(roundedRect: tile, xRadius: 185, yRadius: 185).addClip()
source.draw(in: tile)
NSGraphicsContext.restoreGraphicsState()

assert(icon.colorAt(x: 0, y: 512)!.alphaComponent == 0)
assert(icon.colorAt(x: 100, y: 100)!.alphaComponent == 0)
assert(icon.colorAt(x: 512, y: 512)!.alphaComponent == 1)
try icon.representation(using: .png, properties: [:])!
    .write(to: brand.appendingPathComponent("yobo-app-icon.png"))

let temp = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
let iconset = temp.appendingPathComponent("yobo.iconset")
try FileManager.default.createDirectory(at: iconset, withIntermediateDirectories: true)
defer { try? FileManager.default.removeItem(at: temp) }
for size in [16, 32, 128, 256, 512] {
    for scale in [1, 2] {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/sips")
        process.arguments = [
            "-z", String(size * scale), String(size * scale),
            brand.appendingPathComponent("yobo-app-icon.png").path,
            "--out", iconset.appendingPathComponent("icon_\(size)x\(size)\(scale == 2 ? "@2x" : "").png").path,
        ]
        process.standardOutput = FileHandle.nullDevice
        try process.run()
        process.waitUntilExit()
        precondition(process.terminationStatus == 0, "Icon resize failed")
    }
}
let process = Process()
process.executableURL = URL(fileURLWithPath: "/usr/bin/iconutil")
process.arguments = ["-c", "icns", iconset.path, "-o", brand.appendingPathComponent("yobo.icns").path]
try process.run()
process.waitUntilExit()
precondition(process.terminationStatus == 0, "ICNS generation failed")
print("Generated macOS icon with transparent padding and rounded corners")
