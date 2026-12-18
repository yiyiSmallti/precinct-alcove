package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/layers"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// asked takes the question the window shows, if any.
func asked(s *Shell) *askBox {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.ask
	s.ask = nil
	return q
}

// only draws one part of the window alone.
func only(s *Shell, part func(c *ui.Context, pal *palette)) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		pal := useTheme(c, s.settings.Appearance)
		ui.Column(c).Width(420).Children(func() { part(c, pal) })
	}, 640, 480)
}

// 恢复默认 asks when the user's own words would go, and not for the built-in
// text saved as theirs.
func TestDefaultSoulAsks(t *testing.T) {
	s, tt := newShell(t)
	run := func(raw string, dirty bool) {
		s.mu.Lock()
		s.askDefaultSoul(raw, dirty)
		s.mu.Unlock()
	}
	run("我自己写的", false)
	if asked(s) == nil {
		t.Fatal("dropped the user's words without asking")
	}
	run(personal.DefaultSoul(), true)
	if asked(s) == nil {
		t.Fatal("dropped the draft without asking")
	}
	run(personal.DefaultSoul(), false)
	if asked(s) != nil {
		t.Fatal("asked with nothing to lose")
	}
	until(t, tt, s, func() bool { return !s.prefs.soulSaving })
}

// 放弃修改 over a file on another device asks, and leaves a file opened
// meanwhile alone.
func TestRemoteDiscardAsks(t *testing.T) {
	s, _ := newShell(t)
	d := &remoteDoc{path: "a.txt", buf: editor.NewBuffer("mine")}
	rv := &remoteView{doc: d}
	s.mu.Lock()
	s.askRemoteDiscard(rv, d)
	s.mu.Unlock()
	q := asked(s)
	if q == nil || d.loading {
		t.Fatal("dropped the edits without asking")
	}
	rv.doc = &remoteDoc{path: "b.txt"}
	s.mu.Lock()
	q.run()
	s.mu.Unlock()
	if d.loading {
		t.Fatal("reloaded a file that is no longer open")
	}
}

// 放弃修改 on a pull request leaves at once when nothing was changed.
func TestPREditDiscardAsks(t *testing.T) {
	pr := &forge.PR{URL: "u", State: "closed", Title: "旧标题", Body: "说明", Base: "main"}
	for _, changed := range []bool{false, true} {
		s, _ := newShell(t)
		tk := &taskView{}
		tk.pr.pr, tk.pr.desk = pr, &prWorkbench{}
		d := tk.pr.desk
		d.startEdit(pr)
		if changed {
			d.editTitle = "新标题"
		}
		tt := only(s, func(c *ui.Context, pal *palette) {
			if d.edited != nil {
				s.prEdit(c, pal, nil, tk, true)
			}
		})
		click(t, tt, "放弃修改")
		if q := asked(s); (q != nil) != changed || (d.edited == nil) == changed {
			t.Fatalf("changed %v: asked %v, editing %v", changed, q != nil, d.edited != nil)
		}
	}
}

// Cancelling a plugin's task takes a second press.
func TestPanelCancelAsks(t *testing.T) {
	s, _ := newShell(t)
	task := &app.PanelTask{Plugin: "@p/x", PanelTask: sidecar.PanelTask{ID: "t", Title: "迁移接口"}}
	tt := only(s, func(c *ui.Context, pal *palette) { s.panelEditControls(c, pal, task) })
	click(t, tt, "取消")
	if !s.danger.waiting("panel-cancel:@p/x/t") || !tt.HasText("确认取消") {
		t.Fatalf("did not ask; texts: %v", tt.Texts())
	}
	click(t, tt, "返回")
	if s.danger.waiting("panel-cancel:@p/x/t") {
		t.Fatal("still asking")
	}
}

// 撤销这一轮 asks before it puts the files back, and leaves a turn started
// meanwhile alone.
func TestLayerUndoAsks(t *testing.T) {
	s, _ := newShell(t)
	tk := &taskView{meta: tasks.Task{ID: "t"}, session: &events.Session{}}
	l := &layers.Session{Turns: []layers.Turn{{Base: "a", End: "b"}}}
	tt := only(s, func(c *ui.Context, pal *palette) { s.layerTurnLine(c, nil, tk, l) })
	click(t, tt, "撤销这一轮")
	q := asked(s)
	if q == nil || tk.undoing {
		t.Fatal("undid the turn without asking")
	}
	tk.starting = true
	q.run()
	if tk.undoing {
		t.Fatal("undid under a running turn")
	}
}

// Icon buttons are drawn small and stand 24 high and wide for the pointer.
func TestSmallIconButtonReach(t *testing.T) {
	s, _ := newShell(t)
	hits := 0
	tt := only(s, func(c *ui.Context, pal *palette) {
		ui.Row(c).Padding(20).Children(func() {
			if smallIconButton(c, pal, icReload, "刷新").Clicked() {
				hits++
			}
		})
	})
	tt.Frame()
	for _, at := range []float32{19.5, 42.5} {
		tt.ClickAt(at, at)
		tt.Frame()
	}
	if hits != 2 {
		t.Fatalf("%d of 2 clicks at the edges landed", hits)
	}
}
