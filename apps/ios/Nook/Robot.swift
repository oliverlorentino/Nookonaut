import SwiftUI
import AVFoundation

@MainActor
final class Robot: ObservableObject {
    @Published var mood: Mood = .idle
    @Published var mouth = 0.0
    @Published var caption = ""
    @Published var settings = false
    @Published var error = ""
    @Published var audioError = ""
    @Published var cameraError = ""
    @Published var mic = false
    @Published var lens: Lens = .off
    @Published var tracking = ""
    @Published var depth = false
    @Published var online = false
    @Published var simulated = false
    @Published var moving = false
    @Published var state = "unknown"
    @Published var battery = -1.0
    @Published var thermal = "normal"
    @Published var frames = 0
    @Published var skips = 0
    @Published var age = 0
    @Published var latency: Int?
    @Published var privacy = Privacy()
    @Published var provider = ""
    @Published var cloudActive = false
    @Published var stopLatch = StopLatch()
    @Published private(set) var endpoint: Endpoint?
    @Published private(set) var wantMic = false
    @Published private(set) var wantLens = Lens.off
    let gateway = Gateway()
    private let voice = Voice()
    private var camera: Camera?
    private var generation = UUID()
    private var dialogue = Dialogue()
    private var policy = CapturePolicy()
    private var active = false
    private var linking = false
    private var retry = 1.0
    private var nextAttempt = 0.0
    private var lastResponse = 0.0
    private var heartbeat = 0.0
    private var lastStop = 0.0
    private var lastFrame = 0.0
    private var sent = 0.0
    private var playback = ""
    private var afterSpeech = 0.0
    private var endOnFinish = false
    private var changeAfterStop = false
    private var serverStopped = false
    private var previewUntil = 0.0
    private var now: Double { ProcessInfo.processInfo.systemUptime }
    private var cool: Bool { thermal == "normal" || thermal == "fair" }
    var pending: Bool { stopLatch.pending != nil }
    var viewReady: Bool {
        lens != .off && now - lastFrame < 0.6 && (tracking == "front" || tracking == "normal")
    }
    private var guardrails: Guardrails {
        Guardrails(online: online, active: active, microphone: mic, viewReady: viewReady,
                   cool: cool, pending: pending, state: state, inSettings: settings)
    }
    var status: String {
        if pending { return "停车未确认" }
        if endpoint == nil { return "未配对" }
        if !online { return "离线" }
        if simulated { return "模拟网关" }
        if moving { return "移动中" }
        if state == "fault" { return "故障" }
        if state == "blocked" { return "受阻" }
        return guardrails.canMove ? "可移动" : "仅对话"
    }
    var hint: String {
        if pending { return "停车未确认 · 若仍在移动，请现场断电" }
        if !error.isEmpty { return error }
        if !audioError.isEmpty { return audioError }
        if !cameraError.isEmpty { return cameraError }
        if !cool { return "设备过热，视觉已暂停" }
        if !caption.isEmpty { return caption }
        if endpoint == nil { return "你好，我是努克。打开设置，连接家庭网关" }
        if !online { return "正在连接家庭网关…" }
        if !mic { return "在设置中开启本机语音" }
        return mood == .listening ? "我在听" : "说「努克」唤醒我"
    }

    init() {
        endpoint = Pairing.load()
        let defaults = UserDefaults.standard
        wantMic = defaults.bool(forKey: "microphone")
        wantLens = Lens(rawValue: defaults.string(forKey: "camera") ?? "") ?? .off
        if endpoint != nil, defaults.bool(forKey: "unconfirmed") { _ = stopLatch.request() }
        gateway.receive = { [weak self] in self?.receive($0) }
        gateway.dropped = { [weak self] in self?.lost("连接失败，请检查局域网权限、证书和配对信息") }
        voice.heard = { [weak self] in self?.hear($0, id: $1, final: $2) }
        voice.progress = { [weak self] in self?.mouth = $0 }
        voice.availability = { [weak self] ok, message in
            guard let self else { return }
            self.mic = ok
            self.audioError = message ?? ""
            if !ok && self.online { self.stop() }
        }
        voice.finished = { [weak self] in
            guard let self else { return }
            self.afterSpeech = self.now + 0.45
            if self.endOnFinish { self.finish() }
            else { self.mood = .thinking }
        }
    }

    func activate() {
        guard !active else { return }
        active = true
        UIApplication.shared.isIdleTimerDisabled = true
        UIDevice.current.isBatteryMonitoringEnabled = true
        updateVitals()
        if wantMic { voice.start() }
        if endpoint == nil || (online && serverStopped) { startCamera() }
        tick()
    }

    func suspend() {
        guard active else { return }
        active = false
        stop()
        voice.shutdown()
        mic = false
        releaseCamera()
        UIApplication.shared.isIdleTimerDisabled = false
        UIDevice.current.isBatteryMonitoringEnabled = false
        // Give stop a chance to leave before the app is suspended. An ack is still required.
        Task {
            try? await Task.sleep(for: .milliseconds(300))
            if !active { disconnect() }
        }
    }

    func pair(_ address: String, key: String) async -> Bool {
        guard !moving, !pending,
              let code = Endpoint(address, token: key, simulator: Pairing.simulator),
              let next = await gateway.exchange(code), !moving, !pending,
              Pairing.store(next) else { return false }
        connectPairedDevice(next)
        return true
    }

    func connectPairedDevice(_ next: Endpoint) {
        disconnect()
        privacy = Privacy()
        endpoint = next
        tick()
    }

    func localPowerRemoved() {
        guard pending, !online else { return }
        disconnect()
        moving = false
        stopLatch = StopLatch()
        UserDefaults.standard.set(false, forKey: "unconfirmed")
        forget()
    }

    func forget() {
        guard !moving, !pending, Pairing.clear() else { return }
        disconnect()
        endpoint = nil
        privacy = Privacy()
        error = ""
    }

    private func disconnect() {
        cancelTurn()
        gateway.close()
        online = false
        linking = false
        serverStopped = false
        state = "unknown"
        simulated = false
        cloudActive = false
        provider = ""
        nextAttempt = 0
    }

    private func lost(_ reason: String) {
        if online && (!serverStopped || dialogue.turn != nil || moving) { stop() }
        disconnect()
        error = reason
        nextAttempt = now + retry
        retry = min(20, retry * 2)
    }

    private func updateVitals() {
        battery = Double(UIDevice.current.batteryLevel)
        switch ProcessInfo.processInfo.thermalState {
        case .nominal: thermal = "normal"
        case .fair: thermal = "fair"
        case .serious: thermal = "serious"
        default: thermal = "critical"
        }
        if !cool && (camera != nil || (moving && !pending)) {
            stop()
            releaseCamera()
            cameraError = "过热暂停，请降温后重新开启相机"
        }
    }

    func tick() {
        guard active else { return }
        updateVitals()
        if mic && !voice.listening { interruptAudio() }
        if camera != nil && now - lastFrame > 2 { cameraFailed("未收到新画面，请重试") }
        if dialogue.overdue(at: now) && !endOnFinish {
            stop()
            caption = "回复超时，任务已取消"
            previewUntil = now + 3
        }
        if dialogue.turn == nil && !voice.speaking && now > previewUntil {
            mood = dialogue.isAwake(at: now) ? .listening :
                (battery >= 0 && battery < 0.15 ? .lowBattery : .idle)
            if !dialogue.isAwake(at: now) { caption = "" }
        }
        guard let endpoint else { return }
        if !online && !linking && now >= nextAttempt {
            linking = true
            lastResponse = now
            gateway.connect(endpoint)
            sendStatus("hello")
        }
        if (linking || online) && now - lastResponse > (moving ? 1.2 : 6) {
            lost("网关响应超时，正在重连")
            return
        }
        guard online else { return }
        if moving && !guardrails.canMove && !pending { stop() }
        if pending && now - lastStop > 0.7 { sendStop() }
        if now - heartbeat > (moving ? 0.2 : 1) { sendStatus("heartbeat") }
        if let since = policy.requestedAfter, now - since > 2 {
            captureFailed(policy.requestID)
        }
    }

    private func sendStatus(_ type: String) {
        heartbeat = now
        var packet = Packet(type: type, session: gateway.session)
        packet.voice = mic
        packet.lens = lens
        packet.camera = viewReady
        packet.depth = depth
        packet.thermal = thermal
        packet.battery = battery
        packet.captured = now
        packet.state = guardrails.canMove && !simulated ? "ready" : "stationary"
        packet.cloud = privacy.cloud
        packet.memory = privacy.memory
        packet.recording = privacy.recording
        gateway.send(packet)
    }

    func setPrivacy(_ next: Privacy) {
        cancelTurn()
        privacy = next
        if online {
            stop()
            disconnect()
            tick()
        }
    }

    private func receive(_ p: Packet) {
        if p.type == "ready" || p.type == "status" {
            guard privacy.permits(p), let motion = p.moving, let simulated = p.simulated,
                  let state = p.state, ["ready","stationary","blocked","fault"].contains(state) else {
                lost("网关状态或隐私策略不匹配")
                return
            }
            if p.type == "ready" {
                guard linking else { return }
                online = true
                linking = false
                retry = 1
                error = ""
                if !motion && !pending && camera == nil {
                    serverStopped = true
                    startCamera()
                }
            }
            guard online else { return }
            lastResponse = now
            self.state = state
            self.simulated = simulated
            cloudActive = p.cloud == true
            provider = p.text ?? ""
            moving = motion
            serverStopped = !motion
            if motion && (!guardrails.canMove || dialogue.turn == nil || simulated) && !pending { stop() }
            if pending && p.type == "ready" { sendStop() }
            return
        }
        guard online else { return }
        if p.type == "stop.ack" {
            guard p.moving == false, stopLatch.acknowledge(p.ref) else { return }
            UserDefaults.standard.set(false, forKey: "unconfirmed")
            moving = false
            serverStopped = true
            if changeAfterStop || (camera == nil && cameraError.isEmpty) { startCamera() }
            return
        }
        guard active, !pending, !endOnFinish, dialogue.accepts(p.turn, at: now) else { return }
        switch p.type {
        case "expression.set":
            if let emotion = p.mood, emotion != .speaking, !voice.speaking { mood = emotion }
        case "speak":
            guard let text = p.text, !text.isEmpty else { return }
            latency = Int((now - sent) * 1000)
            playback = Dialogue.clean(text)
            caption = text
            mood = .speaking
            endOnFinish = false
            voice.say(text)
        case "capture", "stream":
            guard viewReady, p.lens == lens else { captureFailed(p.id); return }
            if p.type == "capture" {
                policy.requestedAfter = now
                policy.requestID = p.id
            } else { policy.stream(p.fps ?? 0) }
            camera?.encode(policy.fps > 0 || policy.requestedAfter != nil)
        case "done":
            if moving { stop(); return }
            clearMedia()
            if voice.speaking { endOnFinish = true }
            else { finish() }
        default: break
        }
    }

    private func hear(_ text: String, id: UUID, final: Bool) {
        guard active else { return }
        if dialogue.containsStop(text) {
            if dialogue.hear(text, utterance: id, final: final, at: now) == .stop { stop() }
            return
        }
        guard !settings, !pending else { return }
        let cleaned = Dialogue.clean(text)
        if voice.speaking || now < afterSpeech {
            if cleaned.isEmpty || playback.contains(cleaned) { return }
            if !final && cleaned.count < 2 { return }
            voice.silence()
            if moving { stop(); return }
            if let turn = dialogue.turn, online {
                gateway.send(Packet(type: "cancel", session: gateway.session, turn: turn))
            }
            clearMedia()
            endOnFinish = false
            dialogue.interrupt(at: now)
            mood = .listening
            afterSpeech = 0
        }
        let old = dialogue.turn
        let event = dialogue.hear(text, utterance: id, final: final, at: now)
        guard event != .ignored else { return }
        if let old, online {
            gateway.send(Packet(type: "cancel", session: gateway.session, turn: old))
            clearMedia()
        }
        if moving { stop(); return }
        switch event {
        case .wake:
            mood = .listening
            caption = "我在听"
        case .request(let request):
            guard online else {
                dialogue.cancel()
                caption = "尚未连接网关，内容未发送"
                previewUntil = now + 3
                return
            }
            mood = .thinking
            endOnFinish = false
            caption = request
            sent = now
            latency = nil
            var packet = Packet(type: "utterance", session: gateway.session, turn: dialogue.turn, text: request)
            packet.captured = now
            packet.state = guardrails.canMove && !simulated ? "ready" : "stationary"
            gateway.send(packet)
        default: break
        }
    }

    func demo() {
        guard simulated, online, !moving, !pending else { return }
        hear("努克，看看前面", id: UUID(), final: true)
    }

    func preview() {
        guard !moving, !pending, dialogue.turn == nil, !online else { return }
        let faces: [Mood] = [.happy, .curious, .surprised, .sleeping, .idle]
        mood = faces[((faces.firstIndex(of: mood) ?? -1) + 1) % faces.count]
        previewUntil = now + 2.5
    }

    private func finish() {
        dialogue.finish(at: now)
        mood = .listening
        endOnFinish = false
        clearMedia()
    }

    private func cancelTurn() {
        dialogue.cancel()
        voice.silence()
        playback = ""
        endOnFinish = false
        afterSpeech = 0
        mood = .idle
        caption = ""
        clearMedia()
    }

    func stop() {
        cancelTurn()
        if active && mic { voice.discardInput() }
        guard endpoint != nil, online || pending || moving else { return }
        if !pending { _ = stopLatch.request() }
        UserDefaults.standard.set(true, forKey: "unconfirmed")
        if online { sendStop() }
    }

    private func sendStop() {
        guard let id = stopLatch.pending else { return }
        lastStop = now
        gateway.send(Packet(id: id, type: "stop", session: gateway.session))
    }

    func openSettings() {
        if online || moving || dialogue.turn != nil { stop() }
        settings = true
    }

    func interruptAudio() {
        guard active, mic || voice.speaking else { return }
        mic = false
        voice.shutdown()
        audioError = "声音中断，请在设置中重新开启语音"
        stop()
    }

    func microphone(_ enable: Bool) async {
        if !enable {
            mic = false
            voice.shutdown()
            if online { stop() }
            audioError = ""
            wantMic = false
        } else if await Voice.permission() {
            wantMic = true
            if active { voice.start() }
        } else {
            wantMic = false
            audioError = "请在系统设置中允许麦克风和语音识别"
        }
        UserDefaults.standard.set(wantMic, forKey: "microphone")
    }

    func select(_ next: Lens) async {
        if next != .off {
            guard await AVCaptureDevice.requestAccess(for: .video) else {
                cameraError = "请在系统设置中允许相机"
                return
            }
        }
        wantLens = next
        UserDefaults.standard.set(next.rawValue, forKey: "camera")
        cameraError = ""
        changeAfterStop = true
        if next == .off || !online { releaseCamera() }
        if endpoint != nil { stop() }
        else { startCamera() }
    }

    private func releaseCamera() {
        clearMedia()
        generation = UUID()
        camera?.stop()
        camera = nil
        lens = .off
        tracking = ""
        depth = false
    }

    private func startCamera() {
        guard active, !pending, cool, endpoint == nil || serverStopped else { return }
        changeAfterStop = false
        releaseCamera()
        guard wantLens != .off else { return }
        cameraError = ""
        lastFrame = now
        let current = generation
        let device = Camera(output: { [weak self] frame in
            Task { @MainActor in
                if self?.generation == current { self?.observe(frame) }
            }
        }, failure: { [weak self] issue in
            Task { @MainActor in
                if self?.generation == current { self?.cameraFailed(issue) }
            }
        })
        camera = device
        device.start(wantLens)
    }

    private func cameraFailed(_ message: String) {
        guard camera != nil else { return }
        releaseCamera()
        cameraError = message
        if online { stop() }
    }

    private func observe(_ frame: Observation) {
        guard active else { return }
        lastFrame = frame.time
        lens = frame.lens
        depth = frame.depth
        tracking = frame.tracking
        if moving && !viewReady && !pending { stop() }
        guard let endpoint, online, !pending, viewReady, let jpeg = frame.jpeg,
              let turn = dialogue.turn, dialogue.accepts(turn, at: now) else { return }
        guard !gateway.busy else { skips += 1; return }
        let ref = policy.requestID
        guard policy.select(captured: frame.time, now: now) else { return }
        policy.requestID = nil
        camera?.encode(policy.fps > 0)
        frames += 1
        age = Int(max(0, now - frame.time) * 1000)
        let packet = Packet(type: "frame", session: gateway.session, turn: turn, ref: ref,
                            seq: UInt64(frames), lens: lens, depth: depth, captured: frame.time,
                            data: jpeg, geometry: frame.geometry)
        gateway.sendFrame(packet, endpoint: endpoint) { [weak self] in self?.captureFailed(ref) }
    }

    private func captureFailed(_ ref: UUID?) {
        clearMedia()
        gateway.send(Packet(type: "capture.failed", session: gateway.session, turn: dialogue.turn, ref: ref))
        if moving { stop() }
    }

    private func clearMedia() {
        policy = CapturePolicy()
        camera?.encode(false)
        gateway.closeMedia()
    }
}
