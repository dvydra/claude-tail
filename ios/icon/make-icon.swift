// Draws Tail's app icon: a transcript being tailed. Dim lines of agent output,
// one purple line from you, and a green live line ending in a cursor block.
// Colours are the tokyo-night theme the app ships with.
//
//   swift ios/icon/make-icon.swift ios/App/Assets.xcassets/AppIcon.appiconset
//
// Writes icon.png (the normal icon) and icon-tinted.png (iOS 18's tinted
// appearance: greyscale on black, which the system colours).
import AppKit
import CoreGraphics

let size = 1024
let out = CommandLine.arguments.dropFirst().first ?? "."

func rgb(_ hex: UInt32, _ a: CGFloat = 1) -> CGColor {
    CGColor(srgbRed: CGFloat((hex >> 16) & 0xff) / 255, green: CGFloat((hex >> 8) & 0xff) / 255,
            blue: CGFloat(hex & 0xff) / 255, alpha: a)
}

struct Bar { let y: CGFloat; let width: CGFloat; let color: CGColor }

func draw(tinted: Bool) -> CGImage {
    let space = CGColorSpace(name: CGColorSpace.sRGB)!
    let ctx = CGContext(data: nil, width: size, height: size, bitsPerComponent: 8, bytesPerRow: 0,
                        space: space, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
    let s = CGFloat(size)

    // Background: a quiet vertical gradient (plain black when tinted).
    if tinted {
        ctx.setFillColor(rgb(0x000000))
        ctx.fill(CGRect(x: 0, y: 0, width: s, height: s))
    } else {
        let g = CGGradient(colorsSpace: space, colors: [rgb(0x24283b), rgb(0x16161e)] as CFArray, locations: [0, 1])!
        ctx.drawLinearGradient(g, start: CGPoint(x: 0, y: s), end: CGPoint(x: 0, y: 0), options: [])
    }

    let dim = tinted ? rgb(0xffffff, 0.35) : rgb(0x565f89)
    let you = tinted ? rgb(0xffffff, 0.7) : rgb(0xbb9af7)
    let live = tinted ? rgb(0xffffff) : rgb(0x9ece6a)

    // Lines from the top down (CG's origin is bottom-left).
    let left: CGFloat = 232, h: CGFloat = 64, r: CGFloat = 32
    let bars = [
        Bar(y: 716, width: 560, color: dim),
        Bar(y: 612, width: 420, color: dim),
        Bar(y: 508, width: 500, color: you),
        Bar(y: 404, width: 340, color: dim),
        Bar(y: 272, width: 300, color: live),
    ]
    for b in bars {
        ctx.setFillColor(b.color)
        ctx.addPath(CGPath(roundedRect: CGRect(x: left, y: b.y, width: b.width, height: h),
                           cornerWidth: r, cornerHeight: r, transform: nil))
        ctx.fillPath()
    }
    // The cursor: a taller block after the live line.
    ctx.setFillColor(live)
    ctx.addPath(CGPath(roundedRect: CGRect(x: left + 300 + 36, y: 272 - 28, width: 72, height: h + 56),
                       cornerWidth: 14, cornerHeight: 14, transform: nil))
    ctx.fillPath()
    return ctx.makeImage()!
}

func write(_ img: CGImage, _ name: String) {
    let rep = NSBitmapImageRep(cgImage: img)
    let url = URL(fileURLWithPath: out).appendingPathComponent(name)
    try! rep.representation(using: .png, properties: [:])!.write(to: url)
    print(url.path)
}

write(draw(tinted: false), "icon.png")
write(draw(tinted: true), "icon-tinted.png")
