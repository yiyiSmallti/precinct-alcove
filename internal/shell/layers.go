package shell

// Session layers in the window (ADR 0015 「界面」): the task's top bar says
// 已合回 / 等写入权 / 有冲突 (or why the task runs without a layer), a slip
// over the composer says what a waiting merge waits for, and a conflict
// card offers 留工作区的 / 用会话的 / 两份都留 per file, with the diff view
// of the layer against the folder.

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/layers"
)

// layerKinds name a conflict's kind on the card.
var layerKinds = map[string]string{
	"content": "两边改了同一处",
	"binary":  "二进制文件两边都改了",
	"delete":  "一边删了、一边改了",
}

func conflictKind(k string) string {
	if s := layerKinds[k]; s != "" {
		return s
	}
	if k == "" {
		return "冲突"
	}
	return k
}

// layerPill is the task's layer state in its top bar.
func (s *Shell) layerPill(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	st := s.App.LayerStatus(v.ws.ID, tk.meta.ID)
	if st.Layer == nil {
		if st.Fallback != "" {
			statusPill(c, pal, markRest, "未开会话层")
		}
		return
	}
	switch st.Layer.State {
	case layers.StateMerged:
		statusPill(c, pal, markDone, "已合回")
	case layers.StateWaiting:
		statusPill(c, pal, markWait, "等写入权")
	case layers.StateConflict:
		statusPill(c, pal, markFail, "有冲突")
	case layers.StateError:
		statusPill(c, pal, markFail, "合回出错")
	}
}

// layerUnmerged reports whether a task's layer holds changes not yet in
// the folder (the task list marks it, as it marks a worktree's).
func (s *Shell) layerUnmerged(wsID, id string) bool {
	st := s.App.LayerStatus(wsID, id)
	if st.Layer == nil {
		return false
	}
	switch st.Layer.State {
	case layers.StateWaiting, layers.StateConflict, layers.StateError:
		return true
	}
	return false
}

// layerSlips are the layer's notes over the composer: what a waiting merge
// waits for, why a merge failed, why there is no layer, and the conflict
// card.
func (s *Shell) layerSlips(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	st := s.App.LayerStatus(v.ws.ID, tk.meta.ID)
	if st.Layer == nil {
		if st.Fallback != "" {
			ui.Text(c, st.Fallback+"；这个任务直接在工作区文件夹里执行，同一工作区的任务按顺序执行。").FontSize(12.5).TextColor(t.TextMuted)
		}
		return
	}
	l := st.Layer
	switch l.State {
	case layers.StateMerged:
		if l.Merged > 0 {
			ui.Text(c, fmt.Sprintf("已合回 %d 个文件", l.Merged)).FontSize(12.5).TextColor(t.TextMuted)
		}
	case layers.StateWaiting:
		holder := l.Holder
		if holder == "" {
			holder = "持有者"
		}
		ui.Text(c, "改动在本会话里，等 "+holder+" 交还写入权后合回").FontSize(12.5).TextColor(t.TextMuted)
	case layers.StateError:
		errorNote(c, "合回工作区失败："+l.Err)
	case layers.StateConflict:
		s.conflictCard(c, pal, v, tk, l)
	}
}

func (s *Shell) conflictCard(c *ui.Context, pal *palette, v *wsView, tk *taskView, l *layers.Session) {
	t := c.Theme()
	slip(c, pal, "layer-conflict:"+tk.meta.ID).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			slipMark(c, markColor(c, pal, markFail).Alpha(0.16), func() { ui.Text(c, "!").FontSize(14).Bold().Font(pal.display) })
			ui.Text(c, fmt.Sprintf("合回工作区时有 %d 个文件冲突", len(l.Conflicts))).FontSize(13.5).Bold().Grow(1)
			if flatButton(c, "查看 diff").Clicked() {
				s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
			}
		})
		ui.Text(c, "工作区的版本留在原处；每个文件选一种做法，选完就接着合回。").FontSize(12.5).TextColor(t.TextMuted)
		for i, x := range l.Conflicts {
			ui.Column(c).Key(fmt.Sprint("cf", i)).Gap(6).Padding(8, 0, 0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, x.Path).FontSize(13).FontWeight(600).Selectable().Shrink(1).MinWidth(0).Ellipsis("…")
					tag(c, pal, conflictKind(x.Kind))
				})
				busy := tk.resolving[x.Path]
				ui.Row(c).Gap(8).Children(func() {
					for _, ch := range []struct{ choice, label string }{
						{layers.KeepWorkspace, "留工作区的"},
						{layers.UseSession, "用会话的"},
						{layers.KeepBoth, "两份都留"},
					} {
						if flatButton(c, ch.label).Disabled(busy).Clicked() {
							s.resolveConflict(v, tk, x.Path, ch.choice)
						}
					}
				})
			})
		}
		if tk.resolveErr != "" {
			errorNote(c, tk.resolveErr)
		}
	})
}

func (s *Shell) resolveConflict(v *wsView, tk *taskView, path, choice string) {
	if tk.resolving == nil {
		tk.resolving = map[string]bool{}
	}
	tk.resolving[path], tk.resolveErr = true, ""
	wsID, sid := v.ws.ID, tk.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		err := s.App.ResolveLayerConflict(ctx, wsID, sid, path, choice)
		s.post(func() {
			delete(tk.resolving, path)
			if err != nil {
				tk.resolveErr = describe(err)
			}
			s.staleFiles(v.ws.Dir)
		})
	}()
}

// openLayerDiff shows a layered task's changes against the folder.
func (s *Shell) openLayerDiff(wsID, sid, title string) {
	s.diff = &diffState{title: title, layerWS: wsID, layerSession: sid}
	s.reloadDiff()
}
