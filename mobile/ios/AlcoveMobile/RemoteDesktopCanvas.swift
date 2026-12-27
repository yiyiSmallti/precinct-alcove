import AlcoveKit
import AVFoundation
import SwiftUI
import UIKit

/// One allocation for SwiftUI, the video, local hit testing, and the optional
/// Mac display. The software keyboard temporarily replaces the bottom rows.
struct RemoteDesktopLayout: Equatable {
    static let row: CGFloat = 44
    static let mouseRow: CGFloat = 48
    let upright: Bool
    let size: CGSize
    var input: Bool
    var trackpad: Bool
    var padHidden = false

    var shortcuts: Bool { upright && input }
    var canShowPad: Bool { shortcuts && trackpad && size.height >= 400 }
    var padHeight: CGFloat { canShowPad && !padHidden ? 116 : 0 }
    var bottom: CGFloat { (shortcuts ? Self.row : 0) + (padHeight > 0 ? Self.mouseRow : 0) }

    var picture: CGSize {
        upright ? CGSize(width: size.width, height: size.height - Self.row - bottom - padHeight)
                : CGSize(width: size.width - Self.row, height: size.height)
    }
}

struct RemoteDesktopStage: UIViewRepresentable {
    let ctrl: RemoteDesktopController
    let layout: RemoteDesktopLayout
    let content: CGSize
    let localCursor: Bool

    func makeUIView(context: Context) -> RemoteDesktopCanvas {
        let view = RemoteDesktopCanvas(ctrl: ctrl)
        ctrl.canvas = view
        return view
    }

    func updateUIView(_ view: RemoteDesktopCanvas, context: Context) {
        view.show(content: content, layout: layout, localCursor: localCursor)
    }

    static func dismantleUIView(_ view: RemoteDesktopCanvas, coordinator: ()) { view.end() }
}

/// The computer's picture and the fingers on it. What a finger means is
/// ScreenTouch's business; this view feeds it and shows the result.
final class RemoteDesktopCanvas: UIView, UITextFieldDelegate {
    /// Always reserved for the controls, in either orientation.
    static let barSize: CGFloat = RemoteDesktopLayout.row

    private weak var ctrl: RemoteDesktopController?
    private let picture: AVSampleBufferDisplayLayer
    private let keys = KeyField()
    private let stage = CALayer()
    private let pad = UILabel()
    private let scrollStrip = CALayer()
    private let cursor = CAShapeLayer()
    private var localCursor = false

    private var touch = ScreenTouch(viewport: ScreenViewport(content: .zero, area: .zero), mode: .direct)
    private var pacer = ScreenInputPacer()
    var interacting: Bool { touch.isTouching || pacer.isWaiting }
    private var fingers: [UITouch] = []
    private var layout = RemoteDesktopLayout(upright: true, size: .zero, input: false, trackpad: false)
    private var link: CADisplayLink?
    private let thump = UIImpactFeedbackGenerator(style: .medium)

    init(ctrl: RemoteDesktopController) {
        self.ctrl = ctrl
        picture = ctrl.pipeline.displayLayer
        super.init(frame: .zero)
        backgroundColor = .black
        clipsToBounds = true
        isMultipleTouchEnabled = true
        stage.masksToBounds = true
        layer.addSublayer(stage)
        stage.addSublayer(picture)

        // Only visible after the computer confirms it left the cursor out.
        let arrow = UIBezierPath()
        arrow.move(to: .zero)
        for p in [CGPoint(x: 0, y: 20), CGPoint(x: 5, y: 15), CGPoint(x: 9, y: 24),
                  CGPoint(x: 13, y: 22), CGPoint(x: 9, y: 13), CGPoint(x: 16, y: 13)] { arrow.addLine(to: p) }
        arrow.close()
        cursor.path = arrow.cgPath
        cursor.anchorPoint = .zero
        cursor.strokeColor = UIColor.white.cgColor
        cursor.fillColor = UIColor.black.cgColor
        cursor.lineJoin = .round
        cursor.lineWidth = 1.5
        cursor.shadowOpacity = 0.65
        cursor.shadowRadius = 2
        cursor.shadowOffset = CGSize(width: 0, height: 1)
        cursor.isHidden = true
        stage.addSublayer(cursor)

        pad.isUserInteractionEnabled = false
        pad.backgroundColor = UIColor(white: 0.12, alpha: 1)
        pad.layer.cornerCurve = .continuous
        pad.layer.cornerRadius = 16
        pad.layer.borderWidth = 0.5
        pad.layer.borderColor = UIColor(white: 0.25, alpha: 1).cgColor
        pad.clipsToBounds = true
        pad.font = .preferredFont(forTextStyle: .caption1)
        pad.adjustsFontSizeToFitWidth = true
        pad.textColor = UIColor(white: 0.76, alpha: 1)
        pad.textAlignment = .center
        pad.isHidden = true
        scrollStrip.backgroundColor = UIColor(white: 1, alpha: 0.24).cgColor
        scrollStrip.cornerRadius = 1.5
        pad.layer.addSublayer(scrollStrip)
        addSubview(pad)

        keys.delegate = self
        keys.alpha = 0.01
        keys.addTarget(self, action: #selector(typed), for: .editingChanged)
        addSubview(keys)

        NotificationCenter.default.addObserver(self, selector: #selector(keyboardMoved),
                                               name: UIResponder.keyboardWillChangeFrameNotification, object: nil)
    }

    required init?(coder: NSCoder) { fatalError() }

    func show(content: CGSize, layout: RemoteDesktopLayout, localCursor: Bool) {
        self.localCursor = localCursor
        let paused = ctrl?.inputStalled == true
        scrollStrip.isHidden = paused
        pad.text = paused ? nil : String(localized: "单指移动指针 · 轻点单击 · 右侧滚动")
        let trackpad = layout.trackpad
        let mode: ScreenTouch.Mode = trackpad ? .trackpad : .direct
        if self.layout.upright != layout.upright || touch.mode != mode || touch.viewport.content != content { letGo() }
        if touch.mode != mode {
            touch.mode = mode
            if trackpad { touch.showPointer() }
        }
        self.layout = layout
        if touch.viewport.content != content {
            touch.viewport.resize(content: content)
            if trackpad { touch.showPointer() }
        }
        setNeedsLayout()
    }

    /// Lets go of everything before the view goes away.
    func end() {
        send(touch.cancelled())
        link?.invalidate()
        link = nil
    }

    /// Forgets the fingers on the picture: what they held is gone.
    func letGo() {
        fingers = []
        send(touch.cancelled())
        pacer = ScreenInputPacer()
        run()
    }

    func toggleFit() {
        letGo()
        touch.viewport.show(touch.viewport.fit == .whole ? .fill : .whole)
        if touch.mode == .trackpad { touch.showPointer() }
        draw(animated: true)
    }

    func press(_ button: ScreenTouch.PointerButton) {
        guard let ctrl, ctrl.canInput else { return }
        send(touch.press(button))
        draw()
        run()
    }

    // MARK: Layout

    override func layoutSubviews() {
        super.layoutSubviews()
        arrange()
    }

    private func arrange() {
        let safe = window?.safeAreaInsets ?? .zero
        var bars = layout.upright
            ? UIEdgeInsets(top: safe.top + Self.barSize, left: 0, bottom: safe.bottom + layout.bottom, right: 0)
            : UIEdgeInsets(top: 0, left: safe.left, bottom: 0, right: safe.right + Self.barSize)
        let typing = keys.isFirstResponder
        if typing {
            // The keyboard changes coordinate spaces while rotating. Use
            // the overlap in this view instead of the old screen frame.
            let covered = bounds.intersection(keyboardLayoutGuide.layoutFrame)
            let height = covered.maxY >= bounds.maxY - 1 ? covered.height : 0
            bars.bottom = max(safe.bottom, height) + RemoteDesktopLayout.row
        }
        var area = bounds.inset(by: bars)
        let padHeight = !typing && touch.mode == .trackpad ? layout.padHeight : 0
        area.size.height -= padHeight
        guard area.width > 0, area.height > 0 else { return }
        if area != touch.viewport.area || padHeight != touch.viewport.padHeight {
            letGo()
            touch.viewport.resize(area: area, keyboard: typing, padHeight: padHeight)
            if typing || touch.mode == .trackpad { touch.showPointer() }
        }
        draw()
    }

    private func draw(animated: Bool = false) {
        CATransaction.begin()
        CATransaction.setDisableActions(!animated)
        CATransaction.setAnimationDuration(0.22)
        stage.bounds = touch.viewport.area
        stage.position = CGPoint(x: touch.viewport.area.midX, y: touch.viewport.area.midY)
        picture.frame = touch.viewport.frame
        let padFrame = touch.viewport.padFrame
        if touch.padArea != padFrame {
            touch.padArea = padFrame
            pad.isHidden = padFrame.isEmpty
            // The buttons share the pad's background, but not its touch area.
            pad.frame = padFrame.isEmpty ? .zero : CGRect(
                origin: padFrame.origin, size: CGSize(width: padFrame.width,
                                                      height: padFrame.height + RemoteDesktopLayout.mouseRow))
            if !padFrame.isEmpty {
                let height = min(72, padFrame.height * 0.55)
                scrollStrip.frame = CGRect(x: padFrame.width - ScreenTouch.scrollStripWidth / 2 - 1.5,
                                           y: (padFrame.height - height) / 2, width: 3, height: height)
            }
        }
        let pt = touch.viewport.point(touch.cursor)
        cursor.isHidden = !localCursor || touch.mode != .trackpad || !touch.viewport.area.insetBy(dx: -1, dy: -1).contains(pt)
        if !cursor.isHidden {
            let scale = touch.viewport.pointerScale
            cursor.setAffineTransform(CGAffineTransform(scaleX: scale, y: scale))
            cursor.position = pt
        }
        CATransaction.commit()
        if let ctrl, ctrl.fit != touch.viewport.fit {
            // Layout runs inside SwiftUI's update, which must not change state.
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.ctrl?.fit = self.touch.viewport.fit
            }
        }
    }

    // MARK: Fingers

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        guard !touch.isHolding else { return }
        fingers += touches
        act(event) { $0.began($1, at: $2) }
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) {
        act(event) { $0.moved($1, at: $2) }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        guard fingers.contains(where: touches.contains) else { return }
        fingers.removeAll(where: touches.contains)
        act(event) { $0.ended(left: $1.count, at: $2) }
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        fingers = []
        act(event) { touch, _, _ in touch.cancelled() }
    }

    private func act(_ event: UIEvent?, _ step: (inout ScreenTouch, [CGPoint], TimeInterval) -> [ScreenInputRequest]) {
        send(step(&touch, fingers.map { $0.location(in: self) }, event?.timestamp ?? CACurrentMediaTime()))
        draw()
        run()
    }

    private func send(_ events: [ScreenInputRequest]) {
        let now = CACurrentMediaTime()
        for e in events {
            for out in pacer.push(e, at: now) { ctrl?.sendInput(out) }
        }
    }

    /// Keeps time only while something is waiting for it.
    private func run() {
        let needed = touch.needsTick || pacer.isWaiting
        if needed, link == nil {
            let l = CADisplayLink(target: LinkTarget(self), selector: #selector(LinkTarget.tick))
            l.add(to: .main, forMode: .common)
            link = l
        } else if !needed {
            link?.invalidate()
            link = nil
        }
    }

    fileprivate func tick() {
        let now = CACurrentMediaTime(), held = touch.isHolding
        send(touch.tick(at: now))
        for out in pacer.flush(at: now) { ctrl?.sendInput(out) }
        if touch.isHolding, !held { thump.impactOccurred() }
        draw()
        run()
    }

    /// A display link keeps its target; this keeps it from keeping the view.
    private final class LinkTarget: NSObject {
        weak var view: RemoteDesktopCanvas?
        init(_ view: RemoteDesktopCanvas) { self.view = view }
        @MainActor @objc func tick() { view?.tick() }
    }

    // MARK: Keyboard

    func toggleKeyboard() {
        if keys.isFirstResponder { keys.resignFirstResponder() } else { keys.becomeFirstResponder() }
    }

    func textFieldDidBeginEditing(_ field: UITextField) { keyboardChanged() }
    func textFieldDidEndEditing(_ field: UITextField) { keyboardChanged() }

    private func keyboardChanged() {
        ctrl?.keyboardUp = keys.isFirstResponder
        if !keys.isFirstResponder { ctrl?.modifiers = 0 }
        arrange()
        // What is being typed into is most likely where the last click was.
        if keys.isFirstResponder { touch.showPointer() }
        draw(animated: true)
    }

    @objc private func keyboardMoved(_ n: Notification) {
        setNeedsLayout()
    }

    /// Passes on what was typed once an input method has settled on it. The
    /// field still holds the composition while it reports the chosen word, so
    /// this looks after the keyboard is done with it.
    @objc private func typed() {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            let composing = self.keys.markedTextRange.flatMap { self.keys.text(in: $0) } ?? ""
            if self.ctrl?.composing != composing { self.ctrl?.composing = composing }
            guard composing.isEmpty else { return }
            let change = self.keys.take()
            for _ in 0..<change.deleted { self.ctrl?.sendKey(MacKey.delete) }
            self.ctrl?.type(change.typed)
        }
    }

    func textFieldDidChangeSelection(_ field: UITextField) { typed() }

    /// Shortcuts are letters on a key, not something to compose words from.
    func modifiersChanged(held: Bool) {
        let type: UIKeyboardType = held ? .asciiCapable : .default
        guard keys.keyboardType != type else { return }
        keys.keyboardType = type
        keys.reloadInputViews()
    }

    func textFieldShouldReturn(_ field: UITextField) -> Bool {
        ctrl?.sendKey(MacKey.returnKey)
        return false
    }

    /// Holds filler for the delete key to eat: the system stops repeating it in
    /// an empty field. What is missing from the filler was deleted, what comes
    /// after it was typed.
    private final class KeyField: UITextField {
        private static let filler = String(repeating: " 1", count: 100)
        private var left = 0

        override init(frame: CGRect) {
            super.init(frame: CGRect(x: 0, y: 0, width: 1, height: 1))
            autocorrectionType = .no
            autocapitalizationType = .none
            spellCheckingType = .no
            smartQuotesType = .no
            smartDashesType = .no
            smartInsertDeleteType = .no
            inlinePredictionType = .no
            keyboardAppearance = .dark
            isAccessibilityElement = false
            fill()
        }

        required init?(coder: NSCoder) { fatalError() }

        private func fill() {
            text = Self.filler
            left = Self.filler.count
        }

        func take() -> (deleted: Int, typed: String) {
            let now = text ?? "", had = Self.filler.prefix(left)
            let kept = now.commonPrefix(with: String(had), options: .literal).count
            let out = (deleted: left - kept, typed: String(now.dropFirst(kept)))
            left = kept
            if !out.typed.isEmpty || left < 40 { fill() }
            return out
        }
    }
}
