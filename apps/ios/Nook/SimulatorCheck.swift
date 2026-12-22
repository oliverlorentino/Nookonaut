#if DEBUG && targetEnvironment(simulator)
import Foundation

extension Robot {
    // Run only in a fresh simulator with the loopback fixture.
    func runSimulatorCheck() async {
        guard let code = ProcessInfo.processInfo.environment["NOOK_SIM_CODE"] else { return }
        report("launch")
        guard let input = Endpoint("ws://127.0.0.1:9443", token: code, simulator: true) else { return }
        report("pairing")
        guard let device = await gateway.exchange(input) else { return }
        report("paired")
        // Unsigned simulator processes may lack keychain access. This test uses
        // a single, in-memory device credential for the lifetime of this process.
        connectPairedDevice(device)
        guard await waitFor({ self.online && self.simulated }) else { return }
        report("connected")
        demo()
        guard await waitFor({ self.latency != nil }) else { return }
        report("received speech")
        stop()
        guard pending, await waitFor({ !self.pending && self.online && !self.moving }) else { return }
        report("PASS")
    }

    private func report(_ stage: String) {
        let report = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("simulator-check.txt")
        try? stage.write(to: report, atomically: true, encoding: .utf8)
    }

    private func waitFor(_ predicate: () -> Bool) async -> Bool {
        for _ in 0..<200 {
            if predicate() { return true }
            try? await Task.sleep(for: .milliseconds(100))
        }
        return false
    }
}
#endif
