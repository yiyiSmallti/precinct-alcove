package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestPredictSuffix: what the box goes on with from a conversation's own
// words, the newest message that goes on winning.
func TestPredictSuffix(t *testing.T) {
	history := []string{"看下 data/ 的报表", "看下 data/ 的报表和 summary", "发周报"}
	for _, c := range []struct {
		text string
		want string
	}{
		{"看下", " data/ 的报表和 summary"},
		{"看下 data/", " 的报表和 summary"},
		{"发", "周报"},
		{"发周报", ""},   // said whole: nothing goes on
		{"清单", ""},    // nothing starts with it
		{"", ""},      // an empty box predicts nothing
		{"   ", ""},   // space alone predicts nothing
		{"周报的进度", ""}, // past what was said
	} {
		if got := predictSuffix(history, c.text); got != c.want {
			t.Fatalf("predictSuffix(%q) = %q, want %q", c.text, got, c.want)
		}
	}
	// What goes on being space alone is not a continuation.
	if got := predictSuffix([]string{"hi   "}, "hi"); got != "" {
		t.Fatalf("a space-only suffix came: %q", got)
	}
	// Line breaks go with the words.
	if got := predictSuffix([]string{"清单:\n- 一\n- 二"}, "清单:"); got != "\n- 一\n- 二" {
		t.Fatalf("the lines did not come: %q", got)
	}
}

// predictTask opens a task whose conversation holds one message of the
// user's own, and puts the words in the box.
func predictTask(t *testing.T, s *Shell, tt *ui.Tester, said, typed string) *wsView {
	t.Helper()
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-p"}
	r.user(s, said)
	tt.Frame()
	s.mu.Lock()
	for _, tk := range v.tasks {
		tk.meta.Runtime = alrt.KindIndex
	}
	s.openTask(v, "chat-p")
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type(typed)
	tt.Frame()
	return v
}

// TestPredictFillsOnTab: the line above the words shows what the
// conversation's own words go on with, and Tab puts it in.
func TestPredictFillsOnTab(t *testing.T) {
	s, tt := newShell(t)
	v := predictTask(t, s, tt, "报一下进度和风险", "报一下")
	if !tt.HasText("进度和风险") || !tt.HasText("Tab 填入 · Esc 关闭") {
		t.Fatalf("the prediction did not show; texts: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	s.mu.Lock()
	got := v.tasks["chat-p"].input
	s.mu.Unlock()
	if got != "报一下进度和风险" {
		t.Fatalf("Tab did not fill: %q", got)
	}
	// The words said whole: no line of them again.
	if tt.HasText("Tab 填入 · Esc 关闭") {
		t.Fatal("a prediction still shows for words said whole")
	}
}

// TestPredictEscHidesUntilWordsChange: Esc takes the line back and Tab then
// does nothing; more words bring it back.
func TestPredictEscHidesUntilWordsChange(t *testing.T) {
	s, tt := newShell(t)
	v := predictTask(t, s, tt, "报一下进度和风险", "报一下")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("Tab 填入 · Esc 关闭") {
		t.Fatal("Esc did not take the line back")
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	s.mu.Lock()
	got := v.tasks["chat-p"].input
	s.mu.Unlock()
	if got != "报一下" {
		t.Fatalf("Tab filled a closed prediction: %q", got)
	}
	tt.Type("进")
	tt.Frame()
	if !tt.HasText("度和风险") {
		t.Fatal("more words did not bring the line back")
	}
}

// TestPredictYieldsToSlash: while a command is being typed, no prediction
// shows, even when the conversation's own words could go on with it.
func TestPredictYieldsToSlash(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-s"}
	r.user(s, "/compact 把上下文收一收")
	tt.Frame()
	s.mu.Lock()
	for _, tk := range v.tasks {
		tk.meta.Runtime = alrt.KindIndex
	}
	s.openTask(v, "chat-s")
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("/")
	tt.Frame()
	if tt.HasText("Tab 填入 · Esc 关闭") {
		t.Fatal("a prediction shows while a command is being typed")
	}
}

// TestPredictFillsWithoutWaitingForAFrame: words typed after the line was
// drawn, with no frame between, still fill on Tab — history is asked again
// for words that ran ahead of the frame.
func TestPredictFillsWithoutWaitingForAFrame(t *testing.T) {
	s, tt := newShell(t)
	v := predictTask(t, s, tt, "报一下进度和风险", "报")
	tt.Type("一下")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	s.mu.Lock()
	got := v.tasks["chat-p"].input
	s.mu.Unlock()
	if got != "报一下进度和风险" {
		t.Fatalf("Tab did not fill words typed after the frame: %q", got)
	}
}

// TestPredictEscReleasesOnOtherWords: other words showing clear the closing,
// so words closed once show their line again, the 「/」 menu's way.
func TestPredictEscReleasesOnOtherWords(t *testing.T) {
	s, tt := newShell(t)
	predictTask(t, s, tt, "报一下进度和风险", "报一下")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("Tab 填入 · Esc 关闭") {
		t.Fatal("Esc did not take the line back")
	}
	tt.Type("进")
	tt.Frame()
	if !tt.HasText("Tab 填入 · Esc 关闭") {
		t.Fatal("other words did not show the line again")
	}
	// Back to the words closed on: the line shows again.
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if !tt.HasText("度和风险") {
		t.Fatal("coming back to the closed words did not show the line again")
	}
}

// TestUserWordsStripsAttachments: a message's files stay out of the words
// the box predicts from.
func TestUserWordsStripsAttachments(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: "chat-w"}
	r.user(s, "看下这个\n\n"+attachHead+"\n- /tmp/报告.pdf")
	tt.Frame()
	s.mu.Lock()
	got := userWords(v.tasks["chat-w"])
	s.mu.Unlock()
	if len(got) != 1 || got[0] != "看下这个" {
		t.Fatalf("the files came with the words: %q", got)
	}
}

// TestPredictFillsMultiLine: what Tab puts in carries the said message's
// line breaks with it, whole.
func TestPredictFillsMultiLine(t *testing.T) {
	s, tt := newShell(t)
	said := "看下这几项：\n- 进度\n- 风险"
	v := predictTask(t, s, tt, said, "看下这几项：")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	s.mu.Lock()
	got := v.tasks["chat-p"].input
	s.mu.Unlock()
	if got != said {
		t.Fatalf("Tab did not fill the lines whole: %q", got)
	}
}
