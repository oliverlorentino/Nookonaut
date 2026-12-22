import Foundation

struct Endpoint: Equatable {
    let url: URL
    let token: String

    init?(_ address: String, token: String, simulator: Bool = false) {
        guard let parts = URLComponents(string: address),
              let host = parts.host, !host.isEmpty, parts.user == nil, parts.password == nil,
              parts.query == nil, parts.fragment == nil, let url = parts.url,
              parts.scheme == "wss" || (simulator && parts.scheme == "ws" && host == "127.0.0.1"),
              (16...256).contains(token.utf8.count),
              token.utf8.allSatisfy({ (33...126).contains($0) }) else { return nil }
        self.url = url
        self.token = token
    }
}

struct Packet: Codable {
    var v = 1
    var id = UUID()
    var type: String
    var session: UUID
    var turn: UUID?
    var ref: UUID?
    var seq: UInt64?
    var text: String?
    var mood: Mood?
    var lens: Lens?
    var fps: Int?
    var voice: Bool?
    var camera: Bool?
    var depth: Bool?
    var thermal: String?
    var battery: Double?
    var moving: Bool?
    var simulated: Bool?
    var captured: Double?
    var data: Data?
    var geometry: Geometry?
    var duration: Double?
    var state: String?
    var cloud: Bool?
    var memory: Bool?
    var recording: Bool?

    struct Geometry: Codable {
        let world: UUID
        let tracking: String
        let pose: [Float]
        let intrinsics: [Float]
        let width: Int
        let height: Int
        var depthWidth: Int?
        var depthHeight: Int?
        var meters: Data?
        var confidence: Data?
    }

    static func decode(_ data: Data) -> Packet? {
        guard data.count <= 128 * 1024, let p = try? JSONDecoder().decode(Self.self, from: data),
              p.v == 1, (p.text?.count ?? 0) <= 2000, (p.type.count <= 64) else { return nil }
        return p
    }
}

struct Inbound {
    private(set) var session = UUID()
    private var high: UInt64 = 0

    mutating func accept(_ packet: Packet) -> Bool {
        guard packet.session == session, let seq = packet.seq, seq > high else { return false }
        high = seq
        return true
    }
}

/// An on-demand frame must have been acquired after the request, on the current camera.
struct CapturePolicy {
    var requestedAfter: Double?
    var requestID: UUID?
    private(set) var fps = 0
    private var last: Double = -.infinity

    mutating func stream(_ rate: Int) { fps = min(10, max(0, rate)) }

    mutating func select(captured: Double, now: Double) -> Bool {
        guard captured.isFinite, captured <= now + 0.05, now - captured < 0.5, captured > last else {
            return false
        }
        if let requestedAfter {
            guard captured > requestedAfter else { return false }
            self.requestedAfter = nil
        } else {
            guard fps > 0, captured - last >= 1 / Double(fps) else { return false }
        }
        last = captured
        return true
    }
}
