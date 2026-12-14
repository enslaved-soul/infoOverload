import Foundation

/// Wall clock, injectable so tests can move time forward.
protocol Clock: Sendable {
    func now() -> Date
}

struct SystemClock: Clock {
    func now() -> Date { Date() }
}

protocol Cancellable {
    func cancel()
}

/// Runs work later on the SDK's serial queue.
protocol Scheduler {
    func schedule(after delay: TimeInterval, _ work: @escaping () -> Void) -> Cancellable
}

extension DispatchWorkItem: Cancellable {}

final class DispatchScheduler: Scheduler {
    private let queue: DispatchQueue

    init(queue: DispatchQueue) { self.queue = queue }

    func schedule(after delay: TimeInterval, _ work: @escaping () -> Void) -> Cancellable {
        let item = DispatchWorkItem(block: work)
        queue.asyncAfter(deadline: .now() + max(delay, 0), execute: item)
        return item
    }
}
