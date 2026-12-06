import Foundation

/// The desktop's open approvals and questions as the phone knows them: a
/// snapshot's, with what came or went since it was asked for. A snapshot
/// answered after a newer notification (a request opened or answered while
/// it was on its way) must not drop or bring back that request.
public struct PendingRequests: Sendable {
    public private(set) var approvals: [PendingApproval] = []
    public private(set) var questions: [PendingQuestion] = []
    /// When each request last came (open) or went, on clock.
    private var seen: [String: (at: Int, open: Bool)] = [:]
    private var clock = 0

    public init() {}

    /// Take it just before asking for a snapshot; pass it to apply.
    public var mark: Int { clock }

    /// An approval.new notification; true if it was not shown yet.
    @discardableResult
    public mutating func opened(_ a: PendingApproval) -> Bool {
        note(a.id, open: true)
        if approvals.contains(where: { $0.id == a.id }) { return false }
        approvals.append(a)
        return true
    }

    /// A question.new notification; true if it was not shown yet.
    @discardableResult
    public mutating func opened(_ q: PendingQuestion) -> Bool {
        note(q.id, open: true)
        if questions.contains(where: { $0.id == q.id }) { return false }
        questions.append(q)
        return true
    }

    /// A request answered, here or anywhere else.
    public mutating func resolved(_ id: String) {
        note(id, open: false)
        approvals.removeAll { $0.id == id }
        questions.removeAll { $0.id == id }
    }

    /// Takes the open requests of a snapshot asked for at mark, keeping
    /// what came or went since.
    public mutating func apply(_ snap: RemoteSnapshot, mark: Int) {
        approvals = merged(snap.pendingApprovals ?? [], approvals, mark)
        questions = merged(snap.pendingQuestions ?? [], questions, mark)
    }

    private mutating func note(_ id: String, open: Bool) {
        clock += 1
        seen[id] = (clock, open)
    }

    private func merged<R: Identifiable>(_ fresh: [R], _ held: [R], _ mark: Int) -> [R] where R.ID == String {
        let since = { (id: String) -> Bool? in
            guard let s = seen[id], s.at > mark else { return nil }
            return s.open
        }
        var out = fresh.filter { since($0.id) ?? true }
        for r in held where since(r.id) == true && !out.contains(where: { $0.id == r.id }) {
            out.append(r)
        }
        return out
    }
}
