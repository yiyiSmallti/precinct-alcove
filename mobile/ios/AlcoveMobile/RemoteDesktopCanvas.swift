import AlcoveKit
import AVFoundation
import SwiftUI
import UIKit

struct RemoteDesktopStage: UIViewRepresentable {
    let ctrl: RemoteDesktopController
    let trackpad: Bool
    let upright: Bool
    let localCursor: Bool
    let content: CGSize

    func makeUIView(context: Context) -> RemoteDesktopCanvas {
        let view = RemoteDesktopCanvas(ctrl: ctrl)
        ctrl.canvas = view
        return view
    }

    func updateUIView(_ view: RemoteDesktopCanvas, context: Context) {
        view.show(content: content, trackpad: trackpad, upright: upright, localCursor: localCursor)
    }

    static func dismantleUIView(_ view: RemoteDesktopCanvas, coordinator: ()) { view.end() }
}

/// The computer's picture and the fingers on it. What a finger means is
/// ScreenTouch's business; this view feeds it and shows the result.
final class RemoteDesktopCanvas: UIView, UITextFieldDelegate {
    static let keyBarHeight: CGFloat = 52
    private static let barSize: CGFloat = 48

    private weak var ctrl: RemoteDesktopController?
    private let picture: AVSampleBufferDisplayLayer
    private let keys = KeyField()
    private let pointer = CAShapeLayer()
    private var localCursor = false

    private var touch = ScreenTouch(viewport: ScreenViewport(content: .zero, area: .zero), mode: .direct)
    private var pacer = ScreenInputPacer()
    private var fingers: [UITouch] = []
    private var upright = true
    private var keyboardHeight: CGFloat = 0
    private var link: CADisplayLink?
    private let thump = UIImpactFeedbackGenerator(style: .medium)

    init(ctrl: RemoteDesktopController) {
        self.ctrl = ctrl
        picture = ctrl.pipeline.displayLayer
        super.init(frame: .zero)
        backgroundColor = .black
        clipsToBounds = true
        isMultipleTouchEnabled = true
        layer.addSublayer(picture)

        // Keep the hotspot at the origin and the arrow at a constant size
        // as the desktop zooms. Only show it if capture omits the cursor.
        let arrow = UIBezierPath()
        arrow.move(to: .zero)
        for point in [CGPoint(x: 0, y: 18), CGPoint(x: 4, y: 14), CGPoint(x: 8, y: 22),
                      CGPoint(x: 11, y: 20), CGPoint(x: 7, y: 12), CGPoint(x: 14, y: 12)] {
            arrow.addLine(to: point)
        }
        arrow.close()
        pointer.path = arrow.cgPath
        pointer.fillColor = UIColor.black.cgColor
        pointer.strokeColor = UIColor.white.cgColor
        pointer.lineWidth = 1.4
        pointer.lineJoin = .round
        pointer.isHidden = true
        layer.addSublayer(pointer)

        keys.delegate = self
        keys.alpha = 0.01
        keys.addTarget(self, action: #selector(typed), for: .editingChanged)
        addSubview(keys)

        NotificationCenter.default.addObserver(self, selector: #selector(keyboardMoved),
                                               name: UIResponder.keyboardWillChangeFrameNotification, object: nil)
    }

    required init?(coder: NSCoder) { fatalError() }

    func show(content: CGSize, trackpad: Bool, upright: Bool, localCursor: Bool) {
        self.localCursor = localCursor
        let mode: ScreenTouch.Mode = trackpad ? .trackpad : .direct
        if touch.mode != mode {
            send(touch.cancelled())
            touch.mode = mode
            if trackpad { touch.showPointer() }
        }
        self.upright = upright
        touch.viewport.resize(content: content)
        setNeedsLayout()
    }

    /// Lets go of everything before the view goes away.
    func end() {
        send(touch.cancelled())
        link?.invalidate()
        link = nil
    }

    func toggleFit() {
        touch.viewport.show(touch.viewport.fit == .whole ? .fill : .whole)
        if touch.mode == .trackpad { touch.showPointer() }
        draw(animated: true)
    }

    // MARK: Layout

    override func layoutSubviews() {
        super.layoutSubviews()
        arrange()
    }

    private func arrange() {
        let safe = window?.safeAreaInsets ?? .zero
        var bars = upright
            ? UIEdgeInsets(top: safe.top + Self.barSize, left: 0, bottom: safe.bottom, right: 0)
            : UIEdgeInsets(top: 0, left: safe.left, bottom: 0, right: safe.right + Self.barSize)
        let typing = keys.isFirstResponder
        if typing { bars.bottom = max(safe.bottom, keyboardHeight) + Self.keyBarHeight }
        touch.viewport.resize(area: bounds.inset(by: bars), keyboard: typing)
        draw()
    }

    private func draw(animated: Bool = false) {
        CATransaction.begin()
        CATransaction.setDisableActions(!animated)
        CATransaction.setAnimationDuration(0.22)
        picture.frame = touch.viewport.frame
        pointer.position = touch.viewport.point(touch.cursor)
        pointer.isHidden = !localCursor || (touch.mode != .trackpad && !touch.knowsPointer)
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
        guard let end = n.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect, let window else { return }
        keyboardHeight = max(0, bounds.maxY - convert(window.convert(end, from: nil), from: window).minY)
        keyboardChanged()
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
