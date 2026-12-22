package shell

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// timelineShot saves the conversation light and dark at 1280 wide, into
// $ALCOVE_SCREENS, for the look; nothing without it.
func timelineShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		return
	}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		tt.Advance(time.Second)
		tt.Frame()
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("timeline-%s-%s.png", name, mode)))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	tt.SetDark(false)
	tt.Frame()
}

// timelineShell opens a task's conversation for a scripted turn.
func timelineShell(t *testing.T, sid string) (*Shell, *ui.Tester, *ev) {
	t.Helper()
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	tt.SetScale(2)
	v := openWorkspace(s, "rt1")
	r := &ev{sid: sid}
	r.status(s, "running")
	r.user(s, "把这两个文件同步一下，然后修掉测试")
	s.mu.Lock()
	s.page, v.current = pageWS+v.ws.ID, sid
	s.mu.Unlock()
	return s, tt, r
}

// timelineY is where the text stands on the page, for checking that the
// words and the work under them are in the order they happened.
func timelineY(t *testing.T, tt *ui.Tester, text string) float32 {
	t.Helper()
	rect, ok := tt.Find(text)
	if !ok {
		t.Fatalf("%q is not on screen; texts: %v", text, tt.Texts())
	}
	return rect.Y
}

// TestTurnTimeline: a turn draws its words and the work after them in the
// order it happened: each stretch of steps under the words it followed, in
// one line that opens; the group at work open on its last few steps; and
// the turn's footer opening them all.
func TestTurnTimeline(t *testing.T) {
	s, tt, r := timelineShell(t, "chat-timeline")

	// Words, three reads, words, two commands (one failed), words, five
	// commands still at work.
	r.say(s, 1, 1, "先看看这两个文件怎么同步的。")
	for _, f := range []string{"a.go", "b.go", "c.go"} {
		r.tool(s, "read-"+f, "read", fmt.Sprintf(`{"path":%q}`, "/src/"+f), "done", true)
	}
	r.say(s, 1, 2, "两处泄漏都在无头窗口里。")
	r.tool(s, "cmd-1", "bash", `{"command":"go test ./internal/shell/"}`, "ok", true)
	r.emit(s, "tool/call", map[string]string{"callId": "cmd-2", "name": "bash", "arguments": `{"command":"go vet ./internal/app/"}`})
	r.emit(s, "tool/result", map[string]any{"message": map[string]any{"toolCallId": "cmd-2", "isError": true,
		"content": []map[string]string{{"type": "text", "text": "vet: no such package"}}}})
	r.say(s, 1, 3, "现在修第 1 个问题：给每个盒子自己的编辑器。")
	for i := 1; i <= 5; i++ {
		r.tool(s, fmt.Sprintf("fix-%d", i), "bash", fmt.Sprintf(`{"command":"echo step-%d"}`, i), "ok", i < 5)
	}
	tt.Frame()

	// The words and the groups under them, top to bottom, as they happened.
	first := timelineY(t, tt, "先看看这两个文件怎么同步的。")
	reads := timelineY(t, tt, "读了 3 个文件")
	second := timelineY(t, tt, "两处泄漏都在无头窗口里。")
	runs := timelineY(t, tt, "运行了 2 条命令")
	third := timelineY(t, tt, "现在修第 1 个问题：给每个盒子自己的编辑器。")
	if !(first < reads && reads < second && second < runs && runs < third) {
		t.Fatalf("the turn is not in the order it happened: %v, %v, %v, %v, %v; texts: %v",
			first, reads, second, runs, third, tt.Texts())
	}
	// The failed call is marked on its group's line and stays folded.
	if !strings.Contains(fmt.Sprint(tt.Texts()), "1 条失败") || strings.Contains(fmt.Sprint(tt.Texts()), "这条命令失败了") {
		t.Fatalf("the failed call is not marked folded in its group; texts: %v", tt.Texts())
	}

	// The group at work is open on its last three steps: the two before
	// them wait behind it.
	for _, want := range []string{"运行 echo step-3", "运行 echo step-4", "运行 echo step-5"} {
		if !hasExact(tt, want) {
			t.Fatalf("the group at work does not show %q; texts: %v", want, tt.Texts())
		}
	}
	for _, gone := range []string{"运行 echo step-1", "运行 echo step-2"} {
		if hasExact(tt, gone) {
			t.Fatalf("the group at work shows more than its last three steps (%q); texts: %v", gone, tt.Texts())
		}
	}
	if !hasExact(tt, "最近 3 条 · 展开全部 5 条") || strings.Contains(fmt.Sprint(tt.Texts()), "本段已运行") {
		t.Fatalf("the group at work does not offer the rest of its steps: %v", tt.Texts())
	}
	timelineShot(t, tt, "turn")

	// A click opens every step of the group at work, a click goes back to
	// its last three.
	if err := tt.Click("最近 3 条 · 展开全部 5 条"); err != nil {
		t.Fatalf("click the group at work: %v", err)
	}
	tt.Frame()
	if !hasExact(tt, "运行 echo step-1") {
		t.Fatalf("the group at work did not open all its steps; texts: %v", tt.Texts())
	}
	if err := tt.Click("只看最近 3 条"); err != nil {
		t.Fatalf("click the group at work again: %v", err)
	}
	tt.Frame()
	if hasExact(tt, "运行 echo step-1") || !hasExact(tt, "运行 echo step-5") {
		t.Fatalf("the group at work did not go back to its last steps; texts: %v", tt.Texts())
	}

	// The turn ends: the group at work folds and the footer counts the turn.
	for i := 1; i <= 5; i++ {
		r.emit(s, "tool/result", map[string]any{"message": map[string]any{"toolCallId": fmt.Sprintf("fix-%d", i),
			"content": []map[string]string{{"type": "text", "text": "done"}}}})
	}
	r.status(s, "idle")
	tt.Frame()
	foot := ""
	for _, x := range tt.Texts() {
		if strings.Contains(x, "共 10 步") {
			foot = x
		}
	}
	if foot == "" {
		t.Fatalf("the finished turn has no footer; texts: %v", tt.Texts())
	}
	if !strings.Contains(foot, "共 10 步") {
		t.Fatalf("the footer does not count the turn's steps: %q", foot)
	}
	if hasExact(tt, "运行 echo step-1") {
		t.Fatalf("the finished turn shows its last group open; texts: %v", tt.Texts())
	}
	// A turn with a failure it never got past keeps its work open under
	// its line; the group that was at work, folded now, opens on a click.
	clickLine(t, tt, "运行了 5 条命令")
	tt.Frame()
	if !hasExact(tt, "运行 echo step-1") {
		t.Fatalf("the folded group does not open; texts: %v", tt.Texts())
	}
	timelineShot(t, tt, "turn-done")
	// The turn's line folds its work away, as it goes.
	if err := tt.Click(foot); err != nil {
		t.Fatalf("click the footer: %v", err)
	}
	tt.Advance(foldTime)
	tt.Frame()
	if hasExact(tt, "运行 echo step-1") || tt.HasText("两处泄漏都在无头窗口里。") {
		t.Fatalf("the turn's line did not fold its work; texts: %v", tt.Texts())
	}
}

// TestTurnTimelineLong: a turn of 300 steps keeps its first blocks behind
// one line, so the conversation stays quick to draw and one glance long.
func TestTurnTimelineLong(t *testing.T) {
	s, tt, r := timelineShell(t, "chat-timeline-long")
	r.say(s, 1, 1, "旁白 0")
	for i := 0; i < 30; i++ {
		r.say(s, 1, i+2, fmt.Sprintf("旁白 %d", i+1))
		for j := 0; j < 10; j++ {
			r.tool(s, fmt.Sprintf("long-%d-%d", i, j), "bash", fmt.Sprintf(`{"command":"echo long-%d-%d"}`, i, j), "ok", true)
		}
	}
	r.status(s, "idle")
	tt.Frame()
	// The turn completed: it stays open under its line until the next turn
	// starts, its first blocks behind a fold of their own.
	if !tt.HasText("共 300 步") {
		t.Fatalf("the finished turn has no line; texts: %v", tt.Texts())
	}
	old := ""
	for _, x := range tt.Texts() {
		if strings.Contains(x, "前面还有") {
			old = x
		}
	}
	if old == "" {
		t.Fatalf("a 300 step turn has no fold over its first blocks; texts: %v", tt.Texts())
	}
	if !strings.Contains(old, "段") {
		t.Fatalf("the fold does not say how much it holds: %q", old)
	}
	if hasExact(tt, "旁白 0") {
		t.Fatalf("the fold leaves its first blocks on screen; texts: %v", tt.Texts())
	}
	timelineShot(t, tt, "long-turn")
}
