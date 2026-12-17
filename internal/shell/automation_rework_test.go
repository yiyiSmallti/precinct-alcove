package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestAutomationFormHintsFileAndLinearLoops(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.contacts) > 0 })
	s.mu.Lock()
	f := &autoForm{autoEditor: newAutoEditor(), bot: bots.IndexID, prompt: "看一眼", at: "09:00", day: 1}
	f.mode, f.opts.Event, f.opts.Place, f.advanced = "event", "file", "*.go", true
	s.autos.editing = f
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("任务运行期间不会再次启动；运行结束时产生的新改动会并入基线，不会再次触发。") {
		t.Fatalf("file hint missing; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	f.opts.Event, f.opts.Place = "linear.issue_moved", "OPS"
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("Linear 里你自己账号做的改动不会触发，避免任务修改问题后再次启动自己。") {
		t.Fatalf("linear hint missing; texts: %v", tt.Texts())
	}
}
