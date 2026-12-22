import AVFoundation
import Speech

// Called by the real-time audio input tap, outside the UI actor.
private final class InputPipe: @unchecked Sendable {
    private let lock = NSLock()
    private var request: SFSpeechAudioBufferRecognitionRequest?

    func replace(_ next: SFSpeechAudioBufferRecognitionRequest?) {
        lock.lock()
        let previous = request
        request = next
        lock.unlock()
        previous?.endAudio()
    }

    func tap() -> AVAudioNodeTapBlock {
        { [weak self] buffer, _ in
            guard let self else { return }
            self.lock.lock()
            self.request?.append(buffer)
            self.lock.unlock()
        }
    }
}

@MainActor
final class Voice: NSObject, AVSpeechSynthesizerDelegate {
    private let recognizer = SFSpeechRecognizer(locale: Locale(identifier: "zh-CN"))
    private let pipe = InputPipe()
    private let engine = AVAudioEngine()
    private let speaker = AVSpeechSynthesizer()
    private var playing: AVSpeechUtterance?
    private var recognition: SFSpeechRecognitionTask?
    private var boundary: Task<Void, Never>?
    private var rotation: Task<Void, Never>?
    private var id = UUID()
    private var partial = ""
    private var failures = 0
    private var tapped = false
    private var lastStart: TimeInterval = 0
    var heard: (String, UUID, Bool) -> Void = { _, _, _ in }
    var availability: (Bool, String?) -> Void = { _, _ in }
    var progress: (Double) -> Void = { _ in }
    var finished: () -> Void = {}
    var speaking: Bool { playing != nil }
    var listening: Bool { engine.isRunning && recognition != nil }

    override init() {
        super.init()
        speaker.delegate = self
    }

    static func permission() async -> Bool {
        guard await AVAudioApplication.requestRecordPermission() else { return false }
        return await withCheckedContinuation { continuation in
            SFSpeechRecognizer.requestAuthorization {
                continuation.resume(returning: $0 == .authorized)
            }
        }
    }

    func start() {
        guard !engine.isRunning else { return }
        guard AVAudioApplication.shared.recordPermission == .granted,
              SFSpeechRecognizer.authorizationStatus() == .authorized else {
            availability(false, "请允许麦克风和语音识别")
            return
        }
        guard recognizer?.supportsOnDeviceRecognition == true else {
            availability(false, "本机普通话识别不可用，请检查系统听写语言")
            return
        }
        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.playAndRecord, mode: .voiceChat, options: [.defaultToSpeaker])
            try session.setActive(true)
            let input = engine.inputNode
            try input.setVoiceProcessingEnabled(true)
            let format = input.outputFormat(forBus: 0)
            guard format.sampleRate > 0, format.channelCount > 0 else { throw CocoaError(.featureUnsupported) }
            input.installTap(onBus: 0, bufferSize: 1024, format: format, block: pipe.tap())
            tapped = true
            engine.prepare()
            try engine.start()
            failures = 0
            begin()
        } catch {
            shutdown()
            availability(false, "麦克风或回声消除不可用，请重试")
        }
    }

    func shutdown() {
        silence()
        reset()
        engine.stop()
        if tapped {
            engine.inputNode.removeTap(onBus: 0)
            tapped = false
        }
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    func discardInput() {
        reset()
        if engine.isRunning { begin() }
    }

    private func reset() {
        id = UUID()
        rotation?.cancel()
        boundary?.cancel()
        partial = ""
        pipe.replace(nil)
        recognition?.cancel()
        recognition = nil
    }

    private func begin() {
        guard let recognizer, engine.isRunning else { return }
        let current = id
        lastStart = ProcessInfo.processInfo.systemUptime
        let request = SFSpeechAudioBufferRecognitionRequest()
        request.requiresOnDeviceRecognition = true
        request.shouldReportPartialResults = true
        request.contextualStrings = ["努克", "停下", "别动", "停车"]
        pipe.replace(request)
        recognition = recognizer.recognitionTask(with: request) { [weak self] result, error in
            let text = result?.bestTranscription.formattedString
            let final = result?.isFinal == true
            let failed = error != nil
            Task { @MainActor in
                guard let self, self.id == current else { return }
                if let text, !text.isEmpty {
                    self.failures = 0
                    self.partial = text
                    self.heard(text, current, false)
                    guard current == self.id else { return }
                    self.boundary?.cancel()
                    self.boundary = Task {
                        try? await Task.sleep(for: .milliseconds(800))
                        if !Task.isCancelled, current == self.id { self.complete() }
                    }
                }
                if final || failed {
                    if failed && self.partial.isEmpty &&
                        ProcessInfo.processInfo.systemUptime - self.lastStart < 3 {
                        self.failures += 1
                        self.shutdown()
                        self.availability(false, "本机识别暂不可用，请在设置中重试")
                    } else {
                        self.complete()
                    }
                }
            }
        }
        availability(true, nil)
        rotation = Task {
            try? await Task.sleep(for: .seconds(45))
            guard !Task.isCancelled, id == current, partial.isEmpty else { return }
            discardInput()
        }
    }

    private func complete() {
        let text = partial, current = id
        discardInput()
        if !text.isEmpty { heard(text, current, true) }
    }

    func say(_ text: String) {
        silence()
        let utterance = AVSpeechUtterance(string: text)
        utterance.voice = AVSpeechSynthesisVoice(language: "zh-CN")
        utterance.rate = 0.49
        playing = utterance
        speaker.speak(utterance)
    }

    func silence() {
        playing = nil
        speaker.stopSpeaking(at: .immediate)
        progress(0)
    }

    nonisolated func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer,
                                        willSpeakRangeOfSpeechString characterRange: NSRange,
                                        utterance: AVSpeechUtterance) {
        Task { @MainActor in
            guard playing === utterance else { return }
            progress(characterRange.location.isMultiple(of: 2) ? 0.92 : 0.56)
            try? await Task.sleep(for: .milliseconds(105))
            if playing === utterance { progress(0.14) }
        }
    }

    nonisolated func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer,
                                        didFinish utterance: AVSpeechUtterance) {
        Task { @MainActor in
            guard playing === utterance else { return }
            playing = nil
            progress(0)
            finished()
        }
    }
}
