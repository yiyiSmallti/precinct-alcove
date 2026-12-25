import AlcoveKit
import Speech
import SwiftUI

/// The pages of 设置.
enum SettingsPage: String, CaseIterable {
    case appearance, chat, alerts, voice, terminal, links
    case computer, projects, desktops
    case phone, connection, about

    var title: String {
        switch self {
        case .appearance: return String(localized: "外观")
        case .chat: return String(localized: "聊天")
        case .alerts: return String(localized: "通知")
        case .voice: return String(localized: "语音输入")
        case .terminal: return String(localized: "终端")
        case .links: return String(localized: "链接")
        case .computer: return String(localized: "电脑上的设置")
        case .projects: return String(localized: "项目")
        case .desktops: return String(localized: "已配对的电脑")
        case .phone: return String(localized: "这部手机")
        case .connection: return String(localized: "连接与诊断")
        case .about: return String(localized: "关于")
        }
    }

    var icon: String {
        switch self {
        case .appearance: return "circle.lefthalf.filled"
        case .chat: return "textformat.size"
        case .alerts: return "bell"
        case .voice: return "mic"
        case .terminal: return "terminal"
        case .links: return "link"
        case .computer: return "desktopcomputer"
        case .projects: return "folder"
        case .desktops: return "laptopcomputer.and.iphone"
        case .phone: return "iphone"
        case .connection: return "stethoscope"
        case .about: return "info.circle"
        }
    }
}

struct SettingsPageView: View {
    var page: SettingsPage
    @Binding var path: [Route]

    var body: some View {
        Group {
            switch page {
            case .appearance: AppearanceSettings()
            case .chat: ChatSettings()
            case .alerts: AlertSettings()
            case .voice: VoiceSettings()
            case .terminal: TerminalSettingsForm().pcGround()
            case .links: LinkSettings()
            case .computer: ComputerSettings()
            case .projects: ProjectSettings()
            case .desktops: DesktopsSettings(path: $path)
            case .phone: PhoneSettings()
            case .connection: ConnectionSettings()
            case .about: AboutSettings()
            }
        }
        .navigationTitle(page.title)
        .navigationBarTitleDisplayMode(.inline)
    }
}

// MARK: - Parts

struct SettingsScroll<Content: View>: View {
    @ViewBuilder var content: Content

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 10) { content }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.bottom, 24)
        }
        .pcGround()
    }
}

struct SettingsNote: View {
    private let text: Text
    init(_ key: LocalizedStringKey) { text = Text(key) }
    init(verbatim: String) { text = Text(verbatim: verbatim) }

    var body: some View {
        text.font(.caption).foregroundStyle(Pc.ink3).padding(.horizontal, 4)
            .fixedSize(horizontal: false, vertical: true)
    }
}

/// One of a few choices, picked from a menu.
private struct ChoiceRow<Value: Hashable>: View {
    var title: String
    var icon: String
    var options: [(Value, String)]
    @Binding var selection: Value

    var body: some View {
        Menu {
            Picker(LocalizedStringKey(title), selection: $selection) {
                ForEach(options, id: \.0) { Text($0.1).tag($0.0) }
            }
        } label: {
            ValueRow(title: title, icon: icon) {
                MenuValue(text: options.first { $0.0 == selection }?.1 ?? "")
            }
        }
        .tint(Pc.ink)
    }
}

private struct ToggleRow: View {
    var title: String
    var icon: String
    var id: String
    @Binding var on: Bool

    var body: some View {
        ValueRow(title: title, icon: icon) { Toggle(LocalizedStringKey(title), isOn: $on).labelsHidden().tint(Pc.accent).accessibilityIdentifier(id) }
    }
}

private struct SizeRow: View {
    var title: String
    var icon: String
    @Binding var size: Double
    var range: ClosedRange<Double>

    var body: some View {
        ValueRow(title: title, icon: icon) {
            HStack(spacing: 10) {
                Text(verbatim: "\(Int(size))").font(.body.monospacedDigit()).foregroundStyle(Pc.ink2)
                Stepper(LocalizedStringKey(title), value: $size, in: range, step: 1).labelsHidden()
            }
        }
    }
}

/// A row that leads out of the app, or does something at once.
private struct ActionLabel: View {
    var title: String
    var icon: String
    var trailing = "arrow.up.right"

    var body: some View {
        ValueRow(title: title, icon: icon) {
            if !trailing.isEmpty { Image(systemName: trailing).font(.footnote.weight(.semibold)).foregroundStyle(Pc.ink3).accessibilityHidden(true) }
        }
    }
}

private var systemSettings: URL { URL(string: UIApplication.openSettingsURLString)! }

// MARK: - Pages of the phone

private struct AppearanceSettings: View {
    @AppStorage(PhoneSetting.appearance) private var appearance = Appearance.system

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ChoiceRow(title: "颜色", icon: "circle.lefthalf.filled", options: [
                    (.system, String(localized: "跟随系统")), (.light, String(localized: "浅色")), (.dark, String(localized: "深色")),
                ], selection: $appearance)
                .accessibilityIdentifier("settings-appearance")
                GroupDivider(inset: 60)
                Link(destination: systemSettings) { ActionLabel(title: "语言", icon: "globe") }
            }
            .padding(.top, 12)
            SettingsNote("语言在 iPhone 的系统设置里更改。终端画面始终是深色。")
        }
    }
}

private struct ChatSettings: View {
    @AppStorage(PhoneSetting.chatSize) private var size = ChatText.defaultSize
    @AppStorage(PhoneSetting.chatSpacing) private var spacing = ChatText.Spacing.standard
    @AppStorage(PhoneSetting.chatCodeSize) private var code = ChatText.defaultCodeSize
    @AppStorage(PhoneSetting.sessionView) private var view = SessionView.chat
    @AppStorage(PhoneSetting.returnKey) private var returnKey = ReturnKey.newline

    var body: some View {
        SettingsScroll {
            SectionTitle("预览")
            AssistantText(text: [String(localized: "改好了，两个测试都通过。"), "```\nswift test\n```", String(localized: "要不要现在提交？")].joined(separator: "\n\n"),
                          streaming: false)
                .padding(16)
                .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
                .accessibilityIdentifier("settings-chat-preview")
            SectionTitle("文字")
            PaperGroup {
                SizeRow(title: "字号", icon: "textformat.size", size: $size, range: ChatText.sizes)
                    .accessibilityIdentifier("settings-chat-size")
                GroupDivider(inset: 60)
                ChoiceRow(title: "行距", icon: "arrow.up.and.down.text.horizontal", options: [
                    (.compact, String(localized: "紧凑")), (.standard, String(localized: "标准")), (.relaxed, String(localized: "宽松")),
                ], selection: $spacing)
                .accessibilityIdentifier("settings-chat-spacing")
                GroupDivider(inset: 60)
                SizeRow(title: "代码字号", icon: "chevron.left.forwardslash.chevron.right", size: $code, range: ChatText.codeSizes)
                    .accessibilityIdentifier("settings-chat-code")
            }
            SectionTitle("会话")
            PaperGroup {
                ChoiceRow(title: "打开终端会话时先看", icon: "rectangle.2.swap", options: [
                    (.chat, String(localized: "对话")), (.terminal, String(localized: "终端画面")),
                ], selection: $view)
                .accessibilityIdentifier("settings-session-view")
                GroupDivider(inset: 60)
                ChoiceRow(title: "键盘回车键", icon: "return", options: [
                    (.newline, String(localized: "换行")), (.send, String(localized: "发送")),
                ], selection: $returnKey)
                .accessibilityIdentifier("settings-return-key")
            }
            SettingsNote("终端会话指 Claude、Codex 等在电脑终端里运行的会话，右上角的按钮可以随时切换。接着实体键盘时，Shift 加回车换行，Command 加回车发送。")
        }
    }
}

private struct AlertSettings: View {
    @Environment(AppModel.self) private var model
    @AppStorage(PhoneSetting.quietInApp) private var quiet = false
    @State private var testing = false
    @State private var testProblem: String?

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ToggleRow(title: "后台推送", icon: "bell", id: "settings-push-toggle", on: Binding(
                    get: { model.pushEnabled },
                    set: { enabled in Task { await model.changePush(enabled) } }
                ))
                .disabled(model.pushBusy)
                GroupDivider(inset: 60)
                ToggleRow(title: "使用 App 时也提醒", icon: "iphone.radiowaves.left.and.right", id: "settings-alerts-foreground",
                          on: Binding(get: { !quiet }, set: { quiet = !$0 }))
            }
            .padding(.top, 12)
            SettingsNote(verbatim: model.pushStatus.isEmpty
                ? String(localized: "在这部手机上接收所有已配对且支持推送的电脑发来的通知。")
                : model.pushStatus)

            SectionTitle("提醒哪些事")
            PaperGroup {
                ForEach(AlertCategory.allCases, id: \.self) { category in
                    if category != AlertCategory.allCases.first { GroupDivider(inset: 60) }
                    ToggleRow(title: category.title, icon: category.icon, id: "settings-alert-\(category.rawValue)", on: Binding(
                        get: { !model.mutedAlerts.contains(category) },
                        set: { model.setAlerts(category, on: $0) }
                    ))
                }
            }
            SettingsNote("关掉的类型不再推送，也不在 App 里弹出。「待办 › 通知」仍保留记录。")
            if model.pushEnabled, !model.mutedAlerts.isEmpty, !model.unfilteredNames.isEmpty {
                SettingsNote("\(model.unfilteredNames.joined(separator: "、")) 的版本较旧，仍会推送所有类型。更新电脑上的 Alcove 后生效。")
            }

            SectionTitle("检查")
            PaperGroup {
                Button {
                    testing = true
                    Task { testProblem = await model.testAlert(); testing = false }
                } label: { ActionLabel(title: "发一条测试通知", icon: "bell.badge", trailing: "") }
                .buttonStyle(RowButtonStyle())
                .disabled(testing)
                .accessibilityIdentifier("settings-alert-test")
                GroupDivider(inset: 60)
                Link(destination: systemSettings) { ActionLabel(title: "系统通知设置", icon: "gearshape") }
            }
            if let testProblem { SettingsNote(verbatim: testProblem) }
            else { SettingsNote("测试通知由手机自己发出，只检查系统是否允许显示。") }
        }
    }
}

private extension AlertCategory {
    var title: String {
        switch self {
        case .needsYou: return String(localized: "需要你处理")
        case .done: return String(localized: "任务完成")
        case .failed: return String(localized: "失败或停止")
        case .progress: return String(localized: "开始和追问")
        case .other: return String(localized: "看板和助手消息")
        }
    }

    var icon: String {
        switch self {
        case .needsYou: return "hand.raised"
        case .done: return "checkmark.circle"
        case .failed: return "exclamationmark.triangle"
        case .progress: return "play.circle"
        case .other: return "tray"
        }
    }
}

private struct VoiceSettings: View {
    @Environment(AppModel.self) private var model
    @AppStorage(PhoneSetting.voiceLanguage) private var language = ""
    @AppStorage(PhoneSetting.voiceGesture) private var gesture = VoiceGesture.tap
    @AppStorage(PhoneSetting.voiceSilence) private var silence = 0
    @AppStorage(PhoneSetting.voiceEngine) private var engine = VoiceEngine.phone
    @State private var languages: [String] = []
    /// nil while unknown.
    @State private var computer: Computer?

    private enum Computer { case ready(cloud: Bool), off, old, away }

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ChoiceRow(title: "在哪里识别", icon: "waveform", options: [
                    (.phone, String(localized: "手机")), (.computer, String(localized: "电脑")),
                ], selection: $engine)
                .accessibilityIdentifier("settings-voice-engine")
                if engine == .phone {
                    GroupDivider(inset: 60)
                    ChoiceRow(title: "说话的语言", icon: "character.bubble", options: [("", String(localized: "跟随手机"))] + choices.map { ($0, name($0)) },
                              selection: $language)
                    .accessibilityIdentifier("settings-voice-language")
                }
            }
            .padding(.top, 12)
            engineNote
            PaperGroup {
                ChoiceRow(title: "操作方式", icon: "hand.tap", options: [
                    (.tap, String(localized: "点一下开始")), (.hold, String(localized: "按住说话")),
                ], selection: $gesture)
                .accessibilityIdentifier("settings-voice-gesture")
                if gesture == .tap {
                    GroupDivider(inset: 60)
                    ChoiceRow(title: "没声音时停止", icon: "timer", options: VoiceSilence.choices.map {
                        ($0, $0 == 0 ? String(localized: "不自动停止") : String(localized: "\($0) 秒后"))
                    }, selection: $silence)
                    .accessibilityIdentifier("settings-voice-silence")
                }
            }
            .padding(.top, 8)
            SettingsNote("说完的文字会放进输入框，由你确认后发送。")
        }
        .task { languages = await Self.onDevice() }
        .task(id: model.synced) { await check() }
    }

    @ViewBuilder private var engineNote: some View {
        if engine == .phone {
            SettingsNote("录音只在手机上识别，不会发出去。")
        } else {
            switch computer {
            case .ready(let cloud):
                SettingsNote("录音加密发到电脑，按电脑的语音设置识别，说完后出文字。没连上时改用手机识别。")
                if cloud { SettingsNote("这台电脑使用在线识别服务，录音会交给该服务。") }
            case .off: SettingsNote("这台电脑还没有开启语音输入，会先用手机识别。在电脑的设置里开启后即可使用。")
            case .old: SettingsNote("这台电脑的 Alcove 版本较旧，会先用手机识别。更新后即可使用。")
            case .away: SettingsNote("还没连上电脑，会先用手机识别。")
            case nil: EmptyView()
            }
        }
    }

    /// A language chosen earlier stays listed even if its files are gone.
    private var choices: [String] { language.isEmpty || languages.contains(language) ? languages : [language] + languages }

    private func name(_ id: String) -> String { Locale.current.localizedString(forIdentifier: id) ?? id }

    private func check() async {
        guard model.synced, !model.readOnly, let session = try? model.live() else { computer = .away; return }
        do {
            guard let status = try await session.voiceStatus() else { computer = .old; return }
            computer = status.ready ? .ready(cloud: status.cloud == true) : .off
        } catch { computer = .away }
    }

    private static func onDevice() async -> [String] {
        await Task.detached {
            SFSpeechRecognizer.supportedLocales()
                .filter { SFSpeechRecognizer(locale: $0)?.supportsOnDeviceRecognition == true }
                .map(\.identifier)
                .sorted { (Locale.current.localizedString(forIdentifier: $0) ?? $0) < (Locale.current.localizedString(forIdentifier: $1) ?? $1) }
        }.value
    }
}

private struct LinkSettings: View {
    @AppStorage(PhoneSetting.links) private var target = LinkTarget.system

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ChoiceRow(title: "打开链接", icon: "link", options: [
                    (.system, String(localized: "系统浏览器")), (.inApp, String(localized: "App 内")), (.ask, String(localized: "每次询问")),
                ], selection: $target)
                .accessibilityIdentifier("settings-links")
            }
            .padding(.top, 12)
            SettingsNote("用于对话和其他页面里的网页链接。")
        }
    }
}

private struct PhoneSettings: View {
    @Environment(AppModel.self) private var model
    @State private var name = ""

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ValueRow(title: "名字", icon: "iphone") {
                    TextField("名字", text: $name)
                        .multilineTextAlignment(.trailing)
                        .foregroundStyle(Pc.ink)
                        .submitLabel(.done)
                        .onSubmit { model.rename(name) }
                }
                GroupDivider(inset: 60)
                ValueRow(title: "指纹", icon: "touchid") {
                    Text(model.identity?.fingerprint ?? "").font(.pcMonoSmall).foregroundStyle(Pc.ink2).textSelection(.enabled)
                }
            }
            .padding(.top, 12)
            SettingsNote("电脑用名字和指纹认出这部手机。新名字在下次连接时生效。")
        }
        .onAppear { name = model.phoneName }
        .onDisappear { model.rename(name) }
    }
}

private struct ConnectionSettings: View {
    @Environment(AppModel.self) private var model
    @State private var copied = false

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ValueRow(title: "当前电脑", icon: "desktopcomputer") { Text(model.active?.deviceName ?? "").foregroundStyle(Pc.ink2) }
                GroupDivider(inset: 60)
                ValueRow(title: "连接状态", icon: "point.3.connected.trianglepath.dotted") {
                    HStack(spacing: 6) { LinkDot(); Text(state).foregroundStyle(Pc.ink2) }
                }
                GroupDivider(inset: 60)
                ValueRow(title: "手机网络", icon: "wifi") { Text(network).foregroundStyle(Pc.ink2) }
                if let version = model.snapshot?.device.alcoveVersion, !version.isEmpty {
                    GroupDivider(inset: 60)
                    ValueRow(title: "电脑版本", icon: "shippingbox") { Text(version).foregroundStyle(Pc.ink2) }
                }
                if let at = model.snapshotAt {
                    GroupDivider(inset: 60)
                    ValueRow(title: "数据更新于", icon: "clock") { Text(When.ago(at)).foregroundStyle(Pc.ink2) }
                }
            }
            .padding(.top, 12)
            if case .offline(let why, _) = model.link { SettingsNote(verbatim: why) }
            PaperGroup {
                Button { model.connect() } label: { ActionLabel(title: "重新连接", icon: "arrow.clockwise", trailing: "") }
                    .buttonStyle(RowButtonStyle())
                    .disabled(model.active == nil || model.link == .connecting)
                    .accessibilityIdentifier("settings-reconnect")
                GroupDivider(inset: 60)
                NavigationLink { ConnectionLog() } label: { ActionLabel(title: "连接日志", icon: "list.bullet.rectangle", trailing: "chevron.right") }
                    .buttonStyle(RowButtonStyle())
                GroupDivider(inset: 60)
                Button {
                    UIPasteboard.general.string = report
                    copied = true
                    Task { try? await Task.sleep(for: .seconds(1.5)); copied = false }
                } label: { ActionLabel(title: copied ? "已复制" : "复制诊断信息", icon: copied ? "checkmark" : "doc.on.doc", trailing: "") }
                .buttonStyle(RowButtonStyle())
                .accessibilityIdentifier("settings-copy-diagnostics")
            }
            SettingsNote("诊断信息只有版本、网络类型和最近的连接记录，不含电脑名字、地址、密钥和对话。")
            SectionTitle("连不上时")
            VStack(alignment: .leading, spacing: 8) {
                tip("1", "确认电脑已开机并联网，Alcove 正在运行，没有睡眠。")
                tip("2", "手机和电脑在同一个 Wi-Fi 时，到系统设置里允许 AlcoveGO 访问本地网络。")
                tip("3", "在外面使用时，到电脑的 设置 › 设备 打开「通过 Alcove 服务从外网连接」。")
                tip("4", "仍连不上，可以关掉手机上的 VPN 后再试，或重新配对。")
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
        }
    }

    private func tip(_ n: String, _ text: LocalizedStringKey) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(verbatim: n).font(.footnote.weight(.semibold).monospacedDigit()).foregroundStyle(Pc.ink3)
            Text(text).font(.footnote).foregroundStyle(Pc.ink2).fixedSize(horizontal: false, vertical: true)
        }
    }

    private var state: String {
        switch model.link {
        case .online(let t): return NSLocalizedString(t.label, comment: "")
        case .connecting: return String(localized: "连接中…")
        case .offline, .idle: return String(localized: "未连接")
        }
    }

    private var network: String { NSLocalizedString(model.currentNetworkPath?.displayLabel ?? "", comment: "") }

    private var report: String {
        var lines = ["AlcoveGO \(AboutSettings.version)", "iOS \(UIDevice.current.systemVersion)"]
        if let v = model.snapshot?.device.alcoveVersion { lines.append("Alcove \(v)") }
        lines += [state, network]
        lines += model.connectionEvents.suffix(30).map { "\($0.at.formatted(.iso8601)) \($0.message)" }
        return lines.joined(separator: "\n")
    }
}

private struct AboutSettings: View {
    static var version: String {
        let info = Bundle.main.infoDictionary
        return "\(info?["CFBundleShortVersionString"] as? String ?? "") (\(info?["CFBundleVersion"] as? String ?? ""))"
    }

    var body: some View {
        SettingsScroll {
            PaperGroup {
                ValueRow(title: "版本", icon: "info.circle") { Text(Self.version).foregroundStyle(Pc.ink2) }
                GroupDivider(inset: 60)
                Link(destination: URL(string: "https://alcove.precinct.cloud")!) { ActionLabel(title: "官网", icon: "safari") }
                GroupDivider(inset: 60)
                Link(destination: URL(string: "https://alcove.precinct.cloud/code-signing-policy/#privacy-title")!) { ActionLabel(title: "隐私政策", icon: "hand.raised") }
                GroupDivider(inset: 60)
                Link(destination: URL(string: "https://github.com/yiyiSmallti/precinct-alcove")!) { ActionLabel(title: "源代码", icon: "chevron.left.forwardslash.chevron.right") }
            }
            .padding(.top, 12)
            SectionTitle("连接如何加密")
            PaperGroup {
                ValueRow(title: "加密", icon: "lock") { Text(verbatim: "alcove-e2ee/1").font(.pcMonoSmall).foregroundStyle(Pc.ink2) }
                GroupDivider(inset: 60)
                ValueRow(title: "密钥交换", icon: "key") { Text("X25519 临时密钥").foregroundStyle(Pc.ink2) }
                GroupDivider(inset: 60)
                ValueRow(title: "身份认证", icon: "signature") { Text("Ed25519 双向签名").foregroundStyle(Pc.ink2) }
            }
        }
    }
}
