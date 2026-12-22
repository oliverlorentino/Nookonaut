import SwiftUI

struct Face: View {
    var mood: Mood
    var mouth: Double
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        TimelineView(.animation(minimumInterval: 1 / 30, paused: reduceMotion)) { clock in
            Canvas { context, size in
                let t = reduceMotion ? 0 : clock.date.timeIntervalSinceReferenceDate
                let pulse = sin(t * 2)
                let scale = min(size.width / 520, size.height / 278)
                context.translateBy(x: size.width / 2, y: size.height / 2)
                context.scaleBy(x: scale, y: scale)
                context.translateBy(x: 0, y: 3 * pulse)
                let ink = mood == .lowBattery ? Color.orange :
                    Color(red: 0.44, green: 0.97, blue: 0.92)
                func pill(_ x: Double, _ y: Double, _ w: Double, _ h: Double) -> Path {
                    Path(roundedRect: CGRect(x: x-w/2, y: y-h/2, width: w, height: h),
                         cornerRadius: min(w, h)/2)
                }
                func arc(_ x: Double, _ y: Double, _ w: Double, _ h: Double, _ weight: Double) {
                    var path = Path()
                    path.move(to: CGPoint(x: x-w/2, y: y))
                    path.addQuadCurve(to: CGPoint(x: x+w/2, y: y), control: CGPoint(x: x, y: y+h))
                    context.stroke(path, with: .color(ink), style: StrokeStyle(lineWidth: weight, lineCap: .round))
                }
                let phase = t.truncatingRemainder(dividingBy: 4.37)
                let blink = min(1, abs(phase - 2.2) * 10)
                let gaze = mood == .thinking ? 18 * sin(t * 3) : mood == .listening ? 0 : 8 * sin(t * 0.94)
                for side in [-1.0, 1.0] {
                    let x = 122 * side + gaze
                    let y = -20.0 + (mood == .curious ? 13 * side : mood == .thinking ? -17 : 0)
                    if mood == .happy || mood == .sleeping {
                        arc(x, y, 77, mood == .happy ? -68 : 26, 19)
                    } else {
                        let height = mood == .lowBattery ? 31.0 : mood == .surprised ? 128.0 :
                            mood == .listening ? 115.0 : mood == .thinking ? 67.0 : 92.0
                        let h = max(10, blink * height)
                        let eye = pill(x, y, 66, h)
                        context.drawLayer { layer in
                            layer.addFilter(.blur(radius: 22))
                            layer.fill(eye, with: .color(ink.opacity(0.35)))
                        }
                        context.fill(eye, with: .linearGradient(Gradient(colors: [.white, ink, ink.opacity(0.76)]),
                            startPoint: CGPoint(x: x, y: y-h/2), endPoint: CGPoint(x: x, y: y+h/2)))
                    }
                    if mood == .happy || mood == .listening || mood == .curious {
                        for i in 0...2 {
                            context.fill(pill(side * (132 + 12 * Double(i)), 64, 6, 14), with: .color(.pink.opacity(0.68)))
                        }
                    }
                }
                switch mood {
                case .speaking: context.fill(pill(0, 66, 53, 11 + mouth * 45), with: .color(ink))
                case .surprised: context.fill(pill(0, 65, 36, 44), with: .color(ink))
                case .thinking:
                    for i in -1...1 {
                        context.fill(pill(Double(i)*24, 66 + 5*sin(t*6+Double(i)), 10, 10), with: .color(ink))
                    }
                case .lowBattery, .sleeping: arc(0, 68, 43, 0, 10)
                default: arc(0, 55, mood == .happy ? 92 : 57, mood == .happy ? 55 : 29, 11)
                }
            }
        }
        .accessibilityHidden(true)
    }
}
