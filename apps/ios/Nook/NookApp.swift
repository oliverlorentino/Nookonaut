import SwiftUI
import AVFoundation

@main
struct NookApp: App {
    @StateObject private var robot = Robot()
    @Environment(\.scenePhase) private var phase
    var body: some Scene {
        WindowGroup {
            Console(robot: robot)
                .preferredColorScheme(.dark)
                .statusBarHidden()
                .onChange(of: phase, initial: true) { _, new in
                    if new == .active { robot.activate() }
                    else { robot.suspend() }
                }
                #if DEBUG && targetEnvironment(simulator)
                .task { await robot.runSimulatorCheck() }
                #endif
                .task {
                    while !Task.isCancelled {
                        robot.tick()
                        try? await Task.sleep(for: .milliseconds(250))
                    }
                }
                .onReceive(NotificationCenter.default.publisher(for: AVAudioSession.interruptionNotification)) { note in
                    if note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt == AVAudioSession.InterruptionType.began.rawValue {
                        robot.interruptAudio()
                    }
                }
        }
    }
}
