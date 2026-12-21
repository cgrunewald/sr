import AppKit
let n = 1024
let cs = CGColorSpace(name: CGColorSpace.sRGB)!
let ctx = CGContext(data: nil, width: n, height: n, bitsPerComponent: 8, bytesPerRow: 0, space: cs,
                    bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
func c(_ r: CGFloat, _ g: CGFloat, _ b: CGFloat) -> CGColor { CGColor(colorSpace: cs, components: [r/255, g/255, b/255, 1])! }
// Background: deep indigo to teal, top-left to bottom-right.
let bg = CGGradient(colorsSpace: cs, colors: [c(38, 30, 110), c(52, 92, 200), c(24, 170, 168)] as CFArray, locations: [0, 0.55, 1])!
ctx.drawLinearGradient(bg, start: CGPoint(x: 0, y: 1024), end: CGPoint(x: 1024, y: 0), options: [])
// Chat bubble with a tail at the bottom left.
let bubble = CGMutablePath()
let r = CGRect(x: 172, y: 300, width: 680, height: 500)
bubble.addRoundedRect(in: r, cornerWidth: 150, cornerHeight: 150)
let tail = CGMutablePath()
tail.move(to: CGPoint(x: 270, y: 330)); tail.addQuadCurve(to: CGPoint(x: 212, y: 178), control: CGPoint(x: 280, y: 230))
tail.addQuadCurve(to: CGPoint(x: 450, y: 302), control: CGPoint(x: 350, y: 200)); tail.closeSubpath()
ctx.setShadow(offset: CGSize(width: 0, height: -18), blur: 50, color: CGColor(colorSpace: cs, components: [0, 0, 0.15, 0.35]))
ctx.beginTransparencyLayer(auxiliaryInfo: nil)
ctx.setFillColor(c(255, 255, 255)); ctx.addPath(bubble); ctx.fillPath(); ctx.addPath(tail); ctx.fillPath()
ctx.endTransparencyLayer()
ctx.setShadow(offset: .zero, blur: 0, color: nil)
// Two opposing arrows: the session moving between accounts.
func arrow(y: CGFloat, from x0: CGFloat, to x1: CGFloat, color: CGColor) {
    let d: CGFloat = x1 > x0 ? 1 : -1
    ctx.setStrokeColor(color); ctx.setLineWidth(54); ctx.setLineCap(.round); ctx.setLineJoin(.round)
    ctx.move(to: CGPoint(x: x0, y: y)); ctx.addLine(to: CGPoint(x: x1, y: y)); ctx.strokePath()
    ctx.move(to: CGPoint(x: x1 - d * 86, y: y + 86)); ctx.addLine(to: CGPoint(x: x1, y: y)); ctx.addLine(to: CGPoint(x: x1 - d * 86, y: y - 86)); ctx.strokePath()
}
arrow(y: 640, from: 330, to: 694, color: c(52, 92, 200))
arrow(y: 460, from: 694, to: 330, color: c(24, 170, 168))
let rep = NSBitmapImageRep(cgImage: ctx.makeImage()!)
try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: CommandLine.arguments[1]))
