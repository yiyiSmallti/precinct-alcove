import AlcoveKit
import AVFoundation
import SwiftUI

/// The camera box on the pairing page: asks for the camera, then hands
/// over each new Alcove pairing QR code (or the demo code) it sees while
/// not paused.
struct QRScanBox: View {
    /// Width over height.
    var ratio: CGFloat = 1
    /// Set while a code is being tried.
    var paused = false
    var onCode: (String) -> Void
    @State private var state: CameraState = .checking

    enum CameraState { case checking, ready, denied, unavailable }

    var body: some View {
        ZStack {
            switch state {
            case .ready:
                QRScannerView(paused: paused, onCode: onCode)
                Viewfinder()
            case .checking:
                Spinner(size: 22, color: Pc.termInk)
            case .denied:
                placeholder("camera.badge.ellipsis", String(localized: "相机权限已关闭"), String(localized: "设置 › Alcove › 相机"))
            case .unavailable:
                placeholder("camera", String(localized: "没有可用的相机"), nil)
            }
        }
        .frame(maxWidth: .infinity)
        .aspectRatio(ratio, contentMode: .fit)
        .background(Pc.term, in: RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
        .clipShape(RoundedRectangle(cornerRadius: Pc.rPaper, style: .continuous))
        .task { state = await Self.authorize() }
    }

    private func placeholder(_ symbol: String, _ title: String, _ detail: String?) -> some View {
        VStack(spacing: 8) {
            Image(systemName: symbol).scaledFont(30, weight: .light, relativeTo: .title).accessibilityHidden(true)
            Text(title).font(.pcEmptyTitle)
            if let detail { Text(detail).font(.footnote).multilineTextAlignment(.center).opacity(0.75) }
        }
        .foregroundStyle(Pc.termInk)
        .padding(24)
    }

    private static func authorize() async -> CameraState {
        guard AVCaptureDevice.default(for: .video) != nil else { return .unavailable }
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized: return .ready
        case .notDetermined: return await AVCaptureDevice.requestAccess(for: .video) ? .ready : .denied
        default: return .denied
        }
    }
}

/// Four corner brackets around a square in the middle, and a line of help.
private struct Viewfinder: View {
    var body: some View {
        GeometryReader { g in
            let side = min(g.size.width, g.size.height) - 84
            VStack(spacing: 14) {
                Brackets()
                    .stroke(.white.opacity(0.9), style: StrokeStyle(lineWidth: 3, lineCap: .round, lineJoin: .round))
                    .frame(width: side, height: side)
                Text("对准电脑上的二维码").font(.footnote.weight(.medium)).foregroundStyle(.white.opacity(0.8))
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .padding(.top, 20)
        }
        .allowsHitTesting(false)
    }
}

private struct Brackets: Shape {
    var length: CGFloat = 28
    var radius: CGFloat = 12

    func path(in r: CGRect) -> Path {
        var p = Path()
        let corners: [(CGPoint, CGFloat, CGFloat)] = [
            (CGPoint(x: r.minX, y: r.minY), 1, 1),
            (CGPoint(x: r.maxX, y: r.minY), -1, 1),
            (CGPoint(x: r.maxX, y: r.maxY), -1, -1),
            (CGPoint(x: r.minX, y: r.maxY), 1, -1),
        ]
        for (c, dx, dy) in corners {
            p.move(to: CGPoint(x: c.x, y: c.y + dy * length))
            p.addArc(tangent1End: c, tangent2End: CGPoint(x: c.x + dx * length, y: c.y), radius: radius)
            p.addLine(to: CGPoint(x: c.x + dx * length, y: c.y))
        }
        return p
    }
}

private struct QRScannerView: UIViewRepresentable {
    var paused: Bool
    var onCode: (String) -> Void

    func makeUIView(context: Context) -> ScannerView {
        let v = ScannerView()
        v.onCode = onCode
        v.paused = paused
        v.start()
        return v
    }

    func updateUIView(_ v: ScannerView, context: Context) {
        v.onCode = onCode
        v.paused = paused
    }

    static func dismantleUIView(_ v: ScannerView, coordinator: ()) { v.stop() }
}

private final class ScannerView: UIView, AVCaptureMetadataOutputObjectsDelegate {
    override class var layerClass: AnyClass { AVCaptureVideoPreviewLayer.self }
    var onCode: ((String) -> Void)?
    var paused = false
    private let session = AVCaptureSession()
    /// The code handed over last. It stays in view after a failed try; the
    /// page has it in its field to try again, so only a new code goes.
    private var last: String?

    func start() {
        guard let device = AVCaptureDevice.default(for: .video),
              let input = try? AVCaptureDeviceInput(device: device), session.canAddInput(input) else { return }
        session.addInput(input)
        let out = AVCaptureMetadataOutput()
        guard session.canAddOutput(out) else { return }
        session.addOutput(out)
        out.setMetadataObjectsDelegate(self, queue: .main)
        out.metadataObjectTypes = [.qr]
        let preview = layer as! AVCaptureVideoPreviewLayer
        preview.session = session
        preview.videoGravity = .resizeAspectFill
        let s = session
        DispatchQueue.global(qos: .userInitiated).async { s.startRunning() }
    }

    func stop() {
        let s = session
        DispatchQueue.global(qos: .utility).async { s.stopRunning() }
    }

    nonisolated func metadataOutput(_ output: AVCaptureMetadataOutput, didOutput objects: [AVMetadataObject], from connection: AVCaptureConnection) {
        let code = objects.compactMap { ($0 as? AVMetadataMachineReadableCodeObject)?.stringValue }.first { $0.hasPrefix("alcove-pair:") || DemoDesktop.isCode($0) }
        guard let code else { return }
        MainActor.assumeIsolated {
            guard !paused, code != last else { return }
            last = code
            UINotificationFeedbackGenerator().notificationOccurred(.success)
            onCode?(code)
        }
    }
}
