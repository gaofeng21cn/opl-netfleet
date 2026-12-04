import AppKit
import Foundation

// Preserve canonical OPL 824/1024 (80.47%) optical grid 1:1 when the source PNG already carries transparent corners.
// Apply the standard 824/1024 squircle inset only if given a legacy full-bleed opaque image.
let arguments = CommandLine.arguments
let srcPath = arguments[1]
let dstPath = arguments[2]
let pixels = Int(arguments[3])!

guard let source = NSImage(contentsOfFile: srcPath),
      let srcCG = source.cgImage(forProposedRect: nil, context: nil, hints: nil) else {
    fatalError("Unable to load icon source: \(srcPath)")
}

func hasTransparentCorners(_ cg: CGImage) -> Bool {
    let w = cg.width, h = cg.height
    var buf = [UInt8](repeating: 0, count: w * h * 4)
    guard let ctx = CGContext(
        data: &buf, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4,
        space: CGColorSpaceCreateDeviceRGB(),
        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
    ) else { return false }
    ctx.draw(cg, in: CGRect(x: 0, y: 0, width: w, height: h))
    return buf[3] == 0 && buf[(w - 1) * 4 + 3] == 0 && buf[((h - 1) * w) * 4 + 3] == 0 && buf[(h * w - 1) * 4 + 3] == 0
}

let precomposed = hasTransparentCorners(srcCG)
let bitmap = NSBitmapImageRep(
    bitmapDataPlanes: nil, pixelsWide: pixels, pixelsHigh: pixels,
    bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
    isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0
)!
let context = NSGraphicsContext(bitmapImageRep: bitmap)!
NSGraphicsContext.saveGraphicsState()
NSGraphicsContext.current = context
context.imageInterpolation = .high
NSColor.clear.setFill()
NSRect(x: 0, y: 0, width: pixels, height: pixels).fill(using: .copy)

if precomposed {
    source.draw(in: NSRect(x: 0, y: 0, width: pixels, height: pixels),
                from: .zero, operation: .sourceOver, fraction: 1)
} else {
    let edge = CGFloat(pixels) * (824.0 / 1024.0)
    let inset = (CGFloat(pixels) - edge) / 2.0
    let tile = NSRect(x: inset, y: inset, width: edge, height: edge)
    NSBezierPath(roundedRect: tile, xRadius: edge * 0.225, yRadius: edge * 0.225).addClip()
    source.draw(in: tile, from: .zero, operation: .sourceOver, fraction: 1)
}

context.flushGraphics()
NSGraphicsContext.restoreGraphicsState()
try bitmap.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: dstPath))
