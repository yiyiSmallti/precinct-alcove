import AlcoveKit
import AVFoundation
import PhotosUI
import Speech
import SwiftUI

struct ChatInputs: View {
    @Environment(AppModel.self) private var model
    @Binding var text: String
    @Binding var files: [ChatFile]
    let address: ChatAddress
    @Binding var expanded: Bool
    @State private var importing = false
    @State private var photo: PhotosPickerItem?
    @State private var speech = PhoneSpeech()
    @AppStorage(PhoneSetting.voiceGesture) private var gesture = VoiceGesture.tap
    @GestureState private var holding = false
    @State private var outbox = false

    var body: some View {
        let count = model.mail.store.queue.filter { $0.address == address }.count
        VStack(alignment: .leading, spacing: 4) {
            if !files.isEmpty {
                ScrollView(.horizontal) {
                    HStack {
                        ForEach(files.indices, id: \.self) { index in
                            Button { files.remove(at: index) } label: {
                                Label(files[index].name, systemImage: "xmark.circle")
                            }
                        }
                    }
                }
            }
            if expanded || speech.phase != .idle {
                ViewThatFits(in: .horizontal) {
                    controls.fixedSize(horizontal: true, vertical: false)
                    ScrollView(.horizontal, showsIndicators: false) { controls }
                }
            }
            if count > 0 {
                Button("待发 \(count)") { outbox = true }.frame(minHeight: 44)
            }
            switch speech.phase {
            case .idle: EmptyView()
            case .starting: ProgressView()
            case .listening: ListeningLine(words: speech.words, level: speech.level)
            case .finishing: Text(speech.words.isEmpty ? String(localized: "正在转成文字…") : speech.words).lineLimit(3)
            case .failed: Text("没能转成文字，录音还在。点「重试」再试一次。").foregroundStyle(Pc.danger)
            }
        }
        .font(.footnote)
        .padding(.horizontal, 16)
        .padding(.top, expanded || !files.isEmpty ? 6 : 0)
        .tint(Pc.accent)
        .sheet(isPresented: $outbox) { NavigationStack { OutboxPanel() } }
        .onDisappear { speech.cancel() }
        .onChange(of: holding) {
            if holding { begin() } else { finish() }
        }
        // The app goes away while recording: keep what was said.
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.didEnterBackgroundNotification)) { _ in finish() }
        .task(id: photo) {
            guard let photo else { return }
            defer { self.photo = nil }
            do {
                guard let data = try await photo.loadTransferable(type: Data.self),
                      !Task.isCancelled, let image = UIImage(data: data) else { return }
                let scale = min(1, 3072 / max(1, max(image.size.width, image.size.height)))
                let size = CGSize(width: image.size.width * scale, height: image.size.height * scale)
                let format = UIGraphicsImageRendererFormat()
                format.scale = 1
                let jpeg = UIGraphicsImageRenderer(size: size, format: format).jpegData(withCompressionQuality: 0.88) { _ in
                    image.draw(in: CGRect(origin: .zero, size: size))
                }
                try add(ChatFile(name: "photo-\(UUID().uuidString.prefix(8)).jpg", data: jpeg))
            } catch { model.report(error) }
        }
        .fileImporter(isPresented: $importing, allowedContentTypes: [.data], allowsMultipleSelection: true) { result in
            do {
                for url in try result.get() {
                    let scoped = url.startAccessingSecurityScopedResource()
                    defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                    let handle = try FileHandle(forReadingFrom: url)
                    defer { try? handle.close() }
                    try add(ChatFile(name: url.lastPathComponent, data: try handle.read(upToCount: (8 << 20) + 1) ?? Data()))
                }
            } catch { model.report(error) }
        }
    }

    private var controls: some View {
        HStack(spacing: 14) {
            PhotosPicker(selection: $photo, matching: .images) { Label("图片", systemImage: "photo").frame(minHeight: 44) }
            Button { importing = true } label: { Label("文件", systemImage: "paperclip").frame(minHeight: 44) }
            voiceButton.frame(minHeight: 44)
            if speech.phase != .idle { Button("取消") { speech.cancel() }.frame(minHeight: 44) }
            VisualMenu(draft: $text)
        }
        .buttonStyle(.plain)
        .foregroundStyle(Pc.accent)
    }

    private func add(_ file: ChatFile) throws {
        var value = ChatDraft(text, files: files)
        try value.add(file)
        files = value.files
        expanded = false
    }

    @ViewBuilder private var voiceButton: some View {
        if speech.phase == .failed {
            Button("重试", systemImage: "arrow.clockwise") { speech.retry() }
        } else if gesture == .hold {
            Label(holding ? "松开结束" : "按住说话", systemImage: holding ? "waveform" : "mic")
                .foregroundStyle(Pc.accent)
                .frame(minHeight: 32)
                .contentShape(Rectangle())
                .gesture(DragGesture(minimumDistance: 0).updating($holding) { _, on, _ in on = true })
                .accessibilityAddTraits(.isButton)
                .accessibilityAction { if speech.phase == .idle { begin() } else { finish() } }
                .accessibilityIdentifier("voice-button")
        } else {
            Button { if speech.phase == .idle { begin() } else { finish() } } label: {
                if speech.phase == .idle { Label("语音", systemImage: "mic") }
                else { Label("结束", systemImage: "stop.circle") }
            }
            .disabled(speech.phase == .finishing)
            .accessibilityIdentifier("voice-button")
        }
    }

    private func begin() {
        guard speech.phase == .idle else { return }
        let defaults = UserDefaults.standard
        let silence = gesture == .tap ? defaults.integer(forKey: PhoneSetting.voiceSilence) : 0
        let language = defaults.string(forKey: PhoneSetting.voiceLanguage) ?? ""
        let workspace = address.workspace
        speech.onWords = { words in
            if let last = text.last, !last.isWhitespace, last.isASCII { text += " " }
            text += words
        }
        speech.onProblem = { model.report($0) }
        let computer = defaults.string(forKey: PhoneSetting.voiceEngine) == VoiceEngine.computer.rawValue
            && model.synced && !model.readOnly ? try? model.live() : nil
        speech.start(locale: language.isEmpty ? .current : Locale(identifier: language), silence: silence, computer: computer) {
            try await model.live().transcribe($0, workspace: workspace)
        }
    }

    private func finish() { speech.finish() }
}

/// Listens, and hands over the words when told to stop, after a silence, or
/// at the longest recording the computer takes. The phone recognizes while
/// it listens; a computer gets the whole recording afterwards.
@MainActor @Observable
private final class PhoneSpeech {
    enum Phase { case idle, starting, listening, finishing, failed }

    private(set) var phase = Phase.idle
    private(set) var words = ""
    private(set) var level = 0.0
    @ObservationIgnored var onWords: (String) -> Void = { _ in }
    @ObservationIgnored var onProblem: (Error) -> Void = { _ in }
    private var generation = 0
    private var engine: AVAudioEngine?
    private var task: SFSpeechRecognitionTask?
    private var request: SFSpeechAudioBufferRecognitionRequest?
    private var recording: Recording?
    private var transcribe: (Data) async throws -> String = { _ in "" }
    private var gate = SilenceGate(seconds: 0, at: .now)
    private var watch: Task<Void, Never>?

    /// computer is the one to recognize, if it can; else the phone does.
    func start(locale: Locale, silence: Int, computer: RemoteSession?, transcribe: @escaping (Data) async throws -> String) {
        guard phase == .idle else { return }
        phase = .starting
        self.transcribe = transcribe
        let token = generation
        Task {
            do {
                var remote = false
                if let computer { remote = (try? await computer.voiceStatus())?.ready == true }
                guard token == generation else { return }
                try await listen(token, locale: locale, silence: silence, remote: remote)
            } catch {
                guard token == generation else { return }
                cancel()
                onProblem(error)
            }
        }
    }

    private func listen(_ token: Int, locale: Locale, silence: Int, remote: Bool) async throws {
        guard await AVAudioApplication.requestRecordPermission() else {
            throw AlcoveError.refused(String(localized: "请在系统设置中允许麦克风和语音识别"))
        }
        var recognizer: SFSpeechRecognizer?
        if !remote {
            let status = await withCheckedContinuation { continuation in
                SFSpeechRecognizer.requestAuthorization { continuation.resume(returning: $0) }
            }
            guard status == .authorized else { throw AlcoveError.refused(String(localized: "请在系统设置中允许麦克风和语音识别")) }
            recognizer = SFSpeechRecognizer(locale: locale)
            guard let recognizer, recognizer.isAvailable, recognizer.supportsOnDeviceRecognition else {
                throw AlcoveError.refused(String(localized: "当前语言的设备端语音识别不可用"))
            }
        }
        guard token == generation else { return }
        let audio = AVAudioSession.sharedInstance()
        try audio.setCategory(.record, mode: .measurement)
        try audio.setActive(true)
        let engine = AVAudioEngine()
        self.engine = engine
        let node = engine.inputNode
        let format = node.outputFormat(forBus: 0)
        guard format.sampleRate > 0 && format.channelCount > 0 else {
            throw AlcoveError.refused(String(localized: "麦克风不可用"))
        }
        let append: (AVAudioPCMBuffer) -> Void
        if let recognizer {
            let request = SFSpeechAudioBufferRecognitionRequest()
            request.requiresOnDeviceRecognition = true
            request.shouldReportPartialResults = true
            self.request = request
            append = { request.append($0) }
            task = recognizer.recognitionTask(with: request) { [weak self] result, error in
                Task { @MainActor in self?.heard(result, error, token) }
            }
        } else {
            guard let recording = Recording(from: format) else { throw AlcoveError.refused(String(localized: "麦克风不可用")) }
            self.recording = recording
            append = { recording.append($0) }
        }
        node.installTap(onBus: 0, bufferSize: 1024, format: format) { [weak self] buffer, _ in
            append(buffer)
            let level = buffer.level
            Task { @MainActor in
                guard let self, self.generation == token else { return }
                guard self.phase == .listening else { return }
                self.gate.heard(level: level, at: .now)
                let peak = min(1, Double(level).squareRoot() * 2.5)
                self.level += (peak - self.level) * (peak > self.level ? 0.55 : 0.16)
            }
        }
        try engine.start()
        gate = SilenceGate(seconds: silence, at: .now)
        phase = .listening
        watch = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .milliseconds(200))
                guard let self, self.generation == token, self.phase == .listening else { return }
                if self.gate.expired(at: .now) || self.recording?.full == true { self.finish(); return }
            }
        }
    }

    private func heard(_ result: SFSpeechRecognitionResult?, _ error: Error?, _ token: Int) {
        guard generation == token else { return }
        if let result {
            words = result.bestTranscription.formattedString
            gate.heard(words: words, at: .now)
        }
        guard result?.isFinal == true || error != nil else { return }
        // Silence is an error to the recognizer, not to whoever said nothing.
        let silent = phase == .finishing && words.isEmpty
        deliver(words)
        if let error, !silent { onProblem(error) }
    }

    /// Stops listening and takes what was said.
    func finish() {
        switch phase {
        case .starting: cancel() // Let go before it listened.
        case .listening:
            phase = .finishing
            let token = generation
            stopAudio()
            if recording != nil { retry(); return }
            request?.endAudio()
            // The last words come a moment after the sound.
            watch = Task { [weak self] in
                try? await Task.sleep(for: .seconds(2))
                guard let self, self.generation == token else { return }
                self.deliver(self.words)
            }
        case .idle, .finishing, .failed: break
        }
    }

    /// Sends the recording, again if it failed.
    func retry() {
        guard let audio = recording?.audio else { return }
        guard !audio.isEmpty else { cancel(); return }
        phase = .finishing
        let token = generation
        Task {
            do {
                let text = try await transcribe(audio)
                guard token == generation else { return }
                deliver(text.trimmingCharacters(in: .whitespacesAndNewlines))
            } catch {
                guard token == generation else { return }
                phase = .failed
                onProblem(error)
            }
        }
    }

    private func deliver(_ words: String) {
        cancel()
        if !words.isEmpty { onWords(words) }
    }

    private func stopAudio() {
        level = 0
        watch?.cancel()
        watch = nil
        guard let engine else { return }
        engine.stop()
        engine.inputNode.removeTap(onBus: 0)
        self.engine = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    func cancel() {
        generation += 1
        stopAudio()
        task?.cancel()
        task = nil
        request = nil
        recording = nil
        words = ""
        phase = .idle
    }
}

private extension AVAudioPCMBuffer {
    /// RMS of the first channel, 0 to 1.
    var level: Float {
        guard let samples = floatChannelData?[0], frameLength > 0 else { return 0 }
        var sum: Float = 0
        for i in 0..<Int(frameLength) { sum += samples[i * stride] * samples[i * stride] }
        return (sum / Float(frameLength)).squareRoot()
    }
}

/// What the microphone heard, as the computer takes it: mono 16 kHz, 16-bit.
/// Appended to on the audio thread, read on the main one.
private final class Recording: @unchecked Sendable {
    private static let limit = 4 * 60 * 16000 * 2
    private let lock = NSLock()
    private let converter: AVAudioConverter
    private let target: AVAudioFormat
    private var bytes = Data()

    init?(from format: AVAudioFormat) {
        guard let target = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: true),
              let converter = AVAudioConverter(from: format, to: target) else { return nil }
        self.target = target
        self.converter = converter
    }

    var audio: Data { lock.withLock { bytes } }
    var full: Bool { lock.withLock { bytes.count >= Self.limit } }

    func append(_ buffer: AVAudioPCMBuffer) {
        let frames = AVAudioFrameCount(Double(buffer.frameLength) * target.sampleRate / buffer.format.sampleRate) + 32
        guard let out = AVAudioPCMBuffer(pcmFormat: target, frameCapacity: frames) else { return }
        var given = false
        converter.convert(to: out, error: nil) { _, status in
            if given { status.pointee = .noDataNow; return nil }
            given = true
            status.pointee = .haveData
            return buffer
        }
        guard let samples = out.int16ChannelData?[0], out.frameLength > 0 else { return }
        let new = Data(bytes: samples, count: Int(out.frameLength) * 2)
        lock.withLock { bytes.append(new.prefix(Self.limit - bytes.count)) }
    }
}
