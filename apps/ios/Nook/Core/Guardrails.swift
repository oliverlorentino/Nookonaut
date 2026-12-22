import Foundation

struct Guardrails {
    var online = false
    var active = false
    var microphone = false
    var viewReady = false
    var cool = true
    var pending = false
    var state = "unknown"
    var inSettings = false

    var canMove: Bool {
        online && active && !inSettings && microphone && viewReady && cool && !pending && state == "ready"
    }
}

struct Privacy: Codable, Equatable {
    var cloud = false
    var memory = false
    var recording = false

    func permits(_ response: Packet) -> Bool {
        guard let usesCloud = response.cloud, let saves = response.memory,
              let records = response.recording else { return false }
        return (!usesCloud || cloud) && (!saves || memory) && (!records || recording)
    }
}
