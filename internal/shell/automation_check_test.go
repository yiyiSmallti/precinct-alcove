package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestAutomationCheckWords(t *testing.T) {
	for check, want := range map[app.AutoCheck]string{
		{}:                                    "",
		{Every: 15 * time.Second}:             "约每 15 秒查一次",
		{Every: time.Minute}:                  "约每 1 分钟查一次",
		{Every: 4 * time.Minute}:              "约每 4 分钟查一次",
		{Every: time.Minute, Live: true}:      "实时接收，另外约每 1 分钟核对一次",
		{Every: 90 * time.Second, Live: true}: "实时接收，另外约每 90 秒核对一次",
	} {
		if got := autoCheckWords(check); got != want {
			t.Errorf("%+v: %q", check, got)
		}
	}
	if hint := autoCheckHint(); !strings.Contains(hint, "15 秒") || !strings.Contains(hint, "30 秒") {
		t.Errorf("hint %q", hint)
	}
}

// A template's event automation is offered off, and asked for only once
// turned on; an imported bot is never given one.
func TestTemplateEventAutomation(t *testing.T) {
	var tp bots.Template
	for _, x := range bots.Templates {
		if x.Name == "部署观察" {
			tp = x
		}
	}
	d := &botDialog{template: tp}
	if _, ok := templateAutomation(d); ok {
		t.Fatal("asked for while off")
	}
	d.event = botEventDraft{on: true, place: "o/r", token: " ignored "}
	in, ok := templateAutomation(d)
	if !ok || in.Options.Event != "github.pr_merged" || in.Options.Place != "o/r" || in.Options.Realtime || in.Prompt == "" {
		t.Fatalf("%+v", in)
	}
	if err := app.CheckEventInput(in); err != nil {
		t.Error(err)
	}
	d.draft.Imported = true
	if _, ok := templateAutomation(d); ok {
		t.Error("imported bot given an automation")
	}
	f := eventForm(in, "出错了")
	if f.mode != "event" || f.opts.Event != "github.pr_merged" || f.err != "出错了" {
		t.Errorf("form %+v", f)
	}
}
