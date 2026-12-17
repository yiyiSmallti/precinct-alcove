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
    @State private var importing = false
    @State private var photo: PhotosPickerItem?
    @State private var speech = PhoneSpeech()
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
            HStack(spacing: 16) {
                PhotosPicker(selection: $photo, matching: .images) { Label("图片", systemImage: "photo") }
                Button("文件", systemImage: "paperclip") { importing = true }
                Button {
                    if speech.active { finish() }
                    else {
                        Task {
                            do { try await speech.start() }
                            catch { speech.cancel(); model.report(error) }
                        }
                    }
                } label: {
                    if speech.active { Label("结束", systemImage: "stop.circle") }
                    else { Label("语音", systemImage: "mic") }
                }
                if speech.active { Button("取消") { speech.cancel() } }
                Spacer(minLength: 0)
                if count > 0 { Button("待发 \(count)") { outbox = true } }
            }
            .frame(minHeight: 32)
            if speech.active {
                Text(speech.words.isEmpty ? String(localized: "正在听…") : speech.words).lineLimit(3)
            }
            if let problem = model.mail.storageError { Text(problem).foregroundStyle(.red) }
        }
        .font(.footnote)
        .padding(.horizontal, 16)
        .padding(.top, 6)
        .tint(Pc.accent)
        .sheet(isPresented: $outbox) { NavigationStack { OutboxPanel() } }
        .onDisappear { speech.cancel() }
        .onChange(of: speech.finished) { if speech.finished { finish() } }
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

    private func add(_ file: ChatFile) throws {
        var value = ChatDraft(text, files: files)
        try value.add(file)
        files = value.files
    }

    private func finish() {
        if let error = speech.problem { model.report(error) }
        let words = speech.words
        speech.cancel()
        if !words.isEmpty {
            if let last = text.last, !last.isWhitespace, last.isASCII { text += " " }
            text += words
        }
    }
}

@MainActor @Observable
private final class PhoneSpeech {
    var active = false
    var finished = false
    var words = ""
    var problem: Error?
    private var generation = 0
    private var engine: AVAudioEngine?
    private var task: SFSpeechRecognitionTask?
    private var request: SFSpeechAudioBufferRecognitionRequest?

    func start() async throws {
        guard !active else { return }
        active = true
        let token = generation
        let status = await withCheckedContinuation { continuation in
            SFSpeechRecognizer.requestAuthorization { continuation.resume(returning: $0) }
        }
        guard status == .authorized, await AVAudioApplication.requestRecordPermission() else {
            throw AlcoveError.refused(String(localized: "请在系统设置中允许麦克风和语音识别"))
        }
        guard token == generation else { return }
        guard let recognizer = SFSpeechRecognizer(locale: .current), recognizer.isAvailable, recognizer.supportsOnDeviceRecognition else {
            throw AlcoveError.refused(String(localized: "当前语言的设备端语音识别不可用"))
        }
        let audio = AVAudioSession.sharedInstance()
        try audio.setCategory(.record, mode: .measurement)
        try audio.setActive(true)
        let engine = AVAudioEngine()
        let node = engine.inputNode
        let format = node.outputFormat(forBus: 0)
        guard format.sampleRate > 0 && format.channelCount > 0 else {
            try? audio.setActive(false)
            throw AlcoveError.refused(String(localized: "麦克风不可用"))
        }
        let request = SFSpeechAudioBufferRecognitionRequest()
        request.requiresOnDeviceRecognition = true
        request.shouldReportPartialResults = true
        self.request = request
        self.engine = engine
        node.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in request.append(buffer) }
        task = recognizer.recognitionTask(with: request) { [weak self] result, error in
            Task { @MainActor in
                guard let self, self.generation == token else { return }
                if let result { self.words = result.bestTranscription.formattedString }
                self.problem = error
                self.finished = result?.isFinal == true || error != nil
            }
        }
        try engine.start()
    }

    func cancel() {
        generation += 1
        if let engine {
            engine.stop()
            engine.inputNode.removeTap(onBus: 0)
            request?.endAudio()
            task?.cancel()
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        }
        engine = nil
        task = nil
        request = nil
        words = ""
        problem = nil
        active = false
        finished = false
    }
}
