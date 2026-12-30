// Build the four bundled night palettes directly from the HopAxis vector
// mark in Axis.imageset/logo.svg. No network, input bitmap or external font.
// swift mobile/tools/RenderNightIcons.swift mobile/ios/Assets.xcassets
import Foundation
import CoreGraphics
import ImageIO
import UniformTypeIdentifiers

let root = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
let palettes: [(String, [UInt32])] = [
    ("GlacierNight", [0x124986, 0x0c2449, 0x071124, 0x72d2ff, 0xdaf7ff]),
    ("TideNight",    [0x006863, 0x053330, 0x031b23, 0x58f3d2, 0xd4fff8]),
    ("IrisNight",    [0x543b98, 0x2b1856, 0x100b26, 0xb595ff, 0xf3eaff]),
    ("CopperNight",  [0x864121, 0x432015, 0x24120f, 0xff995e, 0xffedd3])
]
let colorSpace = CGColorSpace(name: CGColorSpace.sRGB)!
func color(_ rgb: UInt32, _ alpha: CGFloat = 1) -> CGColor {
    CGColor(colorSpace: colorSpace, components: [CGFloat(rgb >> 16)/255, CGFloat(rgb >> 8 & 255)/255,
               CGFloat(rgb & 255)/255, alpha])!
}
for (name, p) in palettes {
    let ctx = CGContext(data: nil, width: 1024, height: 1024, bitsPerComponent: 8, bytesPerRow: 4096,
                        space: colorSpace, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
    ctx.translateBy(x: 0, y: 1024)
    ctx.scaleBy(x: 12.8, y: -12.8)
    let gradient = CGGradient(colorsSpace: colorSpace, colors: p.prefix(3).map { color($0) } as CFArray,
                              locations: [0,0.55,1])!
    ctx.drawLinearGradient(gradient, start: CGPoint(x: 12,y: 0), end: CGPoint(x: 56,y: 80),
                           options: [.drawsBeforeStartLocation, .drawsAfterEndLocation])
    let glow = CGGradient(colorsSpace: colorSpace, colors: [color(p[3],0.25), color(p[3],0)] as CFArray,
                          locations: [0,1])!
    ctx.drawRadialGradient(glow, startCenter: CGPoint(x: 63,y: 19), startRadius: 0,
                           endCenter: CGPoint(x: 63,y: 19), endRadius: 37, options: [])
    ctx.setLineWidth(6)
    ctx.setLineCap(.round)
    ctx.setLineJoin(.round)
    ctx.setStrokeColor(color(p[3],0.69))
    ctx.move(to: CGPoint(x: 19,y: 21))
    ctx.addLine(to: CGPoint(x: 22,y: 21))
    ctx.addCurve(to: CGPoint(x: 58,y: 59), control1: CGPoint(x: 39,y: 21), control2: CGPoint(x: 39,y: 59))
    ctx.addLine(to: CGPoint(x: 61,y: 59))
    ctx.strokePath()
    ctx.setStrokeColor(color(p[4]))
    ctx.move(to: CGPoint(x: 18,y: 59))
    ctx.addLine(to: CGPoint(x: 22,y: 59))
    ctx.addCurve(to: CGPoint(x: 58,y: 21), control1: CGPoint(x: 39,y: 59), control2: CGPoint(x: 39,y: 21))
    ctx.addLine(to: CGPoint(x: 62,y: 21))
    ctx.strokePath()
    ctx.setStrokeColor(color(0xffffff))
    ctx.addLines(between: [CGPoint(x:53,y:13),CGPoint(x:62,y:21),CGPoint(x:53,y:29)])
    ctx.strokePath()
    ctx.addLines(between: [CGPoint(x:27,y:51),CGPoint(x:18,y:59),CGPoint(x:27,y:67)])
    ctx.strokePath()
    let directory = root.appendingPathComponent(name + ".appiconset")
    try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
    let png = directory.appendingPathComponent(name+".png")
    let dest = CGImageDestinationCreateWithURL(png as CFURL, UTType.png.identifier as CFString, 1, nil)!
    CGImageDestinationAddImage(dest, ctx.makeImage()!, nil)
    precondition(CGImageDestinationFinalize(dest))
    let metadata = """
    {"images":[{"filename":"\(name).png","idiom":"universal","platform":"ios","size":"1024x1024"}],"info":{"author":"xcode","version":1}}

    """
    try metadata.write(to: directory.appendingPathComponent("Contents.json"), atomically: true, encoding: .utf8)
}
