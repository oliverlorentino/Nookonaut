import Foundation

// The transport runs in the parent process. All control and media packets
// cross the same Codable and dialogue boundaries as the phone app.
var peer = Inbound()
var voice = Dialogue()
var camera = CapturePolicy()
var stop = StopLatch()
let settings = Privacy(cloud: CommandLine.arguments[1] == "live", memory: true)
let world = UUID()
var seq: UInt64 = 0

#if ATLAS
let lens = Lens.world
#else
let lens = Lens.front
#endif
while let line = readLine() {
    let now = ProcessInfo.processInfo.systemUptime
    let split = line.split(separator: " ", maxSplits: 1)
    let arg = split.count > 1 ? String(split[1]) : ""
    var p = Packet(type: String(split[0]), session: peer.session)
    seq += 1
    p.seq = seq
    switch p.type {
    case "hello", "heartbeat":
        p.cloud = settings.cloud
        p.memory = settings.memory
        p.camera = true
        p.lens = lens
        p.voice = true
        p.captured = now
        p.battery = 0.8
    case "utterance":
        precondition(voice.hear("努克", utterance: UUID(), final: true, at: now) == .wake)
        guard case .request(let text) = voice.hear(arg, utterance: UUID(), final: true, at: now)
            else { fatalError("utterance ignored") }
        p.turn = voice.turn
        p.text = text
    case "frame":
        precondition(camera.requestID != nil && camera.select(captured: now, now: now))
        p.ref = camera.requestID
        camera.requestID = nil
        p.turn = voice.turn
        p.lens = lens
        p.captured = now
        p.data = try Data(contentsOf: URL(fileURLWithPath: arg))
        #if ATLAS
        let transform = try JSONDecoder().decode([Float].self, from: Data(contentsOf:URL(fileURLWithPath:arg+".pose")))
        precondition(transform.count == 16)
        p.geometry = Packet.Geometry(world:world, tracking:"normal",pose:transform,
                                     intrinsics:[481.4,0,0,0,481.4,0,400,240,1],width:800,height:480)
        #else
        p.geometry = Packet.Geometry(world: world, tracking: "front", pose: [],
                                     intrinsics: [], width: 800, height: 480)
        #endif
    case "stop":
        precondition(voice.hear("停车", utterance: UUID(), final: true, at: now) == .stop)
        p.id = stop.request()
    case "in":
        guard let received = Packet.decode(Data(arg.utf8)), peer.accept(received)
            else { fatalError("invalid envelope") }
        p = received
        switch p.type {
        case "ready", "status":
            precondition(settings.permits(p) && p.memory == true && p.cloud == settings.cloud)
            #if ATLAS
            precondition(p.simulated == true && p.moving != nil)
            #else
            precondition(p.simulated == true && p.moving == false)
            #endif
        case "stop.ack":
            precondition(stop.acknowledge(p.ref) && p.moving == false)
        default:
            precondition(voice.accepts(p.turn, at: now))
            if p.type == "capture" {
                precondition(p.lens == lens)
                camera.requestedAfter = now
                camera.requestID = p.id
            }
            if p.type == "done" { voice.finish(at: now) }
        }
    default: fatalError("unexpected command")
    }
    FileHandle.standardOutput.write(try JSONEncoder().encode(p) + Data([10]))
}
