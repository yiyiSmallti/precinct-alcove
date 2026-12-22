import Foundation

private struct RPCNotification<P: Encodable>: Encodable {
    var jsonrpc = "2.0"
    var method: String
    var params: P?
}

/// What RPCConnection reads and writes: the E2EE channel to a desktop, or
/// the demo computer inside the app (Demo.swift).
protocol MessageChannel: AnyObject, Sendable {
    func receive() async throws -> Data
    func send(_ p: Data) throws
    func close()
}

/// Newline-delimited JSON-RPC 2.0 over an E2EE channel, as internal/jsonrpc
/// frames it: one message per line; id+method is a request, id alone a
/// response, method alone a notification.
final class RPCConnection: @unchecked Sendable {
    private let channel: any MessageChannel
    private let lock = NSLock()
    private var nextID: Int64 = 0
    private var pending: [Int64: Reply] = [:]
    /// Pending requests big enough to hold up whatever is sent after them.
    private var uploads = Set<Int64>()
    private var lastHeard = Date.distantPast
    private var closedError: Error?
    private var readTask: Task<Void, Never>?

    /// Called for each notification, on the reader task, in arrival order.
    var onNotification: (@Sendable (String, Data) -> Void)?
    /// Called once when the connection ends.
    var onClose: (@Sendable (Error?) -> Void)?

    init(channel: any MessageChannel) { self.channel = channel }

    func start() {
        readTask = Task.detached { [weak self] in await self?.readLoop() }
    }

    private struct Head: Decodable {
        var id: Int64?
        var method: String?
        var error: RPCErrorBody?
    }

    private struct RPCErrorBody: Decodable {
        var code: Int
        var message: String
    }

    private func readLoop() async {
        var buf = Data()
        var endErr: Error?
        do {
            while true {
                let chunk = try await channel.receive()
                lock.withLock { lastHeard = Date() }
                buf.append(chunk)
                while let nl = buf.firstIndex(of: 0x0A) {
                    var line = buf.subdata(in: buf.startIndex..<nl)
                    buf = buf.subdata(in: (nl + 1)..<buf.endIndex)
                    if line.last == 0x0D { line.removeLast() }
                    if !line.isEmpty { dispatch(line) }
                }
            }
        } catch {
            endErr = error
        }
        finish(endErr ?? AlcoveError.closed)
    }

    private func dispatch(_ line: Data) {
        // Requests may carry a non-numeric id; read the method first.
        guard let root = JSONValue.parse(line) else { return }
        let method = root["method"].stringValue
        let hasID = !root["id"].isNull
        switch (hasID, method) {
        case (true, .some):
            // The desktop sends controllers no requests; answer as Go's
            // clientNotifyHandler does.
            let id = root["id"]
            if let idJSON = try? JSONEncoder().encode(id) {
                var resp = Data(#"{"jsonrpc":"2.0","id":"#.utf8)
                resp.append(idJSON)
                resp.append(Data(#","error":{"code":-32601,"message":"unsupported"}}"#.utf8))
                resp.append(0x0A)
                try? channel.send(resp)
            }
        case (true, nil):
            guard let id = root["id"].double.map({ Int64($0) }) else { return }
            lock.lock()
            let reply = pending.removeValue(forKey: id)
            lock.unlock()
            reply?.settle(.success(line))
        case (false, .some(let m)):
            onNotification?(m, line)
        default:
            break
        }
    }

    private func finish(_ err: Error) {
        lock.lock()
        if closedError != nil { lock.unlock(); return }
        closedError = err
        let waiting = pending
        pending = [:]
        lock.unlock()
        for (_, r) in waiting { r.settle(.failure(AlcoveError.closed)) }
        channel.close()
        onClose?(err)
    }

    /// No request waits for its reply.
    var isIdle: Bool {
        lock.lock(); defer { lock.unlock() }
        return pending.isEmpty
    }

    /// The connection shows signs of life though a ping went unanswered: part
    /// of a long reply arrived since then, or the ping is stuck behind a big
    /// request still going out. That request's own timeout ends the wait.
    func isBusy(since start: Date) -> Bool {
        lock.lock(); defer { lock.unlock() }
        uploads.formIntersection(pending.keys)
        return closedError == nil && (lastHeard >= start || !uploads.isEmpty)
    }

    private struct Request<P: Encodable>: Encodable {
        var jsonrpc = "2.0"
        var id: Int64
        var method: String
        var params: P?
    }

    private struct ResultEnvelope<R: Decodable>: Decodable { var result: R }

    struct Empty: Codable {}

    /// A request's reply line, or the error that ended it; settled once.
    final class Reply: @unchecked Sendable {
        private let lock = NSLock()
        private var result: Result<Data, Error>?
        private var waiter: CheckedContinuation<Data, Error>?

        func settle(_ r: Result<Data, Error>) {
            lock.lock()
            if result != nil { lock.unlock(); return }
            result = r
            let w = waiter
            waiter = nil
            lock.unlock()
            w?.resume(with: r)
        }

        var line: Data {
            get async throws {
                try await withCheckedThrowingContinuation { c in
                    lock.lock()
                    if let r = result {
                        lock.unlock()
                        c.resume(with: r)
                        return
                    }
                    waiter = c
                    lock.unlock()
                }
            }
        }
    }

    /// Sends a request and decodes its result. A call still unanswered after
    /// timeout fails (the connection stays up).
    func call<P: Encodable, R: Decodable>(_ method: String, _ params: P?, as: R.Type, timeout: TimeInterval = 30) async throws -> R {
        try decode(await send(method, params, timeout: timeout).line, method, as: R.self)
    }

    /// Sends a request before returning, so requests sent one after another
    /// reach the desktop in that order; await the reply's line, then decode
    /// it.
    func send<P: Encodable>(_ method: String, _ params: P?, timeout: TimeInterval = 30) -> Reply {
        let reply = Reply()
        lock.lock()
        if closedError != nil {
            lock.unlock()
            reply.settle(.failure(AlcoveError.closed))
            return reply
        }
        nextID += 1
        let id = nextID
        pending[id] = reply
        lock.unlock()
        do {
            var b = try GoJSON.encoder.encode(Request(id: id, method: method, params: params))
            b.append(0x0A)
            if b.count > 64 << 10 { lock.withLock { _ = uploads.insert(id) } }
            try channel.send(b)
        } catch {
            lock.lock()
            let r = pending.removeValue(forKey: id)
            lock.unlock()
            r?.settle(.failure(error))
            return reply
        }
        DispatchQueue.global().asyncAfter(deadline: .now() + timeout) { [weak self] in
            guard let self else { return }
            self.lock.lock()
            let r = self.pending.removeValue(forKey: id)
            self.lock.unlock()
            r?.settle(.failure(AlcoveError.timeout(String(localized: "请求 \(method) "))))
        }
        return reply
    }

    /// Sends an ordered notification without allocating a request id or
    /// waiting for a response. High-frequency remote desktop input uses this
    /// path so mouse movement does not build a queue of unused acknowledgements.
    func notify<P: Encodable>(_ method: String, _ params: P?) {
        guard lock.withLock({ closedError == nil }) else { return }
        guard var data = try? GoJSON.encoder.encode(RPCNotification(method: method, params: params)) else { return }
        data.append(0x0A)
        try? channel.send(data)
    }

    /// Sends an ordered request without retaining a reply. The desktop still
    /// processes it through its request sequencer, which is useful for input
    /// events that must be applied even when the session is relayed.
    func sendNoReply<P: Encodable>(_ method: String, _ params: P?) {
        guard lock.withLock({ closedError == nil }) else { return }
        lock.lock()
        nextID += 1
        let id = nextID
        lock.unlock()
        guard var data = try? GoJSON.encoder.encode(Request(id: id, method: method, params: params)) else { return }
        data.append(0x0A)
        try? channel.send(data)
    }

    func decode<R: Decodable>(_ line: Data, _ method: String, as: R.Type) throws -> R {
        let head = try JSONDecoder().decode(Head.self, from: line)
        if let e = head.error { throw AlcoveError.rpc(code: e.code, message: e.message) }
        if R.self == Empty.self { return Empty() as! R }
        do {
            return try GoJSON.decoder.decode(ResultEnvelope<R>.self, from: line).result
        } catch {
            throw AlcoveError.protocolError(String(localized: "\(method) 的返回无法解析：\(error)"))
        }
    }

    func close() {
        finish(AlcoveError.closed)
        readTask?.cancel()
    }
}
