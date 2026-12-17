import AlcoveKit
import SwiftUI

struct TerminalShortcut: Codable, Identifiable, Equatable {
    var id = UUID()
    var name = ""
    var value = ""
    var control = false
    var alt = false
    var command = false

    var valid: Bool {
        !name.trimmingCharacters(in: .whitespaces).isEmpty && !value.isEmpty &&
        value.rangeOfCharacter(from: .controlCharacters) == nil &&
        (!control || (value.count == 1 && TerminalKey.control(value.first!) != nil))
    }

    func input(_ modes: TerminalKeyModes) -> Data {
        if command { return TerminalKey.paste(value, modes) + TerminalKey.enter.encode([], modes) }
        var mods: TerminalModifiers = []
        if control { mods.insert(.ctrl) }
        if alt { mods.insert(.alt) }
        return TerminalKey.typed(value, mods, modes)
    }
}

struct TerminalSettings: View {
    @Environment(\.dismiss) private var dismiss
    @AppStorage("terminal.points") private var points = 13.0
    @AppStorage("terminal.keys") private var keys = Data()
    @State private var item = TerminalShortcut()
    @State private var remove: TerminalShortcut?

    var body: some View {
        NavigationStack {
            Form {
                Stepper("字号 \(Int(points)) pt", value: $points, in: 8...26, step: 1)
                Section("自定义键和快捷命令") {
                    ForEach(keys.shortcuts) { entry in
                        HStack {
                            Button {
                                item = entry
                            } label: {
                                VStack(alignment: .leading) {
                                    Text(entry.name)
                                    Text(verbatim: (entry.control ? "Ctrl+" : "") + (entry.alt ? "Alt+" : "") + entry.value)
                                        .font(.caption.monospaced()).foregroundStyle(Pc.ink3)
                                }
                            }
                            Spacer()
                            Button(role: .destructive) { remove = entry } label: {
                                Image(systemName: "trash")
                            }.accessibilityLabel("移除")
                        }.buttonStyle(.borderless)
                    }
                }
                Section {
                    Picker("类型", selection: $item.command) {
                        Text("自定义键").tag(false)
                        Text("快捷命令").tag(true)
                    }
                    .pickerStyle(.segmented)
                    .onChange(of: item.command) {
                        if item.command { item.control = false; item.alt = false }
                    }
                    TextField("按钮名称", text: $item.name)
                    TextField("输入内容", text: $item.value).autocorrectionDisabled().textInputAutocapitalization(.never)
                    if !item.command {
                        Toggle("Ctrl", isOn: $item.control)
                        Toggle("Alt", isOn: $item.alt)
                    }
                    Button("保存") {
                        var all = keys.shortcuts
                        if let index = all.firstIndex(where: { $0.id == item.id }) { all[index] = item }
                        else { all.append(item) }
                        save(all)
                        item = TerminalShortcut()
                    }.disabled(!item.valid)
                } footer: {
                    Text("快捷命令确认后会自动回车。请勿在这里保存密码或密钥。")
                }
            }
            .navigationTitle("终端设置")
            .toolbar { Button("完成") { dismiss() } }
            .alert("移除快捷项？", isPresented: Binding(get: { remove != nil }, set: { if !$0 { remove = nil } }), presenting: remove) { entry in
                Button("移除", role: .destructive) { save(keys.shortcuts.filter { $0.id != entry.id }) }
                Button("取消", role: .cancel) {}
            }
        }
    }

    private func save(_ entries: [TerminalShortcut]) {
        if let data = try? PropertyListEncoder().encode(entries) { keys = data }
    }
}

private extension Data {
    var shortcuts: [TerminalShortcut] { (try? PropertyListDecoder().decode([TerminalShortcut].self, from: self)) ?? [] }
}

struct CustomTerminalKeys: View {
    let modes: () -> TerminalKeyModes
    let send: (Data) -> Void
    @AppStorage("terminal.keys") private var keys = Data()
    @State private var pending: TerminalShortcut?

    var body: some View {
        ForEach(keys.shortcuts) { entry in
            Button {
                if entry.command { pending = entry }
                else { send(entry.input(modes())) }
            } label: {
                Text(entry.name).font(.caption.weight(.medium))
                    .foregroundStyle(ShellKeyboard.fg)
                    .padding(.horizontal, 10).frame(minHeight: 28)
                    .background(ShellKeyboard.keyBg, in: Capsule())
            }.buttonStyle(.plain)
        }
        .alert("在当前终端执行命令？", isPresented: Binding(get: { pending != nil }, set: { if !$0 { pending = nil } }), presenting: pending) { key in
            Button("执行") { send(key.input(modes())) }
            Button("取消", role: .cancel) {}
        } message: { key in Text(verbatim: key.value) }
    }
}
