package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

// Voice input: the microphone in a composer's foot and its shortcut, the bar
// over the words while one is dictated into, and the text landing in the
// box. Recording and recognition are internal/speech's; how it is set up is
// voice_settings.go's. The microphone and its settings are this computer's,
// also while the window shows another.

// voiceUI is voice input's state, under Shell.mu except where noted.
type voiceUI struct {
	cfg  speech.Settings // as this computer keeps it, not a remote device's
	dict *speech.Dictation
	form voiceForm

	key     speech.Gesture
	mouse   speech.Gesture
	presses voicePresses

	boxes    map[string]*voiceBox // the composers drawn, by draft
	frame    int
	last     string // the composer the shortcut speaks into
	sendNext string // the draft to send once its words landed
	sendNow  string // the draft whose words landed, to send as it is drawn
	sendBy   int    // the last frame sendNow holds for
	focus    string // the draft to give the keyboard to
	note     voiceNote
	orphan   string // text whose box is gone, for the clipboard
}

// voiceBox is a composer as it was last drawn.
type voiceBox struct {
	input   *string
	frame   int
	focused bool
	caret   int // after the selection, in runes
	place   int // where to put the caret next; -1 leaves it
}

// voiceNote says something about the text that landed in draft.
type voiceNote struct {
	draft, text string
	until       time.Time
}

const voiceNoteFor = 12 * time.Second

// voiceCloseTimeout is how long quitting waits for the recognizer to end and
// its recording to be deleted.
const voiceCloseTimeout = 5 * time.Second

// voicePress is the microphone button going down or up.
type voicePress struct {
	draft string
	down  bool
	at    time.Time
}

// voicePresses carries presses from the input handler, which runs outside
// View, to the next frame.
type voicePresses struct {
	mu   sync.Mutex
	list []voicePress
}

func (p *voicePresses) add(v voicePress) {
	p.mu.Lock()
	p.list = append(p.list, v)
	p.mu.Unlock()
}

func (p *voicePresses) take() []voicePress {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.list
	p.list = nil
	return list
}

// voiceShortcut is a shortcut dictation can have.
type voiceShortcut struct {
	id    string
	mods  ui.Modifiers
	key   ui.Key
	label func() string
}

var voiceShortcuts = []voiceShortcut{
	{speech.DefaultShortcut, ui.Cmd, ui.KeyE, func() string { return keyHint("E", false) }},
	{"Mod+Shift+E", ui.Cmd | ui.Shift, ui.KeyE, func() string { return keyHint("E", true) }},
	{"Mod+Shift+Space", ui.Cmd | ui.Shift, ui.KeySpace, func() string { return keyHint(tx("空格"), true) }},
	{"Mod+Shift+M", ui.Cmd | ui.Shift, ui.KeyM, func() string { return keyHint("M", true) }},
}

func voiceShortcutOf(id string) (voiceShortcut, bool) {
	for _, k := range voiceShortcuts {
		if k.id == id {
			return k, true
		}
	}
	return voiceShortcut{}, false
}

// voiceOn reports whether this window takes dictation.
func (s *Shell) voiceOn() bool { return s.App != nil && s.voice.cfg.Enabled }

// dictation is the window's voice input, made when first used.
func (s *Shell) dictation() *speech.Dictation {
	if s.voice.dict == nil {
		s.voice.dict = &speech.Dictation{
			Recorder: s.App.SpeechRecorder,
			Settings: s.App.Voice,
			Ready:    s.App.SpeechReady,
			Transcribe: func(ctx context.Context, req speech.DictationRequest, pcm []int16, onStage func(speech.Phase)) (speech.TranscribeResult, error) {
				return s.App.TranscribeSpeech(ctx, pcm, req.Workspace, onStage)
			},
			Land: func(req speech.DictationRequest, res speech.TranscribeResult) {
				s.post(func() { s.landSpeech(req, res) })
			},
			Changed: func() { s.post(func() {}) },
		}
	}
	return s.voice.dict
}

// voiceState is how the dictation is going.
func (s *Shell) voiceState() speech.DictationState {
	if s.voice.dict == nil {
		return speech.DictationState{Phase: speech.PhaseIdle}
	}
	return s.voice.dict.State()
}

// voiceFrame begins a frame: the presses since the last, the shortcut where
// keys are the window's (they are not while a secret is typed), and the
// clipboard for text that has no box left.
func (s *Shell) voiceFrame(c *ui.Context, keys bool) {
	v := &s.voice
	v.frame++
	if v.frame > v.sendBy {
		v.sendNow = "" // its box was not drawn: the words wait to be read
	}
	if v.orphan != "" {
		c.WriteClipboard(v.orphan)
		v.orphan = ""
	}
	if !s.voiceOn() {
		return
	}
	for _, p := range v.presses.take() {
		if p.down {
			s.voiceAct(v.mouse.Down(p.at, s.voiceState().Phase), p.draft, true)
		} else {
			s.voiceAct(v.mouse.Up(p.at, v.cfg.Normalized().Mode, false), p.draft, false)
		}
	}
	k, ok := voiceShortcutOf(v.cfg.Normalized().Shortcut)
	if v.key.Held() && (!ok || c.Modifiers()&k.mods != k.mods) {
		s.voiceAct(v.key.Up(c.Now(), v.cfg.Normalized().Mode, true), v.last, false)
	}
	if v.key.Held() {
		c.After(50 * time.Millisecond)
	}
	if !keys {
		return
	}
	st := s.voiceState()
	if ok && c.Shortcut(k.mods, k.key) && (st.Phase.Active() || s.voiceTarget() != "") {
		s.voiceAct(v.key.Down(c.Now(), st.Phase), s.voiceTarget(), true)
	}
	if st.Phase.Active() && c.Shortcut(0, ui.KeyEscape) {
		s.cancelVoice()
	}
}

// voiceTarget is the composer the shortcut speaks into: the one with the
// keyboard, else the last one the page drew; "" when it has none.
func (s *Shell) voiceTarget() string {
	target := ""
	for draft, b := range s.voice.boxes {
		if b.frame != s.voice.frame-1 {
			continue
		}
		if b.focused {
			return draft
		}
		if target == "" || draft == s.voice.last {
			target = draft
		}
	}
	return target
}

// voiceAct does what a press or release asked for.
func (s *Shell) voiceAct(act speech.GestureAction, draft string, held bool) {
	switch act {
	case speech.GestureStart:
		s.startVoice(draft, held)
	case speech.GestureStop:
		s.dictation().Stop()
	case speech.GestureRelease:
		s.dictation().Release()
	}
}

// startVoice opens the microphone for the composer of draft.
func (s *Shell) startVoice(draft string, held bool) {
	if draft == "" || !s.voiceOn() {
		return
	}
	v := &s.voice
	if s.dictation().Start(speech.DictationRequest{Target: draft, Workspace: s.voiceWorkspace(draft)}, held) {
		v.last, v.focus, v.sendNext, v.note = draft, draft, "", voiceNote{}
	}
}

func (s *Shell) cancelVoice() {
	if s.voice.dict != nil {
		s.voice.dict.Cancel()
	}
	s.voice.sendNext = ""
}

// retryVoice has the recording that failed recognized again. Its words wait
// in the box to be read, also when the first try was to be sent: the message
// may have gone without them since.
func (s *Shell) retryVoice() {
	s.voice.sendNext = ""
	s.dictation().Retry()
}

// voiceDraft resolves the draft of a task or of a workspace's next task in
// the maps shown now.
func (s *Shell) voiceDraft(draft string) (*wsView, *string) {
	kind, id, _ := strings.Cut(draft, ":")
	for _, v := range s.views {
		switch {
		case v == nil:
		case kind == "new" && v.ws.ID == id:
			return v, &v.draft
		case kind == "task" && v.tasks[id] != nil:
			return v, &v.tasks[id].input
		}
	}
	return nil, nil
}

func (s *Shell) voiceWorkspace(draft string) string {
	if v, _ := s.voiceDraft(draft); v != nil && v.ws.ID != s.scratchID {
		return s.wsName(v.ws)
	}
	return ""
}

// voiceInput is where the text for draft goes: the box drawn now, else the
// task's own draft, also one of this computer's while the window shows
// another; nil when that is gone.
func (s *Shell) voiceInput(draft string) *string {
	kind, id, _ := strings.Cut(draft, ":")
	switch kind {
	case "plugin":
		// Uninstalling the plugin drops its conversation, drawn or not.
		if ch := s.chats[id]; ch != nil {
			return &ch.input
		}
		return nil
	case "preview":
		// The board keeps the words of a row that left it, out of sight.
		listed := s.takesPreview(id)
		if !listed {
			s.withLocalState(func() { listed = s.takesPreview(id) })
		}
		if !listed {
			return nil
		}
		return s.previewDraft(id)
	}
	b := s.voice.boxes[draft]
	if b != nil && b.frame >= s.voice.frame-1 {
		return b.input
	}
	_, input := s.voiceDraft(draft)
	if input == nil {
		s.withLocalState(func() { _, input = s.voiceDraft(draft) })
	}
	if input == nil && b != nil && kind == "bot" && s.hasContact(id) {
		input = b.input
	}
	return input
}

// takesPreview reports whether the board lists the row of key with a box.
func (s *Shell) takesPreview(key string) bool {
	return slices.ContainsFunc(s.taskRows(), func(r taskRow) bool { return r.key == key && s.previewTakesText(r) })
}

// hasContact reports whether the bot of page, as "home/id", is still there.
func (s *Shell) hasContact(page string) bool {
	return slices.ContainsFunc(s.bots.contacts, func(ct app.Contact) bool { return ct.Home+"/"+ct.ID == page })
}

// landSpeech puts dictated text into the box it was spoken into, where the
// caret was if the user was typing there, else after the words.
func (s *Shell) landSpeech(req speech.DictationRequest, res speech.TranscribeResult) {
	v := &s.voice
	send := v.sendNext == req.Target
	v.sendNext = ""
	if res.CleanupWarning != "" {
		v.note = voiceNote{draft: req.Target, text: res.CleanupWarning, until: time.Now().Add(voiceNoteFor)}
	}
	input := s.voiceInput(req.Target)
	if input == nil {
		v.orphan = res.Text
		s.notice = tx("听写时的输入框已经不在了，文字已复制到剪贴板")
		return
	}
	b := v.boxes[req.Target]
	shown := b != nil && b.frame >= v.frame-1
	at := len([]rune(*input))
	if shown && b.focused {
		at = b.caret
	}
	text, caret := speech.InsertTranscript(*input, res.Text, at)
	// A new editor, with the caret after the new words.
	*input = text
	composerGen[input]++
	if shown {
		b.place = caret
		if b.focused {
			v.focus = req.Target
		}
		if send {
			v.sendNow, v.sendBy = req.Target, v.frame+1
		}
	}
}

// voiceComposer is voice input in one composer, nil where it is off.
type voiceComposer struct {
	s  *Shell
	st speech.DictationState
	sp *composerSpec
	b  *voiceBox
}

// composerVoice hooks voice input into sp's box. While its words are being
// dictated, sending waits for them.
func composerVoice(pal *palette, sp *composerSpec) *voiceComposer {
	s := pal.voice
	if s == nil || !s.voiceOn() || sp.draft == "" {
		return nil
	}
	v := &s.voice
	if v.boxes == nil {
		v.boxes = map[string]*voiceBox{}
	}
	b := v.boxes[sp.draft]
	if b == nil {
		b = &voiceBox{place: -1}
		v.boxes[sp.draft] = b
	}
	b.input, b.frame = sp.input, v.frame
	vc := &voiceComposer{s: s, st: s.voiceState(), sp: sp, b: b}
	if v.sendNow == sp.draft {
		v.sendNow = ""
		if text := strings.TrimSpace(*sp.input); sp.canSend(text) {
			setDraft(sp.input, "")
			sp.send(text)
		}
	}
	if vc.busy() {
		later := func(send func(string)) func(string) {
			return func(text string) {
				// A microphone still opening has heard nothing to wait for.
				if s.dictation().CancelOpening() {
					send(text)
					return
				}
				setDraft(sp.input, text)
				vc.sendLater()
			}
		}
		sp.send = later(sp.send)
		if sp.immediate != nil {
			sp.immediate = later(sp.immediate)
		}
	}
	return vc
}

// busy reports whether words for this box are on their way.
func (vc *voiceComposer) busy() bool {
	return vc != nil && vc.st.Target == vc.sp.draft && vc.st.Phase.Active()
}

// sendLater ends the recording and has the message sent once its words are
// in the box.
func (vc *voiceComposer) sendLater() {
	vc.s.voice.sendNext = vc.sp.draft
	vc.s.dictation().Stop()
}

// room is what the microphone takes of the foot.
func (vc *voiceComposer) room() float32 {
	if vc == nil {
		return 0
	}
	return composerCtlH + 4
}

// area follows the caret of the box's editor, which is where words land.
func (vc *voiceComposer) area(area ui.Element) {
	if vc == nil {
		return
	}
	if vc.s.voice.focus == vc.sp.draft {
		vc.s.voice.focus = ""
		area.Focus()
	}
	if vc.b.place >= 0 {
		area.SetTextSelection(vc.b.place, vc.b.place)
		vc.b.place = -1
	}
	vc.b.focused = area.Focused()
	start, end := area.TextSelection()
	vc.b.caret = max(start, end)
}

// takesKey takes Enter and Escape from the box while its words are being
// dictated. Escape also cancels words on their way to another box, rather
// than stop the turn of the one with the keyboard.
func (vc *voiceComposer) takesKey(k ui.TextKey) bool {
	if vc == nil || !vc.st.Phase.Active() || k.Mods != 0 || !vc.busy() && k.Key != ui.KeyEscape {
		return false
	}
	switch k.Key {
	case ui.KeyEnter:
		if vc.s.voiceState().Phase == speech.PhaseStarting {
			return false // what is typed goes on its own, as composerVoice has it
		}
		vc.sendLater()
		return true
	case ui.KeyEscape:
		vc.s.cancelVoice()
		return true
	}
	return false
}

// button is the microphone, before the foot's send.
func (vc *voiceComposer) button(c *ui.Context, pal *palette) {
	if vc == nil {
		return
	}
	t := c.Theme()
	s, draft := vc.s, vc.sp.draft
	rec := vc.busy() && vc.st.Phase.Recording()
	label := tx("语音输入")
	if rec {
		label = tx("结束语音输入")
	}
	tip := label
	if k, ok := voiceShortcutOf(s.voice.cfg.Normalized().Shortcut); ok {
		tip += "（" + k.label() + "）"
	}
	usable := !vc.sp.disabled && (rec || !vc.st.Phase.Active())
	e := ui.Row(c).Key("voice-mic").Size(composerCtlH, composerCtlH).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		Radius(radL).Label(label).Tooltip(tip).Transition(fade).KeepFocus()
	ink := t.TextMuted
	switch {
	case rec:
		e.Background(t.Accent.Alpha(0.12))
		ink = t.Accent
	case !usable:
		ink = pal.subtle
	case e.Hovered():
		e.Background(pal.hover)
	}
	e.Children(func() { ui.Icon(c, icMic).Size(16, 16).TextColor(ink) })
	if !usable {
		e.Disabled(true)
		return
	}
	e.Cursor(ui.CursorPointer).Focusable()
	presses := &s.voice.presses
	e.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Button != 0 || ev.Kind != ui.InputPointerDown && ev.Kind != ui.InputPointerUp {
			return false
		}
		presses.add(voicePress{draft: draft, down: ev.Kind == ui.InputPointerDown, at: ev.Time})
		return true
	})
	// The keyboard and assistive technology have no press to hold.
	if e.Clicked() {
		if rec {
			s.dictation().Stop()
		} else {
			s.startVoice(draft, false)
		}
	}
}

// strip is the bar over the box's words while it is dictated into.
func (vc *voiceComposer) strip(c *ui.Context, pal *palette) {
	if vc == nil {
		return
	}
	if vc.st.Target == vc.sp.draft && vc.st.Phase != speech.PhaseIdle {
		vc.s.voiceStrip(c, pal, vc.st)
		return
	}
	note := &vc.s.voice.note
	if note.draft != vc.sp.draft || note.text == "" {
		return
	}
	left := time.Until(note.until)
	if left <= 0 {
		*note = voiceNote{}
		return
	}
	c.After(left)
	voiceBar(c, pal, "voice-note").Children(func() {
		ui.Icon(c, icAlert).Size(14, 14).TextColor(pal.subtle).Shrink(0)
		ui.Text(c, tx(note.text)).FontSize(12).TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0)
		if composerIconButton(c, pal, icClose, tx("知道了"), 24).Clicked() {
			*note = voiceNote{}
		}
	})
}

// voiceBar is the ground a dictation's bar lies on, as a mode's bar over the
// words does (composerHeadBar).
func voiceBar(c *ui.Context, pal *palette, key string) ui.Element {
	return ui.Row(c).Key(key).MinHeight(composerCtlH).Padding(2, 4, 2, 8).Gap(8).AlignItems(ui.Center).
		Radius(radL).Background(c.Theme().Accent.Alpha(0.07))
}

// voiceStrip is what a dictation is at, and the ways out of it.
func (s *Shell) voiceStrip(c *ui.Context, pal *palette, st speech.DictationState) {
	t := c.Theme()
	word := func(text string) {
		ui.Text(c, text).FontSize(12).TextColor(t.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	}
	bar := voiceBar(c, pal, "voice-strip")
	if st.Phase == speech.PhaseError {
		bar.Background(t.Danger.Alpha(0.08))
	}
	bar.Children(func() {
		switch st.Phase {
		case speech.PhaseListening:
			voiceLevel(c, st.Level)
			ui.Text(c, voiceClock(time.Since(st.Since))).FontSize(12).FontFeatures("tnum").TextColor(t.Text).Shrink(0)
			hint := tx("正在听，说完点「完成」")
			switch {
			case s.voice.key.Held() || s.voice.mouse.Held():
				hint = tx("正在听，松开就结束")
			case s.voice.sendNext == st.Target:
				hint = tx("正在听")
			}
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if smallButton(c, btnSecondary, tx("取消")).Shrink(0).Clicked() {
				s.cancelVoice()
			}
			if smallButton(c, btnSecondary, tx("完成")).Shrink(0).Clicked() {
				s.dictation().Stop()
			}
		case speech.PhaseError:
			ui.Icon(c, icAlert).Size(14, 14).TextColor(t.Danger).Shrink(0)
			ui.Text(c, st.Err).FontSize(12).TextColor(t.Text).Grow(1).MinWidth(0).Selectable()
			if st.Setup && smallButton(c, btnSecondary, tx("去设置")).Shrink(0).Clicked() {
				s.openVoiceSettings()
			}
			if st.CanRetry && smallButton(c, btnSecondary, tx("重试")).Shrink(0).Clicked() {
				s.retryVoice()
			}
			if composerIconButton(c, pal, icClose, tx("放弃这段语音"), 24).Clicked() {
				s.cancelVoice()
			}
		default:
			ui.Spinner(c)
			switch st.Phase {
			case speech.PhaseStarting:
				word(tx("正在打开麦克风…"))
			case speech.PhaseCleaning:
				word(tx("正在润色…"))
			default:
				word(tx("正在转成文字…"))
			}
			label := tx("取消")
			if st.Phase == speech.PhaseCleaning {
				label = tx("跳过润色")
			}
			if smallButton(c, btnSecondary, label).Shrink(0).Clicked() {
				if st.Phase == speech.PhaseCleaning {
					s.dictation().Cancel() // the words land as heard, and go if they were to
				} else {
					s.cancelVoice()
				}
			}
		}
	})
}

// voiceClock is how long a recording has run.
func voiceClock(d time.Duration) string {
	n := max(0, int(d/time.Second))
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

// voiceLevel is the microphone's level as a few bars.
func voiceLevel(c *ui.Context, level speech.LevelSnapshot) {
	t := c.Theme()
	const bars = 5
	const barR float32 = 1.5
	ui.Row(c).Size(22, 14).Gap(2).AlignItems(ui.Center).Shrink(0).Label(tx("音量")).Children(func() {
		for i := range bars {
			// The middle ones move most.
			share := float32(1) - float32(max(i-bars/2, bars/2-i))*0.25
			h := 3 + 11*min(1, level.RMS*1.6)*share
			ui.Box(c).Size(2.5, h).Radius(barR).Background(t.Accent)
		}
	})
}

// voiceToast keeps a dictation in sight while its box is not on the page.
func (s *Shell) voiceToast(c *ui.Context, pal *palette) {
	if !s.voiceOn() {
		return
	}
	st := s.voiceState()
	if st.Phase == speech.PhaseIdle {
		return
	}
	if b := s.voice.boxes[st.Target]; b != nil && b.frame == s.voice.frame {
		return
	}
	floatSurface(c, pal, ui.Column(c).Key("voice-toast").Absolute().Right(gutter+16).Bottom(gutter+16).Width(360).Padding(8)).
		Children(func() { s.voiceStrip(c, pal, st) })
}

// voiceCommands are the command palette's, where voice input is on.
func (s *Shell) voiceCommands(add func(command)) {
	if s.App == nil {
		return
	}
	add(command{key: "settings-voice", icon: icMic, title: tx("设置 › 语音输入"), sub: tx("用说话代替打字"), run: s.openVoiceSettings})
	if !s.voiceOn() {
		return
	}
	hint := ""
	if k, ok := voiceShortcutOf(s.voice.cfg.Normalized().Shortcut); ok {
		hint = k.label()
	}
	if s.voiceState().Phase.Recording() {
		add(command{key: "voice", icon: icMic, title: tx("结束语音输入"), hint: hint, run: func() { s.dictation().Stop() }})
	} else if target := s.voiceTarget(); target != "" {
		add(command{key: "voice", icon: icMic, title: tx("开始语音输入"), hint: hint, run: func() { s.startVoice(target, false) }})
	}
}
