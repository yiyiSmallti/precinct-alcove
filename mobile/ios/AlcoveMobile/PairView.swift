import AlcoveKit
import SwiftUI

/// Pairs the phone with a desktop from the one-time code in the desktop's
/// 设置 › 设备 › 快速配对: scan its QR code or paste the text.
struct PairView: View {
    var onboarding = false
    @Environment(AppModel.self) private var model
    @State private var code = ""
    @State private var name = ""
    @State private var busy = false
    @State private var error: String?
    @FocusState private var typing: Bool

    private var paired: TrustedDesktop? { model.unverified }

    var body: some View {
        ScrollView {
            if let paired {
                SafetyCheck(desk: paired, phone: model.identity?.fingerprint ?? "")
            } else {
                form
            }
        }
        .scrollDismissesKeyboard(.interactively)
        .pcGround()
        .safeAreaInset(edge: .bottom) { bottomBar }
        .navigationTitle(onboarding ? "" : paired == nil ? String(localized: "添加电脑") : String(localized: "核对安全码"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar(onboarding ? .hidden : .automatic, for: .navigationBar)
        .navigationBarBackButtonHidden(busy || paired != nil)
        .onAppear { if name.isEmpty { name = model.phoneName } }
        .animation(.snappy(duration: 0.3), value: paired?.id)
    }

    // MARK: the form

    private var form: some View {
        VStack(alignment: .leading, spacing: 14) {
            hero
            DesktopPath()
            HStack {
                Text("2 · 用手机扫描二维码").font(.subheadline.weight(.semibold))
                Spacer()
                Button("改用配对码") { typing = true }
                    .font(.subheadline)
                    .frame(minHeight: 44)
                    .disabled(busy)
            }
            QRScanBox(ratio: 1.2, paused: busy || typing) { scanned in
                code = scanned
                Task { await pair() }
            }
            VStack(alignment: .leading, spacing: 14) {
                HStack(spacing: 10) {
                    Rectangle().fill(Pc.line).frame(height: 1)
                    Text("或者粘贴配对码").font(.footnote).foregroundStyle(Pc.ink3).fixedSize()
                    Rectangle().fill(Pc.line).frame(height: 1)
                }
                HStack(spacing: 8) {
                    TextField("alcove-pair:v1:…", text: $code)
                        .font(.pcMono)
                        .truncationMode(.middle)
                        .focused($typing)
                        .accessibilityIdentifier("pair-code")
                        // Pinyin and other IMEs hold typed Latin text as
                        // uncommitted input and turn ':' into '：'.
                        .keyboardType(.asciiCapable)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .padding(.horizontal, 12)
                        .padding(.vertical, 11)
                        .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
                        .overlay(RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous).strokeBorder(typing ? Pc.accent : Pc.line, lineWidth: 1))
                    PasteControl { code = $0.trimmingCharacters(in: .whitespacesAndNewlines) }
                }
                VStack(alignment: .leading, spacing: 6) {
                    Text("手机名字").font(.footnote).foregroundStyle(Pc.ink2)
                    HStack(spacing: 10) {
                        Image(systemName: "iphone").scaledFont(15).foregroundStyle(Pc.ink3).accessibilityHidden(true)
                        TextField("我的 iPhone", text: $name)
                            .submitLabel(.done)
                    }
                    .padding(.horizontal, 12)
                    .frame(minHeight: 44)
                    .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous).strokeBorder(Pc.line, lineWidth: 1))
                }
            }
        }
        .padding(.horizontal, 20)
        .padding(.top, onboarding ? 28 : 12)
        .padding(.bottom, 12)
    }

    @ViewBuilder
    private var hero: some View {
        if onboarding {
            VStack(alignment: .leading, spacing: 14) {
                PairEmblem(typing: typing)
                    .padding(.leading, -4)
                Text("连接你的电脑").font(.pcGreeting).foregroundStyle(Pc.ink)
            }
        }
    }

    // MARK: the bottom bar

    @ViewBuilder
    private var bottomBar: some View {
        VStack(spacing: 4) {
            if let error { Banner(tone: .failed, text: error) {} }
            if let paired {
                Button("一致，开始使用") {
                    model.finishPairing()
                }
                .buttonStyle(.pcPrimary)
                .accessibilityIdentifier("pair-confirm")
                MismatchButton(desk: paired) {
                    let done = String(localized: "已取消配对 · 也请在电脑上撤销这部手机")
                    model.forget(paired.id)
                    code = ""
                    // With other computers left, the tabs come back instead.
                    if model.onboarding { error = done } else { model.notice = done }
                }
            } else {
                Button {
                    typing = false
                    Task { await pair() }
                } label: {
                    if busy {
                        HStack(spacing: 8) { Spinner(size: 16, color: Pc.ink3); Text("正在建立加密连接…") }
                    } else {
                        Text("使用配对码连接")
                    }
                }
                .buttonStyle(.pcPrimary)
                .disabled(busy || code.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                .accessibilityIdentifier("pair-submit")
            }
        }
        .padding(.horizontal, 20)
        .padding(.top, 12)
        .padding(.bottom, 8)
        .background {
            LinearGradient(colors: [Pc.ground.opacity(0), Pc.ground], startPoint: .top, endPoint: .init(x: 0.5, y: 0.3))
                .ignoresSafeArea()
        }
    }

    private func pair() async {
        guard !busy else { return }
        busy = true
        error = nil
        model.rename(name)
        do {
            try await model.pair(code: code)
        } catch {
            self.error = String(localized: "配对失败：\(error.localizedDescription)")
        }
        busy = false
    }
}

/// Where the pairing code is made on the desktop.
private struct DesktopPath: View {
    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: "desktopcomputer")
                .font(.subheadline)
                .foregroundStyle(Pc.accent)
                .frame(width: 32, height: 32)
                .background(Pc.accent.opacity(0.12), in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 4) {
                Text("1 · 在电脑上打开 Alcove").fontWeight(.semibold)
                Text("设置 › 设备 › 生成配对码")
            }
            .font(.subheadline)
            .foregroundStyle(Pc.ink)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale))
        .accessibilityElement(children: .combine)
        .accessibilityLabel("在电脑上打开 设置 › 设备 › 生成配对码")
    }
}

/// After pairing: both ends show the same safety number when nobody sits in
/// the middle.
private struct SafetyCheck: View {
    var desk: TrustedDesktop
    var phone: String
    @State private var showPrints = false

    var body: some View {
        let groups = desk.safetyNumber.split(separator: "-").map(String.init)
        VStack(alignment: .leading, spacing: 24) {
            VStack(alignment: .leading, spacing: 14) {
                Image(systemName: "checkmark.shield.fill")
                    .font(.system(size: 26))
                    .foregroundStyle(Pc.done)
                    .frame(width: 56, height: 56)
                    .background(Pc.done.opacity(0.12), in: Circle())
                    .accessibilityHidden(true)
                Text("已和「\(desk.deviceName)」配对").font(.pcGreeting).foregroundStyle(Pc.ink)
                    .fixedSize(horizontal: false, vertical: true)
            }
            VStack(alignment: .leading, spacing: 14) {
                Text("安全码").font(.footnote.weight(.semibold)).foregroundStyle(Pc.ink3)
                LazyVGrid(columns: [GridItem(.flexible(), spacing: 10), GridItem(.flexible(), spacing: 10)], spacing: 10) {
                    ForEach(Array(groups.enumerated()), id: \.offset) { _, g in
                        Text(g)
                            .scaledFont(22, weight: .semibold, design: .monospaced, relativeTo: .title2)
                            .lineLimit(1).minimumScaleFactor(0.5)
                            .foregroundStyle(Pc.ink)
                            .tracking(1.5)
                            .frame(maxWidth: .infinity)
                            .padding(.horizontal, 6)
                            .frame(minHeight: 56)
                            .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
                    }
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(desk.safetyNumber)
                .accessibilityIdentifier("pair-safety")
                if desk.isDemo {
                    HStack(alignment: .top, spacing: 10) {
                        Image(systemName: "play.display").scaledFont(14, relativeTo: .footnote).foregroundStyle(Pc.ink3).frame(minWidth: 20).accessibilityHidden(true)
                        Text("这是演示电脑：它在手机里模拟，没有连接任何真实电脑，安全码只作展示。不需要时，可以像其他电脑一样在设置里忘记它。")
                            .font(.footnote)
                            .foregroundStyle(Pc.ink2)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .accessibilityIdentifier("pair-demo")
                } else {
                    HStack(alignment: .top, spacing: 10) {
                        Image(systemName: "desktopcomputer").scaledFont(14, relativeTo: .footnote).foregroundStyle(Pc.ink3).frame(minWidth: 20).accessibilityHidden(true)
                        Text("电脑：设置 › 设备 › 已信任设备")
                            .font(.footnote)
                            .foregroundStyle(Pc.ink2)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    HStack(alignment: .top, spacing: 10) {
                        Image(systemName: desk.reachableOutside ? "globe" : "wifi").scaledFont(14, relativeTo: .footnote).foregroundStyle(Pc.ink3).frame(minWidth: 20).accessibilityHidden(true)
                        Text(desk.reachableOutside
                             ? NSLocalizedString(desk.reachNote, comment: "")
                             : String(localized: "这台电脑只开了局域网连接：手机离开这个网络后一般连不上。要在外面也能连，在电脑上打开 设置 › 设备 ›「通过 Alcove 服务从外网连接」，或者设置中继，再重新配对。"))
                            .font(.footnote)
                            .foregroundStyle(Pc.ink2)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .accessibilityIdentifier("pair-reach")
                }
                Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale)
                Button {
                    withAnimation(.snappy(duration: 0.22)) { showPrints.toggle() }
                } label: {
                    HStack {
                        Text("设备指纹").font(.footnote.weight(.medium)).foregroundStyle(Pc.ink2)
                        Spacer()
                        Image(systemName: "chevron.right")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(Pc.ink3)
                            .rotationEffect(.degrees(showPrints ? 90 : 0))
                            .accessibilityHidden(true)
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                if showPrints {
                    VStack(alignment: .leading, spacing: 10) {
                        fingerprint(String(localized: "这台电脑"), desk.fingerprint)
                        fingerprint(String(localized: "这部手机"), phone)
                    }
                }
            }
            .padding(16)
            .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous).strokeBorder(Pc.line, lineWidth: 1 / UIScreen.main.scale))
        }
        .padding(.horizontal, 20)
        .padding(.top, 28)
        .padding(.bottom, 12)
    }

    private func fingerprint(_ who: String, _ fp: String) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(who).font(.caption).foregroundStyle(Pc.ink3)
            Text(fp).font(.pcMonoSmall).foregroundStyle(Pc.ink2).textSelection(.enabled)
        }
    }
}

/// The way out when the numbers differ: forget this desktop on the phone.
private struct MismatchButton: View {
    var desk: TrustedDesktop
    var cancel: () -> Void
    @State private var asking = false

    var body: some View {
        Button("不一致，取消配对") { asking = true }
            .font(.subheadline.weight(.medium))
            .foregroundStyle(Pc.danger)
            .frame(maxWidth: .infinity)
            .frame(minHeight: 40)
            .confirmationDialog("取消和「\(desk.deviceName)」的配对？", isPresented: $asking, titleVisibility: .visible) {
                Button("取消配对", role: .destructive, action: cancel)
            } message: {
                Text("这会删除手机上与这台电脑相关的项目列表、草稿、待发送消息和附件，无法恢复。请同时在电脑上撤销这部手机。")
            }
    }
}

/// The system paste control: it reads the clipboard without the "allow
/// paste" prompt a programmatic read triggers. Drawn as a 淡墨 block with ink
/// text (SwiftUI's PasteButton forces white on a filled tint), so 配对 stays
/// the one filled accent.
private struct PasteControl: UIViewRepresentable {
    var onPaste: (String) -> Void

    func makeCoordinator() -> Target { Target() }

    func makeUIView(context: Context) -> UIPasteControl {
        let c = UIPasteControl.Configuration()
        c.displayMode = .labelOnly
        c.cornerStyle = .fixed
        c.cornerRadius = Pc.rCard
        c.baseBackgroundColor = Pc.btnOnPaperUI
        c.baseForegroundColor = Pc.inkUI
        let v = UIPasteControl(configuration: c)
        v.target = context.coordinator
        v.accessibilityIdentifier = "pair-paste"
        context.coordinator.onPaste = onPaste
        return v
    }

    func updateUIView(_ v: UIPasteControl, context: Context) {
        context.coordinator.onPaste = onPaste
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: UIPasteControl, context: Context) -> CGSize? {
        let s = uiView.intrinsicContentSize
        return CGSize(width: max(s.width, 64), height: max(s.height, 44))
    }

    final class Target: UIResponder {
        var onPaste: ((String) -> Void)?

        override init() {
            super.init()
            pasteConfiguration = UIPasteConfiguration(forAccepting: NSString.self)
        }

        override func paste(itemProviders: [NSItemProvider]) {
            guard let p = itemProviders.first(where: { $0.canLoadObject(ofClass: NSString.self) }) else { return }
            _ = p.loadObject(ofClass: NSString.self) { [weak self] s, _ in
                guard let s = s as? String else { return }
                DispatchQueue.main.async { self?.onPaste?(s) }
            }
        }
    }
}
