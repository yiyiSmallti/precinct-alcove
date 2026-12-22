import SwiftUI
import WebKit

/// These exact resources also ship in the Go binary. The model's response
/// is always a structured argument to the page, never part of its source.
enum OpenUIAssets {
    private static func resource(_ name: String) -> Data? {
        guard let url = Bundle.main.url(forResource: name, withExtension: nil, subdirectory: "OpenUI") else { return nil }
        return try? Data(contentsOf: url)
    }

    static let prompt = resource("prompt.txt").map {
        String(decoding: $0, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
    }
    static let document: String? = {
        guard let html = resource("index.html"), let runtime = resource("runtime.gz") else { return nil }
        return String(decoding: html, as: UTF8.self)
            .replacingOccurrences(of: "__RUNTIME_GZIP__", with: runtime.base64EncodedString())
    }()
}

struct OpenUIReply: View {
    let code: String
    let streaming: Bool
    @Environment(\.visualDraft) private var draft
    @Environment(\.colorScheme) private var scheme
    @State private var height: CGFloat = 180
    @State private var snapshot: String?
    @State private var link: URL?
    @State private var source = false
    @State private var failed = false
    @State private var visible = false
    @State private var revision = 0

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Label("OpenUI", systemImage: "rectangle.3.group").font(.subheadline.weight(.semibold))
                Spacer()
                if streaming { Text("生成中").font(.caption).foregroundStyle(Pc.ink2) }
                if failed {
                    Button("重试") { failed = false; source = false }
                } else {
                    Button(source ? "查看界面" : "查看源码") { source.toggle() }
                }
            }
            .buttonStyle(.plain).font(.footnote).foregroundStyle(Pc.ink).padding(12)
            if let link {
                VStack(alignment: .leading) {
                    Text(link.absoluteString).font(.caption).textSelection(.enabled)
                    HStack {
                        Link("打开链接", destination: link)
                        Spacer()
                        Button("取消") { self.link = nil }
                    }
                }.padding(12)
            }
            if source || failed || OpenUIAssets.document == nil {
                CodeBlock(lang: "openui", text: code)
            } else if visible {
                OpenUIPage(code: code, streaming: streaming, dark: scheme == .dark, draft: draft,
                           height: $height, snapshot: $snapshot, link: $link, failed: $failed)
                    .id(revision)
                    .frame(height: height)
            } else {
                Color.clear.frame(height: height)
            }
        }
        .background(Pc.paper, in: RoundedRectangle(cornerRadius: Pc.rCard))
        .clipShape(RoundedRectangle(cornerRadius: Pc.rCard))
        .overlay(RoundedRectangle(cornerRadius: Pc.rCard).strokeBorder(Pc.line))
        .onAppear { visible = true }
        .onDisappear { visible = false }
        .onChange(of: code) { old, new in
            if !new.hasPrefix(old.trimmingCharacters(in: .whitespacesAndNewlines)) {
                snapshot = nil
                link = nil
                revision += 1
            }
        }
    }
}

private struct OpenUIPage: UIViewRepresentable {
    let code: String
    let streaming: Bool
    let dark: Bool
    let draft: Binding<String>?
    @Binding var height: CGFloat
    @Binding var snapshot: String?
    @Binding var link: URL?
    @Binding var failed: Bool

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.userContentController.add(context.coordinator, name: "openui")
        let view = WKWebView(frame: .zero, configuration: config)
        view.navigationDelegate = context.coordinator
        view.isOpaque = false
        view.scrollView.isScrollEnabled = false
        view.scrollView.contentInsetAdjustmentBehavior = .never
        view.loadHTMLString(OpenUIAssets.document ?? "", baseURL: nil)
        context.coordinator.startTimeout()
        return view
    }

    func updateUIView(_ view: WKWebView, context: Context) {
        context.coordinator.parent = self
        context.coordinator.render(view)
    }

    static func dismantleUIView(_ view: WKWebView, coordinator: Coordinator) {
        coordinator.active = false
        view.configuration.userContentController.removeScriptMessageHandler(forName: "openui")
        view.navigationDelegate = nil
        view.stopLoading()
    }

    @MainActor final class Coordinator: NSObject, WKScriptMessageHandler, WKNavigationDelegate {
        var parent: OpenUIPage
        var active = true
        private var ready = false
        private var sending = false
        private var sent: Input?

        private struct Input: Equatable {
            let code: String
            let streaming, dark, writable: Bool
        }

        init(_ parent: OpenUIPage) { self.parent = parent }

        func startTimeout() {
            DispatchQueue.main.asyncAfter(deadline: .now() + 12) { [weak self] in
                guard let self, active, !ready else { return }
                parent.failed = true
            }
        }

        func render(_ view: WKWebView) {
            guard active, ready, !sending else { return }
            let input = Input(code: parent.code, streaming: parent.streaming, dark: parent.dark, writable: parent.draft != nil)
            guard input != sent else { return }
            var data: [String: Any] = ["code": input.code, "streaming": input.streaming, "dark": input.dark, "writable": input.writable]
            if sent == nil, let snapshot = parent.snapshot,
               let state = try? JSONSerialization.jsonObject(with: Data(snapshot.utf8)) as? [String: Any] {
                data["state"] = state
            }
            sent = input
            sending = true
            view.callAsyncJavaScript("window.alcoveRender(input)", arguments: ["input": data], in: nil, in: .page) {
                [weak self, weak view] result in
                guard let self, active, let view else { return }
                sending = false
                if case .failure = result { parent.failed = true; return }
                render(view)
            }
        }

        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            guard active, message.frameInfo.isMainFrame, let view = message.webView,
                  let event = message.body as? [String: Any] else { return }
            if event["failed"] as? Bool == true { parent.failed = true; return }
            if event["ready"] as? Bool == true { ready = true; render(view) }
            if let h = event["height"] as? Int, h > 0 {
                parent.height = CGFloat(min(16384, max(56, h + 4)))
                view.scrollView.isScrollEnabled = h > 16384
            }
            if let value = event["state"] as? String, value.utf8.count <= 256 * 1024 { parent.snapshot = value }
            guard !parent.streaming else { return }
            if let url = event["link"] as? String, url.utf8.count <= 4096, let destination = URL(string: url),
               destination.scheme == "https", destination.host?.isEmpty == false, destination.user == nil, destination.password == nil {
                parent.link = destination
            }
            if let draft = parent.draft, let text = event["draft"] as? String, !text.isEmpty, text.utf8.count <= 64 * 1024 {
                draft.wrappedValue += (draft.wrappedValue.isEmpty ? "" : "\n\n") + text
            }
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                     decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            decisionHandler(action.request.url?.absoluteString == "about:blank" && !action.shouldPerformDownload ? .allow : .cancel)
        }
        func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
            if active { parent.failed = true }
        }
    }
}
