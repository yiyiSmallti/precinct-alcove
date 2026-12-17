package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// What the form saves for an event is what it shows when opened again.
func TestAutomationEventFormRoundTrip(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.contacts) > 0 })

	form := func(event string) *autoForm {
		f := &autoForm{autoEditor: newAutoEditor(), bot: bots.IndexID, prompt: "看一眼"}
		f.mode, f.opts.Event, f.opts.Place, f.grace = "event", event, "a/b", "45"
		return f
	}
	f := form("github.pr_opened")
	f.opts.IncludeSelf = true
	in, err := s.automationInput(f)
	if err != nil {
		t.Fatal(err)
	}
	at, err := s.App.SaveAutomation(in)
	if err != nil {
		t.Fatal(err)
	}
	back := &autoForm{autoEditor: newAutoEditor()}
	back.loadAutoEditor(at)
	if back.mode != "event" || back.grace != "45" || !back.opts.IncludeSelf {
		t.Fatalf("%+v", back.autoEditor)
	}
	// Own events are a choice for new PRs only.
	f = form("github.comment")
	f.opts.IncludeSelf = true
	if in, err = s.automationInput(f); err != nil || in.Options.IncludeSelf || in.Options.GraceMinutes != 45 {
		t.Fatal(in.Options, err)
	}
	f.grace = "0"
	if _, err = s.automationInput(f); err == nil {
		t.Fatal("saved without a grace")
	}

	s.mu.Lock()
	f = form("linear.mentioned")
	f.opts.Place, f.advanced = "OPS", true
	s.autos.editing = f
	s.mu.Unlock()
	tt.Frame()
	for _, want := range []string{"Linear 提及我", "错过宽限"} {
		if !tt.HasText(want) {
			t.Errorf("%q is not on the form; texts: %v", want, tt.Texts())
		}
	}
	s.mu.Lock()
	f.opts.Event = "webhook"
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("错过宽限") {
		t.Error("a webhook asks for a grace it does not have")
	}
}

// A precheck is confirmed for the folder on the form.
func TestAutomationFormNamesPrecheckFolder(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	w, err := s.App.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspaces = append(s.workspaces, *w)
	f := &autoForm{autoEditor: newAutoEditor(), bot: bots.IndexID, prompt: "看一眼", ws: w.ID, at: "09:00", day: 1}
	var in app.AutomationInput
	if in, err = s.automationInput(f); err != nil || in.Folder != "" {
		t.Fatal(in.Folder, err)
	}
	f.opts.Precheck = "true"
	if in, err = s.automationInput(f); err != nil || in.Folder != w.Dir {
		t.Fatal(in.Folder, err)
	}
}
