import Foundation
import Security

private final class NoRedirect: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest,
                    completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

enum Pairing {
    #if targetEnvironment(simulator)
    static let simulator = true
    #else
    static let simulator = false
    #endif

    private static var query: [String: Any] {
        [kSecClass as String: kSecClassGenericPassword,
         kSecAttrService as String: "org.nookonaut.gateway",
         kSecAttrAccount as String: "device"]
    }

    static func load() -> Endpoint? {
        var options = query
        options[kSecReturnData as String] = true
        var item: CFTypeRef?
        guard SecItemCopyMatching(options as CFDictionary, &item) == errSecSuccess,
              let data = item as? Data, let keys = try? JSONDecoder().decode([String].self, from: data),
              keys.count == 2 else { return nil }
        return Endpoint(keys[0], token: keys[1], simulator: simulator)
    }

    static func store(_ endpoint: Endpoint) -> Bool {
        guard let data = try? JSONEncoder().encode([endpoint.url.absoluteString, endpoint.token]) else { return false }
        let fields: [String: Any] = [kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly]
        let result = SecItemUpdate(query as CFDictionary, fields as CFDictionary)
        if result == errSecItemNotFound {
            return SecItemAdd(query.merging(fields) { _, new in new } as CFDictionary, nil) == errSecSuccess
        }
        return result == errSecSuccess
    }

    static func clear() -> Bool {
        let status = SecItemDelete(query as CFDictionary)
        return status == errSecSuccess || status == errSecItemNotFound
    }
}

@MainActor
final class Gateway {
    private let transport: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.urlCache = nil
        c.httpCookieStorage = nil
        c.urlCredentialStorage = nil
        c.timeoutIntervalForRequest = 8
        return URLSession(configuration: c, delegate: NoRedirect(), delegateQueue: nil)
    }()
    private var control: URLSessionWebSocketTask?
    private var media: URLSessionWebSocketTask?
    private var inbound = Inbound()
    private var seq: UInt64 = 0
    private(set) var busy = false
    var session: UUID { inbound.session }
    var receive: (Packet) -> Void = { _ in }
    var dropped: () -> Void = {}

    func exchange(_ code: Endpoint) async -> Endpoint? {
        struct Reply: Decodable { let token: String }
        var request = URLRequest(url: code.url)
        request.setValue("Bearer " + code.token, forHTTPHeaderField: "Authorization")
        request.setValue("pair", forHTTPHeaderField: "X-Nook-Channel")
        let socket = transport.webSocketTask(with: request)
        socket.maximumMessageSize = 1024
        socket.resume()
        let deadline = Task {
            try? await Task.sleep(for: .seconds(10))
            if !Task.isCancelled { socket.cancel(with: .goingAway, reason: nil) }
        }
        defer {
            deadline.cancel()
            socket.cancel(with: .normalClosure, reason: nil)
        }
        guard let message = try? await socket.receive() else { return nil }
        let bytes: Data
        switch message {
        case .data(let data): bytes = data
        case .string(let text): bytes = Data(text.utf8)
        @unknown default: return nil
        }
        guard let reply = try? JSONDecoder().decode(Reply.self, from: bytes) else { return nil }
        return Endpoint(code.url.absoluteString, token: reply.token, simulator: Pairing.simulator)
    }

    func connect(_ endpoint: Endpoint) {
        close()
        var request = URLRequest(url: endpoint.url)
        request.setValue("Bearer " + endpoint.token, forHTTPHeaderField: "Authorization")
        request.setValue(session.uuidString, forHTTPHeaderField: "X-Nook-Session")
        request.setValue("control", forHTTPHeaderField: "X-Nook-Channel")
        let socket = transport.webSocketTask(with: request)
        socket.maximumMessageSize = 128 * 1024
        control = socket
        socket.resume()
        Task {
            while self.control === socket {
                do {
                    let message = try await socket.receive()
                    guard self.control === socket else { return }
                    let data: Data
                    switch message {
                    case .data(let bytes): data = bytes
                    case .string(let string): data = Data(string.utf8)
                    @unknown default: continue
                    }
                    guard let packet = Packet.decode(data), inbound.accept(packet) else { continue }
                    receive(packet)
                } catch {
                    if control === socket { dropped() }
                    return
                }
            }
        }
    }

    func close() {
        control?.cancel(with: .goingAway, reason: nil)
        control = nil
        closeMedia()
        inbound = Inbound()
        seq = 0
    }

    func closeMedia() {
        media?.cancel(with: .goingAway, reason: nil)
        media = nil
        busy = false
    }

    func send(_ message: Packet) {
        guard let socket = control, message.session == session else { return }
        var packet = message
        seq += 1
        packet.seq = seq
        guard let data = try? JSONEncoder().encode(packet) else { return }
        socket.send(.data(data)) { [weak self] error in
            guard error != nil else { return }
            Task { @MainActor in
                if self?.control === socket { self?.dropped() }
            }
        }
    }

    func sendFrame(_ packet: Packet, endpoint: Endpoint, failed: @escaping () -> Void) {
        guard !busy, packet.session == session else { return }
        if media == nil {
            var request = URLRequest(url: endpoint.url)
            request.setValue("Bearer " + endpoint.token, forHTTPHeaderField: "Authorization")
            request.setValue(session.uuidString, forHTTPHeaderField: "X-Nook-Session")
            request.setValue("media", forHTTPHeaderField: "X-Nook-Channel")
            media = transport.webSocketTask(with: request)
            media?.resume()
        }
        guard let socket = media else { return }
        busy = true
        Task {
            let bytes = await Task.detached(priority: .utility) { try? JSONEncoder().encode(packet) }.value
            guard socket === media else { return }
            do {
                guard let bytes, bytes.count <= 2_097_152 else { throw URLError(.dataLengthExceedsMaximum) }
                try await socket.send(.data(bytes))
                if socket === media { busy = false }
            } catch {
                if socket === media { closeMedia(); failed() }
            }
        }
    }
}
