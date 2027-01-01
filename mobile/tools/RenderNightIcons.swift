// Build the eight bundled icon palettes directly from the HopAxis vector
// mark in Axis.imageset/logo.svg. No network, input bitmap or external font.
// swift mobile/tools/RenderNightIcons.swift mobile/ios/Assets.xcassets
import Foundation
import CoreGraphics
import ImageIO
import UniformTypeIdentifiers

let root = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
let palettes: [(String, [UInt32])] = [
    ("AppIcon",     [0x389cdb, 0x065597, 0x031b40, 0x5cffff, 0xffffff]),
    ("Tide",        [0x25b9a5, 0x006863, 0x003538, 0x88ffdf, 0xfffced]),
    ("Iris",        [0x9575f8, 0x58349f, 0x261545, 0xc7b0ff, 0xfffaff]),
    ("Copper",      [0xf59260, 0x9d4b28, 0x401912, 0xffb77f, 0xfff3df]),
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
// Read the two absolute paths used by the website. Fail visibly if the
// artwork starts using an SVG command that this small renderer cannot draw.
let svg = try String(contentsOf: root.appendingPathComponent("Axis.imageset/logo.svg"), encoding: .utf8)
func silhouette(_ id: String) -> CGPath {
    let element = svg.components(separatedBy: "<path id=\"\(id)\"").last!
    let data = element.components(separatedBy: " d=\"")[1].prefix { $0 != "\"" }
    var tokens = data.split(separator: " ").makeIterator()
    let path = CGMutablePath()
    func point() -> CGPoint {
        CGPoint(x: Double(tokens.next()!)!, y: Double(tokens.next()!)!)
    }
    while let token = tokens.next() {
        switch token {
        case "M": path.move(to: point())
        case "L": path.addLine(to: point())
        case "C":
            let first = point(), second = point(), end = point()
            path.addCurve(to: end, control1: first, control2: second)
        case "Z": path.closeSubpath()
        default: fatalError("Unsupported path command \(token)")
        }
    }
    return path
}
let swallow = silhouette("swallow"), shore = silhouette("shore")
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
    ctx.translateBy(x: 8, y: 8)
    ctx.scaleBy(x: 0.64, y: 0.64)
    let disc = CGRect(x: 0, y: 0, width: 100, height: 100)
    ctx.addEllipse(in: disc)
    ctx.clip()
    let sky = CGGradient(colorsSpace: colorSpace, colors: [color(p[3], 0.62), color(p[1], 0.35), color(p[2], 0.7)] as CFArray, locations: [0, 0.5, 1])!
    ctx.drawRadialGradient(sky, startCenter: CGPoint(x: 25, y: 0), startRadius: 0,
                           endCenter: CGPoint(x: 25, y: 0), endRadius: 107, options: [.drawsAfterEndLocation])
    ctx.setStrokeColor(color(p[3], 0.65))
    ctx.setLineWidth(1)
    ctx.strokeEllipse(in: disc)
    ctx.setFillColor(color(p[3]))
    ctx.fillEllipse(in: CGRect(x: 62.7, y: 10.7, width: 12.6, height: 12.6))
    ctx.addPath(shore)
    ctx.fillPath()
    ctx.addPath(swallow)
    ctx.clip()
    let ink = CGGradient(colorsSpace: colorSpace, colors: [color(p[4]), color(p[3])] as CFArray, locations: [0,1])!
    ctx.drawLinearGradient(ink, start: CGPoint(x: 50, y: 45), end: CGPoint(x: 50, y: 100),
                           options: [.drawsBeforeStartLocation, .drawsAfterEndLocation])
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
