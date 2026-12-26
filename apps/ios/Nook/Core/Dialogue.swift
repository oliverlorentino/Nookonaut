import Foundation

enum Mood: String, CaseIterable, Codable {
    case idle, listening, thinking, speaking, happy, curious, surprised, sleeping, lowBattery
}

enum Lens: String, CaseIterable, Codable {
    case off, front, world
}

enum VoiceEvent: Equatable {
    case ignored, wake, stop, request(String)
}

/// Only activation and cancellation are local. The gateway interprets task intent.
struct Dialogue {
    private var listenUntil: TimeInterval = 0
    private var lastUtterance: UUID?
    private var stoppedUtterance: UUID?
    private(set) var turn: UUID?
    private var replyDeadline: TimeInterval = 0
    private let names = ["努克", "努客", "纽克", "nook"]
    private let stops = ["停", "停下", "停车", "停住", "停止", "别动", "不要动", "别走", "别去了", "别再走了", "stop"]

    static func clean(_ text: String) -> String {
        text.lowercased().components(separatedBy:
            CharacterSet.whitespacesAndNewlines.union(.punctuationCharacters)).joined()
    }

    func containsStop(_ text: String) -> Bool {
        let value = Self.clean(text)
        return value.hasSuffix("停") || stops.contains {
            value == $0 || ($0.count > 1 && value.contains($0))
        }
    }

    func isAwake(at time: TimeInterval) -> Bool { time < listenUntil }

    mutating func hear(_ text: String, utterance: UUID, final: Bool, at now: TimeInterval) -> VoiceEvent {
        guard stoppedUtterance != utterance, lastUtterance != utterance else { return .ignored }
        if containsStop(text) {
            stoppedUtterance = utterance
            cancel()
            return .stop
        }
        guard final else { return .ignored }
        lastUtterance = utterance
        let value = Self.clean(text)
        guard !value.isEmpty, value.count <= 500 else { return .ignored }
        let name = names.first(where: { value.hasPrefix($0) })
        guard name != nil || isAwake(at: now) else { return .ignored }
        listenUntil = now + 12
        if name == value { turn = nil; return .wake }
        turn = UUID()
        #if ATLAS
        replyDeadline = now + 115
        #else
        replyDeadline = now + 30
        #endif
        return .request(text)
    }

    mutating func interrupt(at time: TimeInterval) {
        turn = nil
        listenUntil = time + 12
    }

    mutating func finish(at time: TimeInterval) {
        guard turn != nil else { return }
        turn = nil
        listenUntil = time + 12
    }

    mutating func cancel() {
        turn = nil
        listenUntil = 0
        replyDeadline = 0
    }

    func overdue(at time: TimeInterval) -> Bool {
        turn != nil && time >= replyDeadline
    }

    func accepts(_ id: UUID?, at time: TimeInterval) -> Bool {
        turn != nil && turn == id && !overdue(at: time)
    }
}

/// Stop remains unconfirmed across link loss. Only a matching acknowledgement can clear it.
struct StopLatch {
    private(set) var pending: UUID?
    mutating func request() -> UUID {
        let id = UUID()
        pending = id
        return id
    }
    mutating func acknowledge(_ id: UUID?) -> Bool {
        guard pending != nil, pending == id else { return false }
        pending = nil
        return true
    }
}
