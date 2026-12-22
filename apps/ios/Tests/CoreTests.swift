import XCTest
@testable import NookCore

final class CoreTests: XCTestCase {
    func testSingleUtteranceAndFollowUp() {
        var d = Dialogue()
        let id = UUID()
        XCTAssertEqual(d.hear("努克，看看杯子。", utterance: id, final: false, at: 1), .ignored)
        XCTAssertEqual(d.hear("努克，看看杯子。", utterance: id, final: true, at: 2), .request("努克，看看杯子。"))
        XCTAssertEqual(d.hear("努克，看看杯子。", utterance: id, final: true, at: 3), .ignored)
        let first = d.turn
        d.finish(at: 10)
        XCTAssertEqual(d.hear("再看看左边", utterance: UUID(), final: true, at: 19), .request("再看看左边"))
        XCTAssertFalse(d.accepts(first, at: 20))
        XCTAssertTrue(d.overdue(at: 49))
    }

    func testStandby() {
        var d = Dialogue()
        XCTAssertEqual(d.hear("他说努克走吧", utterance: UUID(), final: true, at: 1), .ignored)
        XCTAssertEqual(d.hear("Nook!", utterance: UUID(), final: true, at: 3), .wake)
        XCTAssertEqual(d.hear("前进", utterance: UUID(), final: true, at: 16), .ignored)
    }

    func testStopCutsThroughAndDropsLateFinal() {
        var d = Dialogue()
        let id = UUID()
        XCTAssertEqual(d.hear("别动", utterance: id, final: false, at: 1), .stop)
        XCTAssertEqual(d.hear("努克前进", utterance: id, final: true, at: 2), .ignored)
        _ = d.hear("努克走", utterance: UUID(), final: true, at: 3)
        let original = d.turn
        XCTAssertEqual(d.hear("停下", utterance: UUID(), final: false, at: 4), .stop)
        XCTAssertFalse(d.accepts(original, at: 4))
        XCTAssertFalse(d.isAwake(at: 4))
    }

    func testAcknowledgement() {
        var latch = StopLatch()
        let old = latch.request(), current = latch.request()
        XCTAssertFalse(latch.acknowledge(old))
        XCTAssertNotNil(latch.pending)
        XCTAssertTrue(latch.acknowledge(current))
        XCTAssertFalse(latch.acknowledge(current))
    }

    func testEndpoint() {
        let key = String(repeating: "a", count: 32)
        XCTAssertNil(Endpoint("ws://192.168.1.2", token: key))
        XCTAssertNil(Endpoint("wss://test?key=private", token: key))
        XCTAssertNil(Endpoint("wss://test", token: key+"\r\n"))
        XCTAssertNotNil(Endpoint("wss://demo.local/robot", token: key))
        XCTAssertNotNil(Endpoint("ws://127.0.0.1:9443", token: key, simulator: true))
    }

    func testWire() throws {
        var inbound = Inbound()
        var packet = Packet(type: "hello", session: inbound.session, seq: 1)
        let json = try JSONEncoder().encode(packet)
        XCTAssertTrue(inbound.accept(try XCTUnwrap(Packet.decode(json))))
        XCTAssertFalse(inbound.accept(packet))
        packet.seq = 2
        packet.session = UUID()
        XCTAssertFalse(inbound.accept(packet))
        packet.v = 2
        XCTAssertNil(Packet.decode(try JSONEncoder().encode(packet)))
        XCTAssertNil(Packet.decode(Data(count: 131073)))
    }

    func testFreshObservation() {
        var p = CapturePolicy()
        XCTAssertFalse(p.select(captured: 3, now: 3))
        p.requestedAfter = 4
        XCTAssertFalse(p.select(captured: 3.99, now: 4))
        XCTAssertFalse(p.select(captured: 4.1, now: 5))
        XCTAssertTrue(p.select(captured: 5, now: 5.1))
        XCTAssertFalse(p.select(captured: 5.1, now: 5.2))
        p.stream(100)
        XCTAssertEqual(p.fps, 10)
        XCTAssertFalse(p.select(captured: 5.05, now: 5.1))
        XCTAssertTrue(p.select(captured: 5.2, now: 5.2))
    }
}

extension CoreTests {
    func testBargeInAndDelayedSpeak() {
        var d = Dialogue()
        _ = d.hear("努克，检查车前", utterance: UUID(), final: true, at: 2)
        let old = d.turn
        d.interrupt(at: 19)
        XCTAssertFalse(d.accepts(old, at: 19))
        XCTAssertEqual(d.hear("看沙发", utterance: UUID(), final: true, at: 20), .request("看沙发"))
        XCTAssertNotEqual(old, d.turn)
        XCTAssertEqual(d.hear("努克，停！", utterance: UUID(), final: false, at: 21), .stop)
        XCTAssertNil(d.turn)
    }

    func testMovementInhibitors() {
        let ok = Guardrails(online: true, active: true, microphone: true, viewReady: true, state: "ready")
        XCTAssertTrue(ok.canMove)
        for flag in [\Guardrails.online, \.active, \.microphone, \.viewReady, \.cool, \.pending, \.inSettings] {
            var modified = ok
            modified[keyPath: flag].toggle()
            XCTAssertFalse(modified.canMove)
        }
        for state in ["stationary", "unknown", "fault", "blocked"] {
            var modified = ok
            modified.state = state
            XCTAssertFalse(modified.canMove)
        }
    }

    func testPrivacyFailsClosed() {
        var status = Packet(type: "status", session: UUID())
        let defaults = Privacy()
        XCTAssertFalse(defaults.permits(status))
        status.memory = false
        status.cloud = false
        status.recording = false
        XCTAssertTrue(defaults.permits(status))
        status.cloud = true
        XCTAssertFalse(defaults.permits(status))
        let cloudOnly = Privacy(cloud: true)
        XCTAssertTrue(cloudOnly.permits(status))
        status.memory = true
        XCTAssertFalse(cloudOnly.permits(status))
        status.recording = true
        XCTAssertFalse(Privacy(cloud: true, memory: true).permits(status))
    }

    func testFrameRoundTrip() throws {
        let geometry = Packet.Geometry(world: UUID(), tracking: "normal", pose: Array(repeating: 0, count: 16),
            intrinsics: Array(repeating: 1, count: 9), width: 1920, height: 1080,
            depthWidth: 1, depthHeight: 1, meters: Data([0,0,128,63]), confidence: Data([2]))
        let p = Packet(type: "frame", session: UUID(), turn: UUID(), lens: .world, captured: 1,
                       data: Data([255,216,255,217]), geometry: geometry)
        let read = try JSONDecoder().decode(Packet.self, from: JSONEncoder().encode(p))
        XCTAssertEqual(read.geometry?.meters, geometry.meters)
        XCTAssertEqual(read.geometry?.world, geometry.world)
        XCTAssertEqual(read.lens, .world)
    }
}
