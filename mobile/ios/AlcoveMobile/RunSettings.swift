import AlcoveKit
import SwiftUI

// How the desktop runs conversations: the model, how hard it thinks and how
// much context it keeps. They are the desktop's settings, so a change here
// shows on the desktop and every other phone. Offered over the composer
// (RunChip, RunSheet) and in 设置 (DesktopSettingsGroup).

extension ModelChoice {
    /// The same model of the same credential, whatever its sizes say.
    func isSame(_ other: ModelChoice?) -> Bool {
        other.map { $0.credential == credential && $0.model == model } ?? false
    }
}

extension AppModel {
    /// The effort tasks run the current model at: the chosen one if it
    /// takes it, else "" (the service's default), as the desktop's runEffort.
    var runEffort: String {
        let e = settings?.reasoningEffort ?? ""
        return (currentModel?.efforts ?? []).contains(e) ? e : ""
    }

    /// Whether the phone may change how the desktop runs.
    var canTune: Bool { online && !readOnly }

    /// m's name without the part every model offered shares (deepseek-v4-
    /// of deepseek-v4-flash and -pro), for where a full id does not fit.
    func shortName(_ m: ModelChoice) -> String {
        let names = Set(models.map(\.model))
        guard names.count > 1, var prefix = names.first else { return m.model }
        for n in names { while !n.hasPrefix(prefix) { prefix.removeLast() } }
        guard let cut = prefix.lastIndex(where: { $0 == "-" || $0 == "/" }) else { return m.model }
        let rest = m.model[m.model.index(after: cut)...]
        return rest.isEmpty ? m.model : String(rest)
    }
}

/// The current model and effort over the composer; opens RunSheet.
struct RunChip: View {
    @Environment(AppModel.self) private var model
    @State private var open = false

    var body: some View {
        Button { open = true } label: {
            HStack(spacing: 4) {
                Image(systemName: "cpu").font(.caption).accessibilityHidden(true)
                Text(model.currentModel.map { model.shortName($0) } ?? String(localized: "模型")).lineLimit(1).truncationMode(.middle)
                if !(model.currentModel?.efforts ?? []).isEmpty {
                    EffortMeter(effort: model.runEffort, efforts: model.currentModel?.efforts ?? [])
                }
            }
            .font(.footnote.weight(.medium))
            .foregroundStyle(Pc.ink2)
            .padding(.horizontal, 11)
            .frame(minHeight: 32)
            .background(Pc.btn, in: Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("模型 \(model.currentModel?.model ?? "")，思考强度 \(DesktopSettings.effortName(model.runEffort))")
        .accessibilityIdentifier("run-chip")
        .sheet(isPresented: $open) { RunSheet() }
    }
}

/// The same, as a round button beside a one-line composer.
struct RunButton: View {
    @Environment(AppModel.self) private var model
    @State private var open = false

    var body: some View {
        Button { open = true } label: {
            Image(systemName: "cpu")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(Pc.ink2)
                .frame(width: 34, height: 34)
                .background(Pc.btn, in: Circle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("模型 \(model.currentModel?.model ?? "")，思考强度 \(DesktopSettings.effortName(model.runEffort))")
        .accessibilityIdentifier("run-button")
        .largeSymbol("模型", "cpu")
        .sheet(isPresented: $open) { RunSheet() }
    }
}

/// Bars filled as far as effort goes among the efforts a model takes; the
/// service's default fills none.
struct EffortMeter: View {
    var effort: String
    var efforts: [String]

    var body: some View {
        let level = (efforts.firstIndex(of: effort).map { $0 + 1 }) ?? 0
        let bars = max(efforts.count, 1)
        HStack(alignment: .bottom, spacing: 1.5) {
            ForEach(0..<bars, id: \.self) { i in
                RoundedRectangle(cornerRadius: 1)
                    .fill(i < level ? Pc.accent : Pc.ink3.opacity(0.35))
                    .frame(width: 3, height: 5 + CGFloat(i) * 7 / CGFloat(max(bars - 1, 1)))
            }
        }
        .frame(height: 12)
        .accessibilityHidden(true)
    }
}

/// Model, effort and context in one sheet over the composer.
struct RunSheet: View {
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            RunSettingsForm()
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("完成") { dismiss() }.accessibilityIdentifier("run-done")
                    }
                }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }
}

/// The models by credential, the effort and the context: RunSheet's page,
/// and a page pushed inside a sheet that has its own navigation.
struct RunSettingsForm: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 10) {
                if model.credentials.isEmpty {
                    PaperGroup {
                        ValueRow(title: "模型", icon: "cpu") { Text("未连接").foregroundStyle(Pc.ink3) }
                    }
                } else {
                    ForEach(model.credentials) { cr in
                        SectionTitle(model.credentials.count > 1 ? cr.label : "模型")
                        PaperGroup {
                            let list = model.models.filter { $0.credential == cr.id }
                            ForEach(Array(list.enumerated()), id: \.element.model) { i, m in
                                if i > 0 { GroupDivider() }
                                ModelOption(choice: m)
                            }
                        }
                    }
                }
                if let cur = model.currentModel {
                    SectionTitle("思考强度")
                    EffortPicker(choice: cur)
                    PaperGroup { ContextRow(choice: cur) }.padding(.top, 14)
                }
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 24)
        }
        .pcGround()
        .navigationTitle("运行方式")
        .navigationBarTitleDisplayMode(.inline)
        .disabled(!model.canTune)
    }
}

/// One model to run on, with the context it gets.
private struct ModelOption: View {
    @Environment(AppModel.self) private var model
    var choice: ModelChoice

    var body: some View {
        let on = choice.isSame(model.currentModel)
        Button {
            guard !on else { return }
            UISelectionFeedbackGenerator().selectionChanged()
            Task { await model.setModel(choice) }
        } label: {
            HStack(spacing: 10) {
                Image(systemName: "checkmark")
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Pc.accent)
                    .opacity(on ? 1 : 0)
                    .frame(minWidth: 18)
                    .accessibilityHidden(true)
                Text(choice.model).foregroundStyle(Pc.ink).lineLimit(1).truncationMode(.middle)
                Spacer(minLength: 8)
                if choice.limit > 0 {
                    Text(ModelChoice.tokens(choice.limit)).font(.footnote.monospacedDigit()).foregroundStyle(Pc.ink3)
                }
            }
            .padding(.horizontal, 16)
            .frame(minHeight: 48)
        }
        .buttonStyle(RowButtonStyle())
        .accessibilityAddTraits(on ? .isSelected : [])
        .accessibilityIdentifier("run-model-\(choice.model)")
    }
}

/// The efforts the current model takes, side by side; a model that takes
/// none says so in place of the control.
private struct EffortPicker: View {
    @Environment(AppModel.self) private var model
    var choice: ModelChoice

    var body: some View {
        let efforts = choice.efforts ?? []
        if efforts.isEmpty {
            PaperGroup {
                ValueRow(title: "思考强度", icon: "brain") { Text("不可调").foregroundStyle(Pc.ink3) }
            }
        } else {
            Picker("思考强度", selection: Binding(
                get: { model.runEffort },
                set: { e in
                    UISelectionFeedbackGenerator().selectionChanged()
                    Task { await model.changeSettings { $0.withEffort(e) } }
                })) {
                ForEach([""] + efforts, id: \.self) { e in Text(DesktopSettings.effortName(e)).tag(e) }
            }
            .pickerStyle(.segmented)
            .accessibilityIdentifier("run-effort")
        }
    }
}

/// How much context a conversation of the model keeps before it is
/// compacted: automatic (the runtime's window) or a smaller size.
struct ContextRow: View {
    @Environment(AppModel.self) private var model
    var choice: ModelChoice

    var body: some View {
        let sizes = choice.sizes ?? [0]
        let cur = choice.context ?? 0
        Menu {
            Picker("上下文", selection: Binding(
                get: { cur },
                set: { n in Task { await model.setContext(choice, tokens: n) } })) {
                ForEach(sizes, id: \.self) { n in Text(choice.sizeName(n)).tag(n) }
            }
        } label: {
            ValueRow(title: "上下文", icon: "text.alignleft") { MenuValue(text: choice.sizeName(cur)) }
        }
        .tint(Pc.ink)
        .accessibilityIdentifier("run-context")
    }
}

/// The desktop's settings in 设置: the model, how hard it thinks, its
/// context, who does a new conversation, and when a long conversation is
/// compacted.
struct DesktopSettingsGroup: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let s = model.settings ?? DesktopSettings(raw: .null)
        let cur = model.currentModel
        PaperGroup {
            if model.credentials.isEmpty {
                ValueRow(title: "模型", icon: "cpu") { Text("未连接").foregroundStyle(Pc.ink3) }
            } else {
                Menu {
                    ForEach(model.credentials) { cr in
                        Section(cr.label) {
                            ForEach(model.models.filter { $0.credential == cr.id }, id: \.model) { m in
                                Button {
                                    Task { await model.setModel(m) }
                                } label: {
                                    if m.isSame(cur) { Label(m.model, systemImage: "checkmark") } else { Text(m.model) }
                                }
                            }
                        }
                    }
                } label: {
                    ValueRow(title: String(localized: "模型"), icon: "cpu") { MenuValue(text: cur?.model ?? String(localized: "未选")) }
                }
                .accessibilityIdentifier("settings-model")
                GroupDivider(inset: 60)
                let efforts = cur?.efforts ?? []
                if efforts.isEmpty {
                    ValueRow(title: "思考强度", icon: "brain") { Text("不可调").foregroundStyle(Pc.ink3) }
                } else {
                    Menu {
                        Picker("思考强度", selection: Binding(
                            get: { model.runEffort },
                            set: { e in Task { await model.changeSettings { $0.withEffort(e) } } })) {
                            ForEach([""] + efforts, id: \.self) { e in Text(DesktopSettings.effortName(e)).tag(e) }
                        }
                    } label: {
                        ValueRow(title: "思考强度", icon: "brain") { MenuValue(text: DesktopSettings.effortName(model.runEffort)) }
                    }
                    .accessibilityIdentifier("settings-effort")
                }
                if let cur {
                    GroupDivider(inset: 60)
                    ContextRow(choice: cur)
                }
            }
            if model.providers.count > 1 {
                GroupDivider(inset: 60)
                Menu {
                    Picker("新会话由谁来做", selection: Binding(
                        get: { s.defaultRuntime.isEmpty ? "index" : s.defaultRuntime },
                        set: { k in Task { await model.changeSettings { $0.withDefaultRuntime(k == "index" ? "" : k) } } })) {
                        ForEach(model.providers) { p in Text(p.displayTitle).tag(p.kind) }
                    }
                } label: {
                    ValueRow(title: "新会话由谁来做", icon: "person.crop.circle") {
                        MenuValue(text: s.defaultRuntime.isEmpty ? model.runtimeTitle(Permission.indexKind) : model.runtimeTitle(s.defaultRuntime))
                    }
                }
                .accessibilityIdentifier("settings-runtime")
            }
            GroupDivider(inset: 60)
            let threshold = s.compactionThreshold == 0 ? DesktopSettings.defaultThreshold : s.compactionThreshold
            ValueRow(title: "自动压缩", icon: "arrow.down.right.and.arrow.up.left") {
                Toggle("自动压缩", isOn: Binding(
                    get: { !s.compactionOff },
                    set: { on in Task { await model.changeSettings { $0.withCompaction(off: !on, threshold: threshold) } } }))
                    .labelsHidden()
                    .tint(Pc.accent)
                    .accessibilityIdentifier("settings-compaction")
            }
            if !s.compactionOff {
                GroupDivider(inset: 60)
                Menu {
                    Picker("压缩时机", selection: Binding(
                        get: { threshold },
                        set: { t in Task { await model.changeSettings { $0.withCompaction(off: false, threshold: t) } } })) {
                        ForEach(DesktopSettings.thresholds, id: \.self) { t in Text("\(t)%").tag(t) }
                    }
                } label: {
                    ValueRow(title: "压缩时机", icon: "gauge.with.dots.needle.50percent") { MenuValue(text: "\(threshold)%") }
                }
                .accessibilityIdentifier("settings-threshold")
            }
        }
        .tint(Pc.ink)
        .disabled(!model.canTune)
    }
}

/// A menu's current value on the right of a row.
struct MenuValue: View {
    var text: String

    var body: some View {
        HStack(spacing: 5) {
            Text(text).foregroundStyle(Pc.ink2)
            Image(systemName: "chevron.up.chevron.down").font(.caption2.weight(.semibold)).foregroundStyle(Pc.ink3).accessibilityHidden(true)
        }
    }
}

/// A title on the left and its value on the right, inside a paper group.
struct ValueRow<Value: View>: View {
    var title: String
    var icon: String?
    @ViewBuilder var value: Value
    @Environment(\.dynamicTypeSize) private var type

    var body: some View {
        let stacked = type.isAccessibilitySize
        FlexRow {
            if let icon {
                Image(systemName: icon)
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(Pc.ink2)
                    .frame(width: 32, height: 32)
                    .background(Pc.well, in: RoundedRectangle(cornerRadius: Pc.rControl, style: .continuous))
                    .accessibilityHidden(true)
            }
            Text(LocalizedStringKey(title)).foregroundStyle(Pc.ink).fixedSize(horizontal: !stacked, vertical: true)
            Spacer(minLength: stacked ? 0 : 8)
            value.lineLimit(stacked ? 3 : 1).truncationMode(.middle)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, stacked ? 8 : 0)
        .frame(minHeight: icon == nil ? 46 : 52)
    }
}
