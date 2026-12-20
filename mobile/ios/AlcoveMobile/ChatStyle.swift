import AlcoveKit
import SwiftUI

/// How conversations are set, as 设置 › 聊天 says. The text also follows
/// the system's text size.
struct ChatStyle: DynamicProperty {
    @AppStorage(PhoneSetting.chatSize) private var size = ChatText.defaultSize
    @AppStorage(PhoneSetting.chatSpacing) var spacing = ChatText.Spacing.standard
    @ScaledMetric(relativeTo: .body) private var scale = 1.0

    var body: Font { size == ChatText.defaultSize ? .body : .system(size: size * scale) }

    func heading(_ level: Int) -> Font {
        if size == ChatText.defaultSize { return level <= 2 ? .title3.weight(.semibold) : .headline }
        return .system(size: (level <= 2 ? size + 3 : size) * scale, weight: .semibold)
    }

    var bubbleLine: Double { spacing.line * 0.6 }
    var listGap: Double { spacing.block * 7 / 12 }
}

private struct SendsOnReturn: ViewModifier {
    @Binding var text: String
    var focused: Bool
    var send: () -> Void
    @AppStorage(PhoneSetting.returnKey) private var key = ReturnKey.newline
    /// Shift was held: this return is a line break.
    @State private var breaking = false

    func body(content: Content) -> some View {
        content
            .submitLabel(key == .send ? .send : .return)
            .onKeyPress(.return, phases: .down) { press in
                if press.modifiers.contains(.command) { send(); return .handled }
                breaking = press.modifiers.contains(.shift)
                return .ignored
            }
            .onChange(of: text) { old, new in
                guard ReturnKey.pressed(old, new) else { return }
                defer { breaking = false }
                guard key == .send, focused, !breaking else { return }
                text = old
                send()
            }
    }
}

extension View {
    /// Return sends, when 设置 › 聊天 says so; ⌘Return always does.
    func sendsOnReturn(_ text: Binding<String>, focused: Bool, send: @escaping () -> Void) -> some View {
        modifier(SendsOnReturn(text: text, focused: focused, send: send))
    }
}
