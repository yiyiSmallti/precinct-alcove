package shell

import (
	"strings"
	"testing"
)

func TestOpenUIResponses(t *testing.T) {
	raw := "root = Card([head])\nhead = CardHeader(\"月报\")"
	if got := openUIMessage(raw, true); got != "~~~openui\n"+raw {
		t.Fatal(got)
	}
	if got := openUIMessage(raw, false); got != "~~~openui\n"+raw+"\n~~~" {
		t.Fatal(got)
	}
	for _, plain := range []string{"root = 1", "rooted = Card([])", "代码示例\n" + raw, "~~~openui\n" + raw + "\n~~~"} {
		if got := openUIMessage(plain, false); got != plain {
			t.Fatal(got)
		}
	}
}

func TestOpenUIEvents(t *testing.T) {
	draft := "保留草稿"
	b := openUIBlock{draft: func() *string { return &draft }}
	defer delete(composerGen, &draft)
	prev := refocusInput
	defer func() { refocusInput = prev }()
	for _, input := range []openUIInput{{Streaming: true, Writable: true}, {Writable: false}} {
		b.input = input
		b.accept(openUIEvent{Draft: "unexpected"})
		if draft != "保留草稿" {
			t.Fatal(draft)
		}
	}
	b.input = openUIInput{Writable: true}
	b.accept(openUIEvent{Height: 90000, State: "{}", Draft: "分析第四周"})
	if b.height != 16384 || string(b.state) != "{}" || draft != "保留草稿\n\n分析第四周" {
		t.Fatal(b.height, string(b.state), draft)
	}
	b.accept(openUIEvent{State: "{", Draft: strings.Repeat("a", 65537)})
	if string(b.state) != "{}" || len(draft) > 100 {
		t.Fatal("invalid event")
	}
	for _, link := range []string{"file:///tmp/example", "javascript:void(0)", "https://a@b.com", "http://example.com"} {
		b.accept(openUIEvent{Link: link})
		if b.link != "" {
			t.Fatal(b.link)
		}
	}
	b.accept(openUIEvent{Link: "https://example.com/report"})
	if b.link != "https://example.com/report" {
		t.Fatal(b.link)
	}
}

func TestOpenUIMenuDraft(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	v.draft = "指标看板"
	tt.Frame()
	boardClick(t, tt, "加到这条消息")
	item, ok := tt.Find("可视化回复")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.Move(item.X+10, item.Y+6)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("OpenUI 交互界面") {
		boardClick(t, tt, "可视化回复")
	}
	boardClick(t, tt, "OpenUI 交互界面")
	if !strings.HasPrefix(v.draft, "指标看板\n\n") || !strings.Contains(v.draft, "root = Card") || len(v.tasks) != 0 {
		t.Fatal(v.draft)
	}
}
