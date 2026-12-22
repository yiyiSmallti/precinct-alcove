package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

// standInMic is a microphone that hears a second of sound.
type standInMic struct {
	mu      sync.Mutex
	open    bool
	started int
}

func (m *standInMic) Permission() speech.PermissionStatus             { return speech.PermissionAuthorized }
func (m *standInMic) RequestPermission(context.Context) (bool, error) { return true, nil }
func (m *standInMic) Devices() ([]speech.AudioDevice, error) {
	return []speech.AudioDevice{{ID: "usb", Name: "桌面麦克风"}}, nil
}
func (m *standInMic) Start(_ context.Context, _ string, onLevel func(speech.LevelSnapshot), _ func()) (speech.CaptureSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.open, m.started = true, m.started+1
	go func() {
		for m.isOpen() {
			onLevel(speech.LevelSnapshot{RMS: 0.5, Peak: 0.5, Speaking: true})
			time.Sleep(50 * time.Millisecond)
		}
	}()
	return m, nil
}
func (m *standInMic) Stop() ([]int16, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.open = false
	pcm := make([]int16, speech.SampleRate)
	for i := range pcm {
		pcm[i] = int16(4000 * (1 - 2*(i/20%2)))
	}
	return pcm, nil
}
func (m *standInMic) Cancel() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.open = false
}
func (m *standInMic) isOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open
}
func (m *standInMic) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started
}

// speechStandIn is a transcription service on this computer that hears what
// the test says.
type speechStandIn struct {
	*httptest.Server
	mu       sync.Mutex
	says     string
	fail     bool
	requests []string
}

func newSpeechStandIn(t *testing.T, says string) *speechStandIn {
	h := &speechStandIn{says: says}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.requests = append(h.requests, r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		switch {
		case h.fail:
			w.WriteHeader(http.StatusBadGateway)
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			w.Write([]byte(`{"choices":[{"message":{"content":"润色过的话"}}]}`))
		default:
			w.Write([]byte(`{"text":"` + h.says + `"}`))
		}
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *speechStandIn) set(fail bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fail = fail
}

func (h *speechStandIn) sent() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.requests)
}

// voiceShell is a window with voice input on, a stand-in microphone and a
// transcription service, on a new task's page.
func voiceShell(t *testing.T, says string) (*Shell, *ui.Tester, *wsView, *standInMic, *speechStandIn) {
	t.Helper()
	s, tt := newShell(t)
	mic, srv := &standInMic{}, newSpeechStandIn(t, says)
	s.App.SetSpeechRecorder(mic)
	at, err := speech.NormalizeTranscriptionEndpoint(srv.URL + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	cfg := speech.Settings{Enabled: true, Engine: speech.EngineOpenAI, Cloud: speech.CloudConfig{BaseURL: srv.URL + "/v1", ConsentedEndpoint: at}}
	if err := s.App.SaveVoice(cfg); err != nil {
		t.Fatal(err)
	}
	s.reload()
	v := openWorkspace(s, "rt1")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, ""
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	return s, tt, v, mic, srv
}

func voicePhase(s *Shell) speech.Phase { return s.voiceState().Phase }

func TestVoiceIsOffByDefault(t *testing.T) {
	s, tt := newShell(t)
	mic := &standInMic{}
	s.App.SetSpeechRecorder(mic)
	v := openWorkspace(s, "rt1")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, ""
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find("语音输入"); ok {
		t.Error("a microphone without voice input on")
	}
	tt.Key(ui.Cmd, ui.KeyE)
	tt.Frame()
	if mic.count() != 0 {
		t.Error("the shortcut records without voice input on")
	}
}

// The button, start to end: a click records, another has the words land at
// the caret, through the service agreed to.
func TestVoiceButton(t *testing.T) {
	s, tt, v, mic, srv := voiceShell(t, "世界")
	s.mu.Lock()
	setDraft(&v.draft, "你好朋友")
	s.mu.Unlock()
	tt.Frame()
	tt.Key(0, ui.KeyLeft)
	tt.Key(0, ui.KeyLeft)
	if err := tt.Click("语音输入"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	for _, text := range []string{"正在听，说完点「完成」", "取消", "完成"} {
		if !tt.HasText(text) {
			t.Errorf("while recording the box does not say %q: %q", text, tt.Texts())
		}
	}
	if err := tt.Click("结束语音输入"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return v.draft != "你好朋友" })
	if v.draft != "你好世界朋友" || mic.count() != 1 {
		t.Fatalf("draft %q after %d recordings", v.draft, mic.count())
	}
	if got := srv.sent(); len(got) != 1 || !strings.Contains(got[0], "RIFF") || !strings.Contains(got[0], "项目 A") {
		t.Fatalf("the service was sent %d requests", len(got))
	}
	// The caret stands after the words, and typing goes on there.
	tt.Frame()
	tt.Type("！")
	if v.draft != "你好世界！朋友" {
		t.Fatalf("typing went on in %q", v.draft)
	}
}

// Holding the button talks until it is let go.
func TestVoiceButtonHeld(t *testing.T) {
	s, tt, v, _, _ := voiceShell(t, "按住说的")
	r, ok := tt.Find("语音输入")
	if !ok {
		t.Fatal("no microphone")
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.Press(x, y)
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	if !tt.HasText("正在听，松开就结束") {
		t.Error("the bar does not say that letting go ends it")
	}
	tt.Advance(time.Second)
	tt.Release(x, y)
	until(t, tt, s, func() bool { return v.draft == "按住说的" })
}

func TestVoiceShortcut(t *testing.T) {
	s, tt, v, mic, _ := voiceShell(t, "快捷键")
	tap := func() {
		tt.Key(ui.Cmd, ui.KeyE)
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
		tt.HoldModifiers(0)
		tt.Frame()
	}
	tap()
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	tt.Advance(2 * time.Second)
	if voicePhase(s) != speech.PhaseListening {
		t.Fatal("a tap does not keep recording")
	}
	tap()
	until(t, tt, s, func() bool { return v.draft == "快捷键" })

	// Held, the key repeats, and letting ⌘ go ends it.
	tt.Key(ui.Cmd, ui.KeyE)
	for range 5 {
		tt.Advance(100 * time.Millisecond)
		tt.Key(ui.Cmd, ui.KeyE)
	}
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	tt.HoldModifiers(0)
	until(t, tt, s, func() bool { return v.draft == "快捷键快捷键" })

	// Escape gives a recording up.
	tap()
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	tt.Key(0, ui.KeyEscape)
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseIdle })
	if v.draft != "快捷键快捷键" || mic.count() != 3 {
		t.Fatalf("draft %q, %d recordings", v.draft, mic.count())
	}
}

// A service that fails leaves the recording to try again.
func TestVoiceRetry(t *testing.T) {
	s, tt, v, mic, srv := voiceShell(t, "再来")
	srv.set(true)
	tt.Click("语音输入")
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	tt.Click("完成")
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseError })
	srv.set(false)
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return v.draft == "再来" })
	if mic.count() != 1 {
		t.Fatalf("recorded %d times", mic.count())
	}
}

// Enter while recording sends once the words are in the box.
func TestVoiceEnterWaitsForTheWords(t *testing.T) {
	s, tt, _, _, _ := voiceShell(t, "说完就发")
	var sent []string
	input := "先打的"
	card := ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		pal := useTheme(c, s.settings.Appearance)
		pal.voice = s
		s.voiceFrame(c, true)
		composerCard(c, pal, composerSpec{input: &input, draft: "bot:x", lines: 1, send: func(text string) { sent = append(sent, text) }})
	}, 800, 300)
	_ = tt
	card.Frame()
	if err := card.Click("语音输入"); err != nil {
		t.Fatal(err)
	}
	until(t, card, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	card.Frame()
	card.Key(0, ui.KeyEnter)
	until(t, card, s, func() bool { return len(sent) > 0 })
	if sent[0] != "先打的说完就发" || len(sent) != 1 || input != "" {
		t.Fatalf("sent %q, the box holds %q", sent, input)
	}
}

// Enter while the microphone is still opening sends what is typed: nothing was
// heard to wait for.
func TestVoiceEnterWhileOpening(t *testing.T) {
	s, _, _, _, _ := voiceShell(t, "没听到")
	mic := &openingMic{ready: make(chan struct{})}
	s.App.SetSpeechRecorder(mic)
	var sent []string
	input := ""
	card := ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		pal := useTheme(c, s.settings.Appearance)
		pal.voice = s
		s.voiceFrame(c, true)
		composerCard(c, pal, composerSpec{input: &input, draft: "bot:x", lines: 1, send: func(text string) { sent = append(sent, text) }})
	}, 800, 300)
	card.Frame()
	if err := card.Click("语音输入"); err != nil {
		t.Fatal(err)
	}
	card.Frame()
	card.Key(0, ui.KeyEnter)
	if voicePhase(s) != speech.PhaseStarting || len(sent) != 0 {
		t.Fatalf("Enter in an empty box: phase %v, sent %q", voicePhase(s), sent)
	}
	card.Type("先打的")
	card.Key(0, ui.KeyEnter)
	if voicePhase(s) != speech.PhaseIdle || !slices.Equal(sent, []string{"先打的"}) || input != "" {
		t.Fatalf("phase %v, sent %q, the box holds %q", voicePhase(s), sent, input)
	}
	close(mic.ready)
	until(t, card, s, func() bool { return !mic.isOpen() && mic.count() == 1 })
}

// openingMic takes until ready to open.
type openingMic struct {
	standInMic
	ready chan struct{}
}

func (m *openingMic) Start(ctx context.Context, id string, onLevel func(speech.LevelSnapshot), onLimit func()) (speech.CaptureSession, error) {
	<-m.ready
	return m.standInMic.Start(ctx, id, onLevel, onLimit)
}

// The words of another try wait to be read, though the first was to be sent.
func TestVoiceRetryDoesNotSend(t *testing.T) {
	s, _, _, _, srv := voiceShell(t, "后来的")
	srv.set(true)
	var sent []string
	input := "先打的"
	card := ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		pal := useTheme(c, s.settings.Appearance)
		pal.voice = s
		s.voiceFrame(c, true)
		composerCard(c, pal, composerSpec{input: &input, draft: "bot:x", lines: 1, send: func(text string) { sent = append(sent, text) }})
	}, 800, 300)
	card.Frame()
	card.Click("语音输入")
	until(t, card, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	card.Key(0, ui.KeyEnter)
	until(t, card, s, func() bool { return voicePhase(s) == speech.PhaseError })
	card.Frame()
	card.Key(0, ui.KeyEnter)
	if !slices.Equal(sent, []string{"先打的"}) {
		t.Fatalf("sent %q after the failure", sent)
	}
	srv.set(false)
	card.Frame()
	if err := card.Click("重试"); err != nil {
		t.Fatal(err)
	}
	until(t, card, s, func() bool { return input != "" })
	card.Frame()
	card.Frame()
	if input != "后来的" || len(sent) != 1 {
		t.Fatalf("the box holds %q, sent %q", input, sent)
	}
}

// Words that were to be sent, whose box went off the page as they landed,
// are not sent when it is back.
func TestVoiceSendLapses(t *testing.T) {
	s, tt, v, _, _ := voiceShell(t, "")
	s.mu.Lock()
	draft := "new:" + v.ws.ID
	s.voice.sendNext = draft
	s.landSpeech(speech.DictationRequest{Target: draft}, speech.TranscribeResult{Text: "没看过"})
	armed := s.voice.sendNow
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	s.page = pageWS + v.ws.ID
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if armed != draft || v.draft != "没看过" {
		t.Fatalf("to send %q, the box holds %q", armed, v.draft)
	}
}

// Quitting ends the recognition under way.
func TestVoiceEndsOnQuit(t *testing.T) {
	s, tt, _, mic, _ := voiceShell(t, "")
	tt.Click("语音输入")
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	s.HangUpTerminals()
	if mic.isOpen() || voicePhase(s) != speech.PhaseIdle {
		t.Fatalf("microphone open %v, phase %v", mic.isOpen(), voicePhase(s))
	}
	if s.dictation().Start(speech.DictationRequest{Target: "bot:x"}, false) {
		t.Fatal("a dictation began while quitting")
	}
}

// Escape is the dictation's before it is anything else's: it neither stops
// the turn of another box nor leaves the settings.
func TestVoiceEscapeComesFirst(t *testing.T) {
	s, tt, _, _, _ := voiceShell(t, "不要了")
	record := func() {
		t.Helper()
		s.mu.Lock()
		s.startVoice("bot:other", false)
		s.mu.Unlock()
		until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	}
	stopped, input := 0, ""
	card := ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		pal := useTheme(c, s.settings.Appearance)
		pal.voice = s
		focusInput = &input
		composerCard(c, pal, composerSpec{input: &input, draft: "bot:x", lines: 1, send: func(string) {}, stop: func() { stopped++ }})
	}, 800, 300)
	record()
	card.Frame()
	card.Key(0, ui.KeyEscape)
	if voicePhase(s) != speech.PhaseIdle || stopped != 0 {
		t.Fatalf("phase %v, the turn stopped %d times", voicePhase(s), stopped)
	}
	card.Frame()
	card.Key(0, ui.KeyEscape)
	if stopped != 1 {
		t.Fatalf("with nothing dictated the turn stopped %d times", stopped)
	}

	record()
	s.mu.Lock()
	s.page = PageSettings
	s.mu.Unlock()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if voicePhase(s) != speech.PhaseIdle || s.page != PageSettings {
		t.Fatalf("phase %v, page %q", voicePhase(s), s.page)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.page == PageSettings {
		t.Fatal("Escape does not leave the settings")
	}
}

// The words go to the box they were spoken into, also when the window went
// to another page; there the dictation stays in sight.
func TestVoiceAfterLeavingThePage(t *testing.T) {
	s, tt, v, _, _ := voiceShell(t, "换页之后")
	tt.Click("语音输入")
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("完成"); err != nil {
		t.Fatal("the dictation is out of sight: ", err)
	}
	until(t, tt, s, func() bool { return v.draft == "换页之后" })

	// A box that is gone for good: the words are on the clipboard.
	s.mu.Lock()
	s.landSpeech(speech.DictationRequest{Target: "task:gone"}, speech.TranscribeResult{Text: "别丢了"})
	s.mu.Unlock()
	tt.Frame()
	if tt.Clipboard() != "别丢了" {
		t.Fatalf("clipboard %q", tt.Clipboard())
	}
}

// A conversation that went with its plugin, or a row that left the board, has
// no box to show the words in, however lately it was drawn.
func TestVoiceBoxGone(t *testing.T) {
	s, tt, v, _, _ := voiceShell(t, "")
	s.mu.Lock()
	tk := &taskView{meta: tasks.Task{ID: "one", Runtime: "claude", Title: "一件事", UpdatedAt: time.Now()}, session: events.NewSession("one")}
	v.tasks["one"] = tk
	s.index[v.ws.ID] = append(s.index[v.ws.ID], tk.meta)
	row := "t:" + v.ws.ID + "/one"
	s.mu.Unlock()
	land := func(draft, text string, gone bool) {
		t.Helper()
		s.mu.Lock()
		var input *string
		switch draft {
		case "plugin:p":
			input = &s.chat("p").input
		default:
			input = s.previewDraft(row)
		}
		s.voice.boxes[draft] = &voiceBox{input: input, frame: s.voice.frame, place: -1}
		if gone {
			delete(s.chats, "p")
			delete(v.tasks, "one")
		}
		*input = ""
		s.landSpeech(speech.DictationRequest{Target: draft}, speech.TranscribeResult{Text: text})
		s.mu.Unlock()
		tt.Frame()
		if got := tt.Clipboard() == text; got != gone || !gone && *input != text {
			t.Errorf("%s, gone %v: the box holds %q, the clipboard %q", draft, gone, *input, tt.Clipboard())
		}
	}
	land("plugin:p", "甲", false)
	land("preview:"+row, "乙", false)
	land("plugin:p", "丙", true)
	s.mu.Lock()
	v.tasks["one"] = tk
	s.mu.Unlock()
	land("preview:"+row, "丁", true)
}

// Turning voice input on, agreeing to a service, and changing its address:
// nothing is sent before the consent, and the old key not after the change.
func TestVoiceSettingsService(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 2400)
	mic, first, second := &standInMic{}, newSpeechStandIn(t, "甲"), newSpeechStandIn(t, "乙")
	s.App.SetSpeechRecorder(mic)
	s.mu.Lock()
	s.openVoiceSettings()
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("识别方式") {
		t.Fatal("voice input is on before anyone turned it on")
	}
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	voice := func() speech.Settings { v, _ := s.App.Voice(); return v }
	s.mu.Lock()
	s.saveVoice(func(v *speech.Settings) { v.Enabled, v.Engine = true, speech.EngineOpenAI })
	s.mu.Unlock()
	until(t, tt, s, func() bool { return voice().Enabled && s.voice.form.seeded })
	fill := func(base, key string) {
		s.mu.Lock()
		s.voice.form.base, s.voice.form.key = base, key
		s.mu.Unlock()
		tt.Frame()
	}
	// agree saves the service shown, and answers what it asks first.
	agree := func(host string) {
		t.Helper()
		click("同意并保存")
		if !tt.HasText("会发送到 " + host) {
			t.Error("the question does not say where recordings go")
		}
	}
	fill(first.URL+"/v1", "sk-mine")
	agree(hostOf(first.URL))
	if len(first.sent()) != 0 || voice().CloudConsented() {
		t.Fatal("the service was used before the user agreed")
	}
	click("同意")
	until(t, tt, s, func() bool { return voice().CloudConsented() && s.voice.form.keySet })
	fill(second.URL+"/v1", "")
	if voice().Cloud.BaseURL != first.URL+"/v1" || len(second.sent()) != 0 {
		t.Fatal("an edit alone changed the service")
	}
	agree(hostOf(second.URL))
	if voice().Cloud.BaseURL != first.URL+"/v1" || len(second.sent()) != 0 {
		t.Fatal("another service was used before the user agreed")
	}
	click("同意")
	until(t, tt, s, func() bool { return voice().Cloud.BaseURL == second.URL+"/v1" })
	for _, got := range second.sent() {
		if strings.Contains(got, "sk-mine") {
			t.Fatalf("the second service was sent the first's key: %q", got)
		}
	}
	click("撤回同意并删除密钥")
	if !voice().CloudConsented() {
		t.Fatal("the consent was withdrawn without asking")
	}
	click("撤回并删除")
	until(t, tt, s, func() bool { return voice().Cloud.ConsentedEndpoint == "" && !s.voice.form.saving })
	if mic.count() != 0 {
		t.Error("the settings opened the microphone")
	}
}

// A model is downloaded only after its size was shown and agreed to.
func TestVoiceSettingsModel(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 2400)
	s.App.SetSpeechRecorder(&standInMic{})
	body := bytes.Repeat([]byte("model"), 400_000)
	var gets int
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gets++
		mu.Unlock()
		http.ServeContent(w, r, "m.bin", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()
	sum := sha256.Sum256(body)
	d := speech.NewDownloader(t.TempDir(), srv.Client())
	d.Catalog = []speech.ModelSpec{{ID: "tiny", Name: "小模型", Filename: "m.bin", URL: srv.URL + "/m.bin", SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}}
	s.App.SetSpeechDownloader(d)
	s.mu.Lock()
	s.openVoiceSettings()
	s.saveVoice(func(v *speech.Settings) { v.Enabled = true })
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.voice.form.models) == 1 })
	if err := tt.Click("下载 小模型"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("下载 2 MB") {
		t.Fatalf("no size in the question: %q", tt.Texts())
	}
	mu.Lock()
	asked := gets
	mu.Unlock()
	if asked != 0 {
		t.Fatal("downloaded before the user agreed")
	}
	if err := tt.Click("下载 2 MB"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.voice.cfg.Model == "tiny" && s.voice.form.models[0].Status == speech.ModelReady })
	if !tt.HasText("使用中") {
		t.Error("the model is not shown in use")
	}
	path := s.voice.form.models[0].Path
	tt.Click("删除 小模型")
	tt.Frame()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("deleted without asking")
	}
	tt.Click("确认删除 小模型")
	until(t, tt, s, func() bool { return s.voice.form.models[0].Status == speech.ModelNotDownloaded })
}

// The words are polished only by the service the user agreed to.
func TestVoiceSettingsPolish(t *testing.T) {
	s, tt, v, _, srv := voiceShell(t, "原话")
	tt.SetSize(1280, 2400)
	if _, err := s.App.Creds.AddCustom("我的模型", srv.URL+"/v1", "openai-completions", "sk-model", "m"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.openVoiceSettings()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.voice.form.polish) == 1 })
	s.mu.Lock()
	s.voice.form.polishPick = s.voice.form.polish[0].CredentialID
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("同意并开启润色"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("不会发送：录音") {
		t.Error("the question does not say what is sent")
	}
	if got, _ := s.App.Voice(); got.AICleanup.Enabled {
		t.Fatal("polishing went on before the user agreed")
	}
	if err := tt.Click("同意"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { got, _ := s.App.Voice(); return got.AICleanup.ConsentedService != "" })
	tt.SetSize(1100, 760)
	s.mu.Lock()
	s.page = pageWS + v.ws.ID
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	tt.Click("语音输入")
	until(t, tt, s, func() bool { return voicePhase(s) == speech.PhaseListening })
	tt.Click("完成")
	until(t, tt, s, func() bool { return v.draft == "润色过的话" })
}

// The foot holds one row with the microphone in it, however narrow.
func TestVoiceComposerFits(t *testing.T) {
	_, tt, _, _, _ := voiceShell(t, "")
	for _, w := range []int{1280, 900, 720, 560} {
		tt.SetSize(w, 760)
		tt.Frame()
		tt.Frame()
		mic, ok1 := tt.Find("语音输入")
		send, ok2 := tt.Find("发送")
		plus, ok3 := tt.Find("加到这条消息")
		if !ok1 || !ok2 || !ok3 {
			t.Fatalf("at %d: microphone %v, send %v, ＋ %v", w, ok1, ok2, ok3)
		}
		if mic.X+mic.W > send.X || plus.X+plus.W > mic.X || send.X+send.W > float32(w) {
			t.Errorf("at %d the foot overlaps: ＋ %v, microphone %v, send %v", w, plus, mic, send)
		}
	}
}
