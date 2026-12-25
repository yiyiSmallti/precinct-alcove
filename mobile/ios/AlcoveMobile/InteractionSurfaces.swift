import BorderBeamKit
import BotAvatarsKit
import DistortionWavesKit
import MetalFxKit
import SwiftUI
import ThinkingOrbsKit
import VoiceGlowKit
import VoiceRingKit

private struct EffectsEnabled: EnvironmentKey {
    static let defaultValue = false
}

extension EnvironmentValues {
    var effectsEnabled: Bool {
        get { self[EffectsEnabled.self] }
        set { self[EffectsEnabled.self] = newValue }
    }
}

/// Control decorative motion once, including changes while the app is open.
struct MobileEffects: ViewModifier {
    @Environment(\.accessibilityReduceMotion) private var reduce
    @Environment(\.scenePhase) private var phase
    @State private var powerSaving = ProcessInfo.processInfo.isLowPowerModeEnabled

    func body(content: Content) -> some View {
        content
            .environment(\.effectsEnabled, phase == .active && !reduce && !powerSaving)
            .onReceive(NotificationCenter.default.publisher(for: .NSProcessInfoPowerStateDidChange)) { _ in
                powerSaving = ProcessInfo.processInfo.isLowPowerModeEnabled
            }
    }
}

struct ComposerSurface: ViewModifier {
    var focused: Bool
    var sending: Bool
    @Environment(\.effectsEnabled) private var motion

    func body(content: Content) -> some View {
        let outline = RoundedRectangle(cornerRadius: 26, style: .continuous)
        content
            .background {
                outline.fill(Pc.raised)
                    .shadow(color: .black.opacity(0.05), radius: 1, y: 1)
                    .shadow(color: .black.opacity(0.08), radius: 16, y: 6)
            }
            .overlay {
                outline.strokeBorder(focused || sending ? Pc.accent.opacity(0.55) : Pc.line, lineWidth: 1)
                    .allowsHitTesting(false)
                if motion && (focused || sending) {
                    Color.clear.borderBeam(.md, colorVariant: .ocean, theme: .auto,
                                           duration: sending ? 2 : 6, borderRadius: 26, strength: 0.85)
                        .allowsHitTesting(false).accessibilityHidden(true)
                }
            }
    }
}

/// Keep the glyph and hit area independent of the shader and its contrast.
struct SendLabel: View {
    var ready: Bool
    var sending: Bool
    @Environment(\.effectsEnabled) private var motion

    var body: some View {
        ZStack {
            if motion && (ready || sending) {
                MetalFx(variant: .circle, strength: 0.85, glow: false, tilt: false, reflection: 0) {
                    Color.clear.frame(width: 40, height: 40)
                }
                .allowsHitTesting(false).accessibilityHidden(true)
            }
            Circle().fill(ready || sending ? Pc.accent : Pc.btn).frame(width: 35, height: 35)
            if sending {
                Spinner(size: 16, color: Pc.onAccent)
            } else {
                Image(systemName: "arrow.up").font(.system(size: 17, weight: .bold))
                    .foregroundStyle(ready ? Pc.onAccent : Pc.ink3)
            }
        }
        .frame(width: 44, height: 44)
        .contentShape(Circle())
    }
}

struct ActivityOrb: View {
    @Environment(\.effectsEnabled) private var motion
    var size: CGFloat
    var state: OrbState = .working
    /// Off screen, or under another page, it holds still.
    @State private var hidden = false

    var body: some View {
        ThinkingOrb(state: state, size: .px20, paused: !motion || hidden, displaySize: size)
            .onAppear { hidden = false }
            .onDisappear { hidden = true }
            .allowsHitTesting(false).accessibilityHidden(true)
    }
}

struct AssistantPortrait: View {
    @Environment(\.effectsEnabled) private var motion
    let id: String
    let status: String?
    let size: CGFloat

    var body: some View {
        let faces: [BotAvatarType] = [.clover, .cloud, .drop, .pebble, .flower, .star]
        let hash = id.utf8.reduce(UInt32(0)) { ($0 &* 31) &+ UInt32($1) }
        let busy = status == "busy"
        BotAvatarsKit.BotAvatar(type: faces[Int(hash) % faces.count],
                                state: busy ? .working : status == "disabled" ? .sleeping : .default,
                                size: size, saturation: 1, paused: !motion || !busy, seed: Double(hash),
                                interactive: false)
            .allowsHitTesting(false).accessibilityHidden(true)
    }
}

/// Reuse the existing capture's level. Neither renderer owns a microphone.
struct ListeningLine: View {
    @Environment(\.effectsEnabled) private var motion
    let words: String
    let level: Double

    var body: some View {
        HStack(spacing: 8) {
            if motion {
                VoiceRing(source: .level { level }, size: 40).accessibilityHidden(true)
            } else {
                Image(systemName: "mic.fill").foregroundStyle(Pc.accent).accessibilityHidden(true)
            }
            Text(words.isEmpty ? String(localized: "正在听…") : words)
                .foregroundStyle(Pc.ink).lineLimit(3).frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 10).padding(.vertical, 4)
        .background {
            if motion {
                VoiceGlow(level: level, cornerRadius: 16) {
                    RoundedRectangle(cornerRadius: 16).fill(Pc.well)
                }
                .accessibilityHidden(true)
            } else {
                RoundedRectangle(cornerRadius: 16).fill(Pc.well)
            }
        }
    }
}

/// Only the emblem is rendered twice. Camera and text input stay outside the wave.
struct PairEmblem: View {
    @Environment(\.effectsEnabled) private var motion
    var typing: Bool

    var body: some View {
        Group {
            if motion {
                DistortionWave(isRevealed: typing, source: CGRect(x: 26, y: 26, width: 12, height: 12), style: .center) {
                    emblem(false)
                } revealed: {
                    emblem(true)
                }
            } else {
                emblem(typing)
            }
        }
        .frame(width: 64, height: 64).clipShape(Circle())
        .allowsHitTesting(false).accessibilityHidden(true)
    }

    private func emblem(_ manual: Bool) -> some View {
        ZStack {
            Pc.paper
            if manual {
                Circle().fill(Pc.tint(Pc.accent))
                Image(systemName: "keyboard").font(.title).foregroundStyle(Pc.accent)
            } else {
                Image("index-avatar").resizable().scaledToFill()
            }
        }
    }
}

/// Native Liquid Move. The leading and trailing edges change speed to stretch
/// the silhouette, while labels and their hit areas never move.
struct ConversationFilter: View {
    @Environment(\.effectsEnabled) private var motion
    @Environment(\.layoutDirection) private var direction
    @Environment(\.dynamicTypeSize) private var type
    @Binding var recent: Bool

    var body: some View {
        HStack(spacing: 0) {
            option(false, "按助手", "person.2")
            option(true, "最近会话", "clock")
        }
        .background {
            let right = recent == (direction == .leftToRight)
            LiquidSelection(position: right ? 1 : 0)
                .fill(Pc.raised)
                .shadow(color: .black.opacity(0.09), radius: 3, y: 1)
                .animation(motion ? .smooth(duration: 0.32) : nil, value: right)
        }
        .padding(4)
        .background(Pc.well, in: Capsule())
        .accessibilityElement(children: .contain)
        .accessibilityLabel("消息列表")
    }

    private func option(_ value: Bool, _ title: LocalizedStringKey, _ icon: String) -> some View {
        Button { recent = value } label: {
            Group {
                // Half the width holds the words alone at the largest sizes.
                if type.isAccessibilitySize { Text(title).lineLimit(1).minimumScaleFactor(0.5) } else { Label(title, systemImage: icon) }
            }
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(recent == value ? Pc.accent : Pc.ink2)
                .padding(.vertical, 8).padding(.horizontal, type.isAccessibilitySize ? 10 : 0)
                .frame(maxWidth: .infinity, minHeight: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(recent == value ? .isSelected : [])
        .accessibilityIdentifier(value ? "filter-recent" : "filter-agents")
    }
}

private struct LiquidSelection: Shape {
    var position: CGFloat
    var animatableData: CGFloat {
        get { position }
        set { position = newValue }
    }

    func path(in rect: CGRect) -> Path {
        let half = rect.width / 2
        let stretch = half * position * (1 - position) * 0.6
        let frame = CGRect(x: rect.minX + position * half - stretch, y: rect.minY,
                           width: half + 2 * stretch, height: rect.height)
        return Capsule().path(in: frame)
    }
}

/// Image Generation's pixel reveal, bounded by the preview viewport even
/// when the source is a very large photo. Remove the canvas on completion.
struct PreviewMosaic: View {
    @Environment(\.effectsEnabled) private var motion
    @State private var finished = false
    @State private var start = Date.now

    var body: some View {
        if motion && !finished {
            TimelineView(.animation(minimumInterval: 1 / 30)) { tick in
                Canvas { context, size in
                    let step = max(16, size.width / 18)
                    let progress = tick.date.timeIntervalSince(start) / 0.36
                    for y in 0...Int(size.height / step) {
                        for x in 0...Int(size.width / step) {
                            let phase = Double((x * 73 + y * 31 + x * y * 17) % 101) / 101
                            if phase > progress {
                                let rect = CGRect(x: CGFloat(x) * step, y: CGFloat(y) * step, width: step, height: step)
                                context.fill(Path(rect), with: .color(Pc.paper.opacity(0.6 + phase * 0.35)))
                            }
                        }
                    }
                }
            }
            .allowsHitTesting(false).accessibilityHidden(true)
            .task {
                start = .now
                try? await Task.sleep(for: .milliseconds(370))
                if !Task.isCancelled { finished = true }
            }
        }
    }
}
