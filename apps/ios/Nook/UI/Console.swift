import SwiftUI

struct Console: View {
    @ObservedObject var robot: Robot
    var body: some View {
        ZStack {
            RadialGradient(colors: [Color(red: 0.02, green: 0.11, blue: 0.15), .black],
                           center: .center, startRadius: 0, endRadius: 540)
                .ignoresSafeArea()
            Face(mood: robot.mood, mouth: robot.mouth)
                .padding(.vertical, 47)
                .contentShape(Rectangle())
                .onTapGesture { robot.preview() }
            VStack(spacing: 0) {
                HStack(spacing: 14) {
                    Image(systemName: "sparkles")
                        .foregroundStyle(.mint)
                    Text("NOOK · 01").font(.system(.callout, design: .rounded, weight: .bold)).tracking(2)
                    Text(robot.status)
                        .foregroundStyle(robot.pending || !robot.online ? Color.orange : Color.mint)
                        .padding(.horizontal, 12).padding(.vertical, 7)
                        .background(.white.opacity(0.07), in: Capsule())
                    Spacer()
                    if robot.online {
                        Text(robot.cloudActive ? "云端处理" : "本地处理").foregroundStyle(.secondary)
                    }
                    Image(systemName: robot.mic ? "mic.fill" : "mic.slash")
                        .foregroundStyle(robot.mic ? Color.mint : Color.secondary)
                        .accessibilityLabel(robot.mic ? "收音中" : "麦克风已关")
                    Image(systemName: robot.lens == .off ? "video.slash" : "video.fill")
                        .foregroundStyle(robot.lens == .off ? Color.secondary : Color.mint)
                        .accessibilityLabel(robot.lens.label)
                    Button(action: robot.openSettings) {
                        Image(systemName: "slider.horizontal.3")
                            .font(.title3).frame(width: 48, height: 48)
                            .background(.white.opacity(0.09), in: Circle())
                    }.accessibilityLabel("设置")
                }.font(.subheadline.weight(.medium))
                Spacer()
                HStack(spacing: 16) {
                    if robot.simulated {
                        Button("联调测试", action: robot.demo)
                            .buttonStyle(.bordered)
                            .disabled(robot.pending)
                    }
                    Text(robot.hint)
                        .foregroundStyle(robot.pending ? Color.orange : .white.opacity(0.9))
                        .font(.body.weight(.medium)).lineLimit(2).minimumScaleFactor(0.75)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .accessibilityLabel(robot.hint)
                    StopButton(robot: robot)
                }
            }.padding(.horizontal, 24).padding(.vertical, 12)
        }
        .tint(.mint)
        .sheet(isPresented: $robot.settings) { SettingsPanel(robot: robot) }
        .privacySensitive()
    }
}

struct StopButton: View {
    @ObservedObject var robot: Robot
    var body: some View {
        Button(action: robot.stop) {
            Label("停止", systemImage: "stop.fill")
                .font(.headline.bold()).foregroundStyle(.white)
                .padding(.horizontal, 20).frame(minHeight: 46)
                .background(Color(red: 0.83, green: 0.15, blue: 0.21), in: Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("stop")
    }
}

extension Lens {
    var label: String {
        switch self {
        case .off: return "关闭"
        case .front: return "前置交互"
        case .world: return "后置空间"
        }
    }
}
