import Foundation

/// Which Mirror frames pushed for a watched terminal belong to the current
/// watch. Frames are routed by session only, and every watch numbers its
/// frames from 1 again: a frame of a watch before still on its way would
/// otherwise be taken for the current one's, and its higher number would
/// shut out the current watch's frames after it. Frames that come before
/// the watch's answer wait for it.
public struct TerminalFrameGate: Sendable {
    private var answered = false
    private var watch: UInt64?
    private var lastSeq: UInt64 = 0
    private var queued: [TerminalFramePush] = []
    /// Frames dropped as another watch's.
    public private(set) var foreign = 0

    public init() {}

    /// A new watch was sent: what came for the one before no longer counts.
    public mutating func begin() {
        answered = false
        watch = nil
        lastSeq = 0
        queued = []
    }

    /// The watch's answer; returns the frames that came meanwhile and are
    /// its own, in order, to apply after its screen.
    public mutating func answer(_ r: TerminalWatchResponse) -> [TerminalFramePush] {
        answered = true
        watch = r.watch
        lastSeq = r.seq
        let waiting = queued.sorted { $0.seq < $1.seq }
        queued = []
        var mine: [TerminalFramePush] = []
        for f in waiting {
            if let f = take(f) { mine.append(f) }
        }
        return mine
    }

    /// A pushed frame: returned when it is the current watch's and newer
    /// than what was applied; nil when dropped or waiting for the answer.
    public mutating func frame(_ f: TerminalFramePush) -> TerminalFramePush? {
        guard answered else {
            queued.append(f)
            if queued.count > 512 { queued.removeFirst(queued.count - 512) }
            return nil
        }
        return take(f)
    }

    private mutating func take(_ f: TerminalFramePush) -> TerminalFramePush? {
        // A desktop that does not number its watches: by sequence alone.
        if let w = watch, f.watch != w {
            foreign += 1
            return nil
        }
        guard f.seq > lastSeq else { return nil }
        lastSeq = f.seq
        return f
    }
}
