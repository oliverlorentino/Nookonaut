#if DEBUG && targetEnvironment(simulator)
import Foundation

extension Robot {
    // Enabled only by CI on a fresh simulator, using a loopback-only fixture.
    func runSimulatorCheck() async {
        guard let code = ProcessInfo.processInfo.environment["NOOK_SIM_CODE"] else { return }
        for _ in 0..<60 {
            if online { return }
            if await pair("ws://127.0.0.1:9443", key: code) { break }
            try? await Task.sleep(for: .milliseconds(250))
        }
        guard await waitFor({ self.online && self.simulated }) else { return }
        demo()
        guard await waitFor({ self.latency != nil }) else { return }
        stop()
        guard pending, await waitFor({ !self.pending && self.online && !self.moving }) else { return }
        let report = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("simulator-check.txt")
        try? "PASS".write(to: report, atomically: true, encoding: .utf8)
    }

    private func waitFor(_ predicate: () -> Bool) async -> Bool {
        for _ in 0..<100 {
            if predicate() { return true }
            try? await Task.sleep(for: .milliseconds(100))
        }
        return false
    }
}
#endif
