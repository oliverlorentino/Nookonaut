import ARKit
import AVFoundation
import CoreImage

struct Observation {
    let time: Double
    let lens: Lens
    let tracking: String
    let depth: Bool
    let jpeg: Data?
    let geometry: Packet.Geometry?
}

// One instance per camera lifetime. No AR world or frames survive a lens change.
final class Camera: NSObject, AVCaptureVideoDataOutputSampleBufferDelegate,
                    AVCaptureDataOutputSynchronizerDelegate, ARSessionDelegate {
    let world = UUID()
    private static let captureQueue = DispatchQueue(label: "org.nookonaut.camera", qos: .userInitiated)
    private var queue: DispatchQueue { Self.captureQueue }
    private let context = CIContext(options: [.cacheIntermediates: false])
    private var front: AVCaptureSession?
    private var ar: ARSession?
    private let video = AVCaptureVideoDataOutput()
    private let depth = AVCaptureDepthDataOutput()
    private var sync: AVCaptureDataOutputSynchronizer?
    private var last = -Double.infinity
    private var encoding = false
    private var running = false
    private let output: (Observation) -> Void
    private let failure: (String) -> Void

    init(output: @escaping (Observation) -> Void, failure: @escaping (String) -> Void) {
        self.output = output
        self.failure = failure
    }

    func encode(_ enabled: Bool) { queue.async { self.encoding = enabled } }

    func start(_ lens: Lens) {
        queue.async {
            guard AVCaptureDevice.authorizationStatus(for: .video) == .authorized else {
                self.failure("请在系统设置中允许相机")
                return
            }
            self.running = true
            if lens == .world {
                guard ARWorldTrackingConfiguration.isSupported else {
                    self.failure("此设备不支持 AR 世界追踪")
                    return
                }
                let config = ARWorldTrackingConfiguration()
                if ARWorldTrackingConfiguration.supportsFrameSemantics(.sceneDepth) {
                    config.frameSemantics.insert(.sceneDepth)
                }
                let session = ARSession()
                self.ar = session
                session.delegateQueue = self.queue
                session.delegate = self
                session.run(config, options: [.resetTracking, .removeExistingAnchors])
            } else if lens == .front {
                self.startFront()
            }
        }
    }

    func stop() {
        queue.async {
            self.running = false
            self.sync?.setDelegate(nil, queue: nil)
            self.video.setSampleBufferDelegate(nil, queue: nil)
            self.front?.stopRunning()
            self.ar?.pause()
            self.ar?.delegate = nil
            self.sync = nil
            self.front = nil
            self.ar = nil
        }
    }

    private func startFront() {
        let session = AVCaptureSession()
        session.automaticallyConfiguresApplicationAudioSession = false
        guard let device = AVCaptureDevice.default(.builtInTrueDepthCamera, for: .video, position: .front)
                ?? AVCaptureDevice.default(.builtInWideAngleCamera, for: .video, position: .front),
              let input = try? AVCaptureDeviceInput(device: device), session.canAddInput(input) else {
            failure("前置相机不可用")
            return
        }
        session.addInput(input)
        if session.canSetSessionPreset(.hd1280x720) { session.sessionPreset = .hd1280x720 }
        video.alwaysDiscardsLateVideoFrames = true
        guard session.canAddOutput(video) else { failure("无法读取前摄画面"); return }
        session.addOutput(video)
        if let connection = video.connection(with: .video), connection.isVideoMirroringSupported {
            connection.automaticallyAdjustsVideoMirroring = false
            connection.isVideoMirrored = false
        }
        if device.deviceType == .builtInTrueDepthCamera, session.canAddOutput(depth) {
            session.addOutput(depth)
            depth.isFilteringEnabled = false
            let synchronizer = AVCaptureDataOutputSynchronizer(dataOutputs: [video, depth])
            sync = synchronizer
            synchronizer.setDelegate(self, queue: queue)
        } else {
            video.setSampleBufferDelegate(self, queue: queue)
        }
        front = session
        session.startRunning()
        if !session.isRunning { failure("相机启动失败，请检查占用情况") }
    }

    func captureOutput(_ output: AVCaptureOutput, didOutput sampleBuffer: CMSampleBuffer,
                       from connection: AVCaptureConnection) {
        consume(sampleBuffer, depth: nil)
    }

    func dataOutputSynchronizer(_ synchronizer: AVCaptureDataOutputSynchronizer,
                                didOutput collection: AVCaptureSynchronizedDataCollection) {
        guard let rgb = collection.synchronizedData(for: video) as? AVCaptureSynchronizedSampleBufferData,
              !rgb.sampleBufferWasDropped else { return }
        let d = collection.synchronizedData(for: depth) as? AVCaptureSynchronizedDepthData
        consume(rgb.sampleBuffer, depth: d?.depthDataWasDropped == false ? d?.depthData : nil)
    }

    private func shouldSample(_ stamp: Double) -> Bool {
        guard running, stamp.isFinite, stamp - last >= (encoding ? 0.064 : 0.19) else { return false }
        last = stamp
        return true
    }

    private func consume(_ buffer: CMSampleBuffer, depth: AVDepthData?) {
        let stamp = CMSampleBufferGetPresentationTimeStamp(buffer).seconds
        guard shouldSample(stamp), let image = CMSampleBufferGetImageBuffer(buffer) else { return }
        let calibration = depth?.cameraCalibrationData
        let dims = calibration?.intrinsicMatrixReferenceDimensions
        var geometry = Packet.Geometry(world: world, tracking: "front", pose: [],
            intrinsics: calibration.map { Self.values($0.intrinsicMatrix) } ?? [],
            width: dims.map { Int($0.width) } ?? CVPixelBufferGetWidth(image),
            height: dims.map { Int($0.height) } ?? CVPixelBufferGetHeight(image))
        if encoding, let depth {
            let converted = depth.converting(toDepthDataType: kCVPixelFormatType_DepthFloat32)
            Self.attachDepth(converted.depthDataMap, to: &geometry)
        }
        publish(image, time: stamp, lens: .front, depth: depth != nil, geometry: geometry)
    }

    func session(_ session: ARSession, didUpdate frame: ARFrame) {
        guard shouldSample(frame.timestamp) else { return }
        let camera = frame.camera
        let quality: String
        switch camera.trackingState {
        case .normal: quality = "normal"
        case .limited: quality = "limited"
        case .notAvailable: quality = "unavailable"
        }
        var transform = camera.transform
        let pose = withUnsafeBytes(of: &transform) { Array($0.bindMemory(to: Float.self)) }
        var geometry = Packet.Geometry(world: world, tracking: quality, pose: pose,
            intrinsics: Self.values(camera.intrinsics), width: Int(camera.imageResolution.width),
            height: Int(camera.imageResolution.height))
        if encoding, let scene = frame.sceneDepth {
            Self.attachDepth(scene.depthMap, to: &geometry)
            if let confidence = scene.confidenceMap { geometry.confidence = Self.rows(confidence, stride: 1) }
        }
        publish(frame.capturedImage, time: frame.timestamp, lens: .world,
                depth: frame.sceneDepth != nil, geometry: geometry)
    }

    func session(_ session: ARSession, didFailWithError error: Error) { failure("空间追踪失败，请重新启动相机") }
    func sessionWasInterrupted(_ session: ARSession) { failure("空间追踪被中断") }

    private func publish(_ image: CVPixelBuffer, time: Double, lens: Lens, depth: Bool, geometry: Packet.Geometry) {
        var jpeg: Data?
        if encoding {
            let frame = CIImage(cvPixelBuffer: image)
            let scale = min(1, 960 / frame.extent.width)
            jpeg = context.jpegRepresentation(of: frame.transformed(by: .init(scaleX: scale, y: scale)),
                colorSpace: CGColorSpaceCreateDeviceRGB(), options: [:])
        }
        output(Observation(time: time, lens: lens, tracking: geometry.tracking, depth: depth,
                           jpeg: jpeg, geometry: encoding ? geometry : nil))
    }

    private static func values(_ m: simd_float3x3) -> [Float] {
        (0..<3).flatMap { col in (0..<3).map { row in m[col][row] } }
    }

    private static func attachDepth(_ map: CVPixelBuffer, to geometry: inout Packet.Geometry) {
        geometry.depthWidth = CVPixelBufferGetWidth(map)
        geometry.depthHeight = CVPixelBufferGetHeight(map)
        geometry.meters = rows(map, stride: 4)
    }

    private static func rows(_ buffer: CVPixelBuffer, stride: Int) -> Data? {
        guard CVPixelBufferLockBaseAddress(buffer, .readOnly) == kCVReturnSuccess else { return nil }
        defer { CVPixelBufferUnlockBaseAddress(buffer, .readOnly) }
        guard let base = CVPixelBufferGetBaseAddress(buffer) else { return nil }
        let width = CVPixelBufferGetWidth(buffer) * stride
        let pitch = CVPixelBufferGetBytesPerRow(buffer)
        guard pitch >= width else { return nil }
        var data = Data(capacity: width * CVPixelBufferGetHeight(buffer))
        for row in 0..<CVPixelBufferGetHeight(buffer) {
            data.append(base.advanced(by: row*pitch).assumingMemoryBound(to: UInt8.self), count: width)
        }
        return data
    }
}
