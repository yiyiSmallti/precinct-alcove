import SwiftUI
import UIKit

/// Precinct design system tokens (precinct-charter docs/design-system):
/// neutral paper on a stone ground, one accent (石青) and status pigments that
/// together stay under 3% of the screen. System chrome keeps the platform
/// material (Liquid Glass); paper, buttons and fields stay opaque and flat.
enum Pc {
    static let groundUI = dynamic(0xECEFEF, 0x0E1215)
    static let paperUI = dynamic(0xFCFDFD, 0x161B1F)
    static let inkUI = dynamic(0x172027, 0xE3E9EC)

    /// 石: behind paper.
    static let ground = Color(groundUI)
    /// 纸: reading and writing surfaces.
    static let paper = Color(paperUI)
    /// 笺: fields, code, your own messages, tool steps.
    static let well = Color(dynamic(0xF2F5F5, 0x1C2227))
    /// 浮: menus, sheets, notices.
    static let raised = Color(dynamic(0xFFFFFF, 0x20272C))
    static let line = Color(dynamic(0xDFE4E5, 0x272F35))
    static let lineStrong = Color(dynamic(0xC8D0D2, 0x38424A))
    static let ink = Color(inkUI)
    static let ink2 = Color(dynamic(0x4D5961, 0xA6B1B8))
    static let ink3 = Color(dynamic(0x69747B, 0x7D8991))
    static let accent = Color(dynamic(0x1D5C99, 0x7AAEE4))
    static let accentPress = Color(dynamic(0x16466F, 0x6E9CCD))
    static let onAccent = Color(dynamic(0xFFFFFF, 0x0B1722))
    static let done = Color(dynamic(0x1E7A52, 0x5CC08E))
    static let wait = Color(dynamic(0x9A5B00, 0xE4AF4C))
    static let danger = Color(dynamic(0xC2361F, 0xF27C63))
    static let term = Color(dynamic(0x121A1F, 0x0A0F12))
    static let termInk = Color(dynamic(0xD5DEE2, 0xD5DEE2))
    /// 淡墨: the flat block behind secondary buttons (ink at 6% / 8%).
    static let btn = Color(UIColor { $0.userInterfaceStyle == .dark ? UIColor(rgb: 0xE3E9EC, alpha: 0.08) : UIColor(rgb: 0x172027, alpha: 0.06) })
    /// 淡墨 over paper as an opaque colour, for system controls that must
    /// stay opaque (the paste control).
    static let btnOnPaperUI = dynamic(0xEEF0F1, 0x2B3034)
    static let btnPress = Color(UIColor { $0.userInterfaceStyle == .dark ? UIColor(rgb: 0xE3E9EC, alpha: 0.16) : UIColor(rgb: 0x172027, alpha: 0.14) })

    /// A pigment mixed into paper (10–12% light, 16% dark) for selected
    /// rows, banners and the approval block.
    static func tint(_ c: Color) -> some ShapeStyle { c.opacity(0.11) }

    /// Controls 8, cards and groups 12, paper and dialogs 18; code 6.
    static let rCode: CGFloat = 6
    static let rControl: CGFloat = 8
    static let rCard: CGFloat = 12
    static let rPaper: CGFloat = 18

    /// Titles in the serif face (思源宋体 on the desktop; the system serif
    /// here), in the navigation bar too.
    static func installAppearance() {
        let a = UINavigationBarAppearance()
        a.configureWithDefaultBackground()
        a.largeTitleTextAttributes = [.font: UIFontMetrics(forTextStyle: .largeTitle).scaledFont(for: serif(30, .semibold), maximumPointSize: 44),
                                      .foregroundColor: inkUI]
        // The bar keeps its height, so its title grows only a little.
        a.titleTextAttributes = [.font: UIFontMetrics(forTextStyle: .headline).scaledFont(for: serif(17, .semibold), maximumPointSize: 22),
                                 .foregroundColor: inkUI]
        let bar = UINavigationBar.appearance()
        bar.standardAppearance = a
        bar.compactAppearance = a
        let edge = a.copy()
        edge.configureWithTransparentBackground()
        edge.largeTitleTextAttributes = a.largeTitleTextAttributes
        edge.titleTextAttributes = a.titleTextAttributes
        bar.scrollEdgeAppearance = edge
    }

    private static func serif(_ size: CGFloat, _ weight: UIFont.Weight) -> UIFont {
        let base = UIFont.systemFont(ofSize: size, weight: weight)
        guard let d = base.fontDescriptor.withDesign(.serif) else { return base }
        return UIFont(descriptor: d, size: size)
    }

    private static func dynamic(_ light: UInt32, _ dark: UInt32) -> UIColor {
        UIColor { $0.userInterfaceStyle == .dark ? UIColor(rgb: dark) : UIColor(rgb: light) }
    }
}

private extension UIColor {
    convenience init(rgb: UInt32, alpha: CGFloat = 1) {
        self.init(red: CGFloat((rgb >> 16) & 0xFF) / 255, green: CGFloat((rgb >> 8) & 0xFF) / 255,
                  blue: CGFloat(rgb & 0xFF) / 255, alpha: alpha)
    }
}

extension Font {
    /// The heads of the pairing pages: serif, 28.
    static let pcGreeting = Font.system(.title, design: .serif).weight(.semibold)
    /// Page heads and dialog titles: serif.
    static let pcTitle = Font.system(.title2, design: .serif).weight(.semibold)
    /// Empty states and sheet heads (19).
    static let pcEmptyTitle = Font.system(.title3, design: .serif).weight(.semibold)
    /// Group titles and field labels: the UI face, 600.
    static let pcLabel = Font.subheadline.weight(.semibold)
    static let pcMono = Font.system(.footnote, design: .monospaced)
    static let pcMonoSmall = Font.system(.caption, design: .monospaced)
}

private struct ScaledFont: ViewModifier {
    @ScaledMetric var size: CGFloat
    var weight: Font.Weight
    var design: Font.Design

    init(_ size: CGFloat, _ weight: Font.Weight, _ design: Font.Design, _ style: Font.TextStyle) {
        _size = ScaledMetric(wrappedValue: size, relativeTo: style)
        self.weight = weight
        self.design = design
    }

    func body(content: Content) -> some View { content.font(.system(size: size, weight: weight, design: design)) }
}

extension View {
    /// A size no text style has, following the system's text size.
    func scaledFont(_ size: CGFloat, weight: Font.Weight = .regular, design: Font.Design = .default,
                    relativeTo style: Font.TextStyle = .body) -> some View {
        modifier(ScaledFont(size, weight, design, style))
    }

    /// For a round button that keeps its size: held at the largest text
    /// sizes, it shows large in the middle of the screen, as bar buttons do.
    func largeSymbol(_ title: LocalizedStringKey, _ symbol: String) -> some View {
        accessibilityShowsLargeContentViewer { Label(title, systemImage: symbol) }
    }
}

/// A row whose parts go under one another at the accessibility text sizes,
/// where side by side they would leave each other no width.
struct FlexRow<Content: View>: View {
    var spacing: CGFloat = 12
    @ViewBuilder var content: Content
    @Environment(\.dynamicTypeSize) private var type

    var body: some View {
        if type.isAccessibilitySize {
            VStack(alignment: .leading, spacing: 6) { content }
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
        } else {
            HStack(spacing: spacing) { content }
        }
    }
}

// MARK: - Status

/// The five states. Each has a shape as well as a pigment, so status never
/// rests on colour alone.
enum Tone {
    case running, waiting, done, failed, stopped, quiet

    var color: Color {
        switch self {
        case .running: return Pc.accent
        case .waiting: return Pc.wait
        case .done: return Pc.done
        case .failed: return Pc.danger
        case .stopped, .quiet: return Pc.ink3
        }
    }
}

/// The shape of a state: an orb, a diamond, a check, a cross, an
/// empty ring.
struct StatusMark: View {
    var tone: Tone
    var size: CGFloat = 14

    var body: some View {
        Group {
            switch tone {
            case .running: ActivityOrb(size: size)
            case .waiting: Diamond().fill(Pc.wait).frame(width: size * 0.62, height: size * 0.62)
            case .done: Image(systemName: "checkmark.circle.fill").font(.system(size: size)).foregroundStyle(Pc.done)
            case .failed: Image(systemName: "xmark.circle.fill").font(.system(size: size)).foregroundStyle(Pc.danger)
            case .stopped: Circle().strokeBorder(Pc.ink3, lineWidth: 1.4).frame(width: size * 0.8, height: size * 0.8)
            case .quiet: EmptyView()
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

/// A 70% arc that turns; still when Reduce Motion is on.
struct Spinner: View {
    var size: CGFloat = 14
    var color: Color = Pc.accent
    @Environment(\.accessibilityReduceMotion) private var still
    @State private var turning = false

    var body: some View {
        Circle()
            .trim(from: 0, to: 0.7)
            .stroke(color, style: StrokeStyle(lineWidth: max(1.4, size / 9), lineCap: .round))
            .frame(width: size * 0.8, height: size * 0.8)
            .rotationEffect(.degrees(turning ? 360 : 0))
            .animation(still ? nil : .linear(duration: 0.9).repeatForever(autoreverses: false), value: turning)
            .onAppear { turning = true }
    }
}

struct Diamond: Shape {
    func path(in r: CGRect) -> Path {
        var p = Path()
        p.move(to: CGPoint(x: r.midX, y: r.minY))
        p.addLine(to: CGPoint(x: r.maxX, y: r.midY))
        p.addLine(to: CGPoint(x: r.midX, y: r.maxY))
        p.addLine(to: CGPoint(x: r.minX, y: r.midY))
        p.closeSubpath()
        return p
    }
}

/// 状态签: a capsule with a shape and a word.
struct StatusChip: View {
    var text: String
    var tone: Tone

    var body: some View {
        HStack(spacing: 4) {
            if tone != .quiet { StatusMark(tone: tone, size: 10) }
            Text(LocalizedStringKey(text))
        }
        .font(.caption2.weight(.medium))
        .foregroundStyle(tone == .stopped || tone == .quiet ? Pc.ink2 : tone.color)
        .padding(.horizontal, 7)
        .padding(.vertical, 3)
        .background(tone == .quiet || tone == .stopped ? AnyShapeStyle(Pc.btn) : AnyShapeStyle(Pc.tint(tone.color)), in: Capsule())
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Surfaces

/// A paper group: rows on 12-radius paper with a faint lift off the ground.
/// Rows inside are separated with `GroupDivider`.
struct PaperGroup<Content: View>: View {
    var padded = true
    @ViewBuilder var content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 0) { content }
            .padding(.vertical, padded ? 4 : 0)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background {
                // On the shape only: a shadow on the stack would fall on
                // every field and text inside it.
                RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous)
                    .fill(Pc.paper)
                    .shadow(color: .black.opacity(0.04), radius: 1, y: 1)
                    .shadow(color: .black.opacity(0.05), radius: 6, y: 3)
            }
    }
}

/// A paper card holding one form or one block of content.
struct PaperCard<Content: View>: View {
    @ViewBuilder var content: Content

    var body: some View {
        PaperGroup(padded: false) {
            VStack(alignment: .leading, spacing: 10) { content }
                .padding(16)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

/// The hairline between rows of one group.
struct GroupDivider: View {
    var inset: CGFloat = 16

    var body: some View {
        Rectangle().fill(Pc.line).frame(height: 1 / UIScreen.main.scale).padding(.leading, inset)
    }
}

/// 分组标题 above a group: 15, UI face, 600.
struct SectionTitle: View {
    var title: String
    var count: Int?

    init(_ title: String, count: Int? = nil) {
        self.title = title
        self.count = count
    }

    var body: some View {
        HStack(spacing: 6) {
            Text(LocalizedStringKey(title)).font(.pcLabel).foregroundStyle(Pc.ink2)
            if let count, count > 0 {
                Text("\(count)").font(.caption.weight(.semibold).monospacedDigit()).foregroundStyle(Pc.wait)
            }
        }
        .padding(.horizontal, 4)
        .padding(.top, 8)
    }
}

/// 提示条: a pigment-tinted strip with what happened and how to fix it.
struct Banner<Actions: View>: View {
    var tone: Tone
    var text: String
    /// The underlying reason, kept quiet under the text.
    var detail: String? = nil
    @ViewBuilder var actions: Actions

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Group {
                switch tone {
                case .failed: Image(systemName: "exclamationmark.triangle").foregroundStyle(Pc.danger)
                case .waiting: Diamond().fill(Pc.wait).frame(width: 9, height: 9).padding(.top, 4)
                case .running: Spinner(size: 15)
                default: Image(systemName: "info.circle").foregroundStyle(Pc.ink2)
                }
            }
            .font(.subheadline)
            .frame(minWidth: 16)
            .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 10) {
                VStack(alignment: .leading, spacing: 3) {
                    Text(text).font(.subheadline).foregroundStyle(Pc.ink).fixedSize(horizontal: false, vertical: true)
                    if let detail {
                        Text(detail).font(.footnote).foregroundStyle(Pc.ink3).fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                    }
                }
                actions
            }
            Spacer(minLength: 0)
        }
        .padding(14)
        .background {
            RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous).fill(Pc.paper)
            if tone == .failed || tone == .waiting {
                RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous).fill(Pc.tint(tone.color))
            }
        }
    }
}

/// 空状态: a mark, a serif title, one line, and the action that fills it.
struct EmptyState<Action: View>: View {
    var symbol: String
    var title: String
    var text: String
    @ViewBuilder var action: Action

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: symbol)
                .scaledFont(34, weight: .light, relativeTo: .title)
                .foregroundStyle(Pc.ink3)
                .accessibilityHidden(true)
                .padding(.bottom, 4)
            Text(LocalizedStringKey(title)).font(.pcEmptyTitle).foregroundStyle(Pc.ink)
            Text(LocalizedStringKey(text))
                .font(.subheadline)
                .foregroundStyle(Pc.ink2)
                .multilineTextAlignment(.center)
            action.padding(.top, 6)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 40)
        .padding(.horizontal, 24)
    }
}

// MARK: - Buttons

/// Buttons are flat colour blocks: no outline, gradient or shadow. Weight
/// comes from colour alone. One primary per screen.
struct PcButtonStyle: ButtonStyle {
    enum Kind { case primary, secondary, quiet, danger }
    /// large: a page's action, the full width at 50 (a thumb's reach on a
    /// phone). medium: actions side by side in a card, sharing the width at
    /// 44. small: a word inside a notice, hugging its label at 34.
    enum Size { case small, medium, large }
    var kind: Kind = .secondary
    var size: Size = .large
    var tint: Color?
    @Environment(\.isEnabled) private var enabled

    func makeBody(configuration: Configuration) -> some View {
        let pressed = configuration.isPressed
        configuration.label
            .font(font)
            .foregroundStyle(foreground)
            .padding(.horizontal, size == .small ? 14 : 16)
            .frame(minHeight: height)
            .frame(maxWidth: size == .small ? nil : .infinity)
            .background(background(pressed), in: RoundedRectangle(cornerRadius: size == .small ? Pc.rControl : Pc.rCard, style: .continuous))
            .contentShape(RoundedRectangle(cornerRadius: Pc.rCard, style: .continuous))
            .scaleEffect(pressed ? 0.97 : 1)
            .animation(.easeOut(duration: 0.09), value: pressed)
    }

    private var height: CGFloat {
        switch size {
        case .small: return 34
        case .medium: return 44
        case .large: return 50
        }
    }

    private var font: Font {
        switch size {
        case .small: return .subheadline.weight(.semibold)
        case .medium: return .callout.weight(.semibold)
        case .large: return .body.weight(.semibold)
        }
    }

    private var foreground: Color {
        guard enabled else { return Pc.ink3 }
        switch kind {
        case .primary: return Pc.onAccent
        case .secondary: return tint ?? Pc.ink
        case .quiet: return tint ?? Pc.ink2
        case .danger: return Pc.danger
        }
    }

    private func background(_ pressed: Bool) -> AnyShapeStyle {
        guard enabled else { return kind == .quiet ? AnyShapeStyle(Color.clear) : AnyShapeStyle(Pc.btn) }
        switch kind {
        case .primary: return AnyShapeStyle(pressed ? Pc.accentPress : Pc.accent)
        case .secondary: return AnyShapeStyle(pressed ? Pc.btnPress : Pc.btn)
        case .quiet: return AnyShapeStyle(pressed ? Pc.btn : Color.clear)
        case .danger: return AnyShapeStyle(Pc.danger.opacity(pressed ? 0.18 : 0.1))
        }
    }
}

extension ButtonStyle where Self == PcButtonStyle {
    static var pcPrimary: PcButtonStyle { PcButtonStyle(kind: .primary) }
    static var pcSecondary: PcButtonStyle { PcButtonStyle(kind: .secondary) }
    static func pc(_ kind: PcButtonStyle.Kind, _ size: PcButtonStyle.Size = .small, tint: Color? = nil) -> PcButtonStyle {
        PcButtonStyle(kind: kind, size: size, tint: tint)
    }
}

/// The sidebar control: two lines, the lower one shorter.
struct SidebarGlyph: View {
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Capsule().frame(width: 18, height: 2)
            Capsule().frame(width: 11, height: 2)
        }
        .frame(width: 22, height: 22, alignment: .center)
    }
}

/// A tappable row inside a group: the well colour while pressed.
struct RowButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .contentShape(Rectangle())
            .background(configuration.isPressed ? Pc.well : Color.clear)
    }
}

extension View {
    /// The stone ground behind paper.
    func pcGround() -> some View {
        scrollContentBackground(.hidden).background(Pc.ground.ignoresSafeArea())
    }
}

// MARK: - Index

/// Index has no avatar, only a small cluster of particles, drawn as the
/// design system's spark (a 32-unit canvas, the 高 effort level): at rest
/// the particles sit in a seed head; while she works they swirl round a
/// solid core on a tilted orbit, the far side fainter and behind the core;
/// while she waits for you they line up as a breathing 藤黄 diamond. The
/// colour changes only for waiting and done; offline is grey.
struct IndexMark: View {
    enum Phase { case idle, working, waiting, done, stopped }
    var phase: Phase
    var size: CGFloat = 16
    @Environment(\.effectsEnabled) private var motion

    var body: some View {
        Group {
            if !motion || phase == .idle || phase == .done || phase == .stopped {
                Canvas { ctx, sz in draw(ctx, sz, t: 2.4) }
            } else {
                TimelineView(.animation) { tl in
                    Canvas { ctx, sz in draw(ctx, sz, t: tl.date.timeIntervalSinceReferenceDate.truncatingRemainder(dividingBy: 3600)) }
                }
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }

    private static let count = 18
    private static let tilt = -0.38

    private var color: Color {
        switch phase {
        case .idle, .working: return Pc.accent
        case .waiting: return Pc.wait
        case .done: return Pc.done
        case .stopped: return Pc.ink3
        }
    }

    /// The spark's per-particle hash.
    private static func h(_ i: Int, _ salt: Double) -> Double {
        let x = sin(Double(i) * 127.1 + salt * 311.7) * 43758.5453
        return x - floor(x)
    }

    private func draw(_ base: GraphicsContext, _ sz: CGSize, t: Double) {
        var ctx = base
        ctx.scaleBy(x: sz.width / 32, y: sz.height / 32)
        let g = ctx
        let col = color
        let c = 16.0
        // The spark is drawn for 16–24 points. Larger, it would read as a
        // cluster of beads, so it carries more, finer particles round a
        // solid core, as the higher effort levels do.
        let fine = size >= 30
        let n = fine ? 30 : Self.count
        func dot(_ x: Double, _ y: Double, _ r: Double, _ a: Double, _ fill: Color? = nil) {
            g.fill(Path(ellipseIn: CGRect(x: x - r, y: y - r, width: r * 2, height: r * 2)), with: .color((fill ?? col).opacity(a)))
        }
        switch phase {
        case .working:
            let phaseAngle = t * 2
            let rad = fine ? 12.0 : 10.5
            g.fill(Path(ellipseIn: CGRect(x: c - 15, y: c - 15, width: 30, height: 30)),
                   with: .radialGradient(Gradient(colors: [col.opacity(0.26), col.opacity(0)]), center: CGPoint(x: c, y: c), startRadius: 0, endRadius: 15))
            var far: [(Double, Double, Double, Double)] = []
            var near: [(Double, Double, Double, Double)] = []
            for i in 0..<n {
                let rr = rad * (0.5 + 0.5 * Self.h(i, 2)) * (1 + 0.1 * sin(t * 1.7 + Double(i)))
                let th = (Self.h(i, 1) * 2 * .pi + phaseAngle * (0.7 + 0.6 * Self.h(i, 3))).truncatingRemainder(dividingBy: 2 * .pi)
                let ex = cos(th) * rr, ey = sin(th) * rr * 0.42
                let x = c + ex * cos(Self.tilt) - ey * sin(Self.tilt)
                let y = c + ex * sin(Self.tilt) + ey * cos(Self.tilt)
                let z = sin(th) * 0.5 + 0.5
                let s = (0.7 + 0.8 * Self.h(i, 5)) * (0.75 + 0.5 * z) * (fine ? 0.7 : 1)
                if z < 0.5 { far.append((x, y, s, 0.25 + 0.6 * z)) } else { near.append((x, y, s, 0.35 + 0.65 * z)) }
            }
            let core = fine ? 3.4 : 2.9
            for p in far { dot(p.0, p.1, p.2, p.3) }
            dot(c, c, core + 1.4, 0.9, Pc.paper)
            dot(c, c, core, 1)
            for p in near { dot(p.0, p.1, p.2, p.3) }
        case .waiting:
            let d = 9 * (1 + 0.09 * sin(t * 2.4))
            let q: [(Double, Double)] = [(0, -d), (d, 0), (0, d), (-d, 0), (0, -d)]
            let m = fine ? 24 : n
            for i in 0..<m {
                let u = Double(i) / Double(m) * 4
                let s = Int(u), f = u - Double(s)
                dot(c + q[s].0 + (q[s + 1].0 - q[s].0) * f, c + q[s].1 + (q[s + 1].1 - q[s].1) * f, fine ? 0.85 : 1.25, 0.9)
            }
            if fine {
                g.fill(Diamond().path(in: CGRect(x: c - 2.6, y: c - 2.6, width: 5.2, height: 5.2)), with: .color(col))
            }
        case .idle, .done, .stopped:
            if fine {
                dot(c, c, 2.3, 1)
                for i in 0..<n {
                    let a = Double(i) * 2.39996
                    let k = sqrt((Double(i) + 3) / Double(n + 3))
                    let r = 9.5 * k
                    dot(c + r * cos(a), c + r * sin(a), 1.05 - 0.45 * k, 0.95 - 0.55 * k)
                }
            } else {
                for i in 0..<n {
                    let a = Double(i) * 2.39996
                    let r = 6.5 * sqrt((Double(i) + 0.5) / Double(n))
                    dot(c + r * cos(a), c + r * sin(a), 1.25, 0.9)
                }
            }
        }
    }
}

/// The light behind Index's mark (the design system's glow): her pigment
/// fading out from the core.
struct MarkGlow: View {
    var phase: IndexMark.Phase
    var size: CGFloat

    var body: some View {
        let c: Color = phase == .waiting ? Pc.wait : phase == .stopped ? Pc.ink3 : Pc.accent
        Circle()
            .fill(RadialGradient(colors: [c.opacity(phase == .working ? 0.22 : 0.14), c.opacity(0)], center: .center, startRadius: 0, endRadius: size / 2))
            .frame(width: size, height: size)
            .accessibilityHidden(true)
    }
}

// MARK: - Time

/// What the agent says first, by the hour.
enum Greeting {
    static func now(_ d: Date = .now) -> String {
        switch Calendar.current.component(.hour, from: d) {
        case 5..<11: return String(localized: "早上好")
        case 11..<14: return String(localized: "中午好")
        case 14..<18: return String(localized: "下午好")
        case 18..<23: return String(localized: "晚上好")
        default: return String(localized: "夜深了")
        }
    }
}

/// "6 分钟前" style times.
enum When {
    private static let relative: RelativeDateTimeFormatter = {
        let f = RelativeDateTimeFormatter()
        f.locale = .autoupdatingCurrent
        f.unitsStyle = .short
        return f
    }()

    static func ago(_ d: Date?) -> String {
        guard let d, d.timeIntervalSince1970 > 0 else { return "" }
        if abs(d.timeIntervalSinceNow) < 45 { return String(localized: "刚刚") }
        return relative.localizedString(for: d, relativeTo: Date())
    }

    enum Bucket: Int, CaseIterable, Hashable {
        case today, yesterday, week, earlier
        var title: String {
            switch self {
            case .today: "今天"
            case .yesterday: "昨天"
            case .week: "前 7 天"
            case .earlier: "更早"
            }
        }
    }

    static func bucket(_ d: Date?) -> Bucket {
        guard let d, d.timeIntervalSince1970 > 0 else { return .earlier }
        let cal = Calendar.current
        if cal.isDateInToday(d) { return .today }
        if cal.isDateInYesterday(d) { return .yesterday }
        if d > Date().addingTimeInterval(-7 * 86_400) { return .week }
        return .earlier
    }

    static func day(_ d: Date) -> String {
        d.formatted(.dateTime.locale(Locale(identifier: "zh_Hans")).year().month().day().hour().minute())
    }
}
