package shell

// Session layers in the window (ADR 0015 「界面」): the task's top bar says
// 已合回 / 等写入权 / 有冲突 (or why the task runs without a layer), a slip
// over the composer says what a waiting merge waits for, and a conflict
// card offers 留工作区的 / 用会话的 / 两份都留 per file, with the diff view
// of the layer against the folder.

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/layers"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// wsLayerState caches a workspace's session-layer eligibility, disk usage
// and cleanup state on wsView; refreshed off the UI thread.
type wsLayerState struct {
	checked     bool
	info        app.LayerInfo
	space       int64
	spaceLoaded bool
	loading     bool
	stale       bool
	confirm     bool
	compacting  bool
	compactErr  string
	compactNote string
}

// OnLayers is App.OnLayers: a session layer changed state or space, so the
// workspace's cached disk usage is marked stale and the window redraws.
func (s *Shell) OnLayers(wsID, _ string) {
	// Local layers: applied to the local views even while mirroring a
	// remote device.
	s.post(func() {
		s.withLocalState(func() { s.markLayerSpaceStale(wsID) })
	})
}

func (s *Shell) markLayerSpaceStale(wsID string) {
	if wsID == "" {
		for _, v := range s.views {
			v.layer.stale = true
		}
		return
	}
	v := s.views[wsID]
	if v == nil {
		return
	}
	v.layer.stale = true
	if v.ws.OwnerName() == workspace.Personal {
		for _, other := range s.views {
			if other.ws.OwnerName() == workspace.Personal {
				other.layer.stale = true
			}
		}
	}
}

// ensureLayerInfo probes the workspace's session-layer status and disk
// usage off the UI thread when not yet read or marked stale.
func (s *Shell) ensureLayerInfo(v *wsView) {
	if s.App == nil || s.App.Layers == nil || s.isRemote() || v == nil {
		return
	}
	if v.layer.loading || (v.layer.checked && !v.layer.stale) {
		return
	}
	v.layer.loading = true
	v.layer.stale = false
	wsID := v.ws.ID
	go func() {
		info := s.App.LayerWorkspaceInfo(wsID)
		var space int64
		var loaded bool
		if info.Eligible && info.Initialized {
			if n, err := s.App.LayerSpace(wsID); err == nil {
				space, loaded = n, true
			}
		}
		s.post(func() {
			s.withLocalState(func() {
				v := s.views[wsID]
				if v == nil {
					return
				}
				v.layer.checked = true
				v.layer.loading = false
				v.layer.info = info
				v.layer.space = space
				v.layer.spaceLoaded = loaded
			})
		})
	}()
}

// layerFirstOpenHint warns once, before the first task of an eligible
// workspace opens a layer, that importing the folder takes roughly its own
// size on disk.
func (s *Shell) layerFirstOpenHint(c *ui.Context, v *wsView) {
	if !v.layer.checked || !v.layer.info.Eligible || v.layer.info.Initialized {
		return
	}
	ui.Text(c, tx("第一次在这个工作区开任务会建立会话层，额外占用大约等于文件夹大小的空间，之后再开新任务不会翻倍。")).FontSize(12).TextColor(c.Theme().TextMuted)
}

// homeLayerBar sits at the foot of the workspace home's side panel,
// showing disk usage and the cleanup entry once the workspace has layers.
func (s *Shell) homeLayerBar(c *ui.Context, pal *palette, v *wsView) {
	s.ensureLayerInfo(v)
	if !v.layer.checked || !v.layer.info.Eligible || (!v.layer.info.Initialized && !v.layer.compacting && v.layer.compactErr == "") {
		return
	}
	t := c.Theme()
	ui.Column(c).Key("layer-space:"+v.ws.ID).Padding(12, 12).Gap(4).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			label := tx("会话层占用 计算中…")
			if v.layer.spaceLoaded {
				label = tx("会话层占用 ") + formatBytes(v.layer.space)
			}
			ui.Text(c, label).FontSize(12.5).FontWeight(500).FontFeatures("tnum").Grow(1).MinWidth(0)
			if v.layer.compacting {
				ui.Spinner(c).Size(12, 12)
			} else if button(c, btnSecondary, tx("清理")).Clicked() {
				v.layer.confirm = true
				v.layer.compactErr = ""
				v.layer.compactNote = ""
			}
		})
		hint := tx("清理会停掉本工作区空闲的会话层，回收已删会话的空间。")
		if v.layer.info.Shared {
			hint = tx("个人工作区共用存储；清理会停掉本工作区空闲的会话层，回收已删会话的空间。")
		}
		ui.Text(c, hint).FontSize(11.5).LineHeight(1.4).TextColor(t.TextMuted)
		if v.layer.compactNote != "" {
			ui.Text(c, v.layer.compactNote).FontSize(11.5).TextColor(t.TextMuted)
		}
		if v.layer.compactErr != "" {
			errorNote(c, v.layer.compactErr)
		}
	})
}

// homeLayerCompactCard shows the cleanup confirmation or progress over the
// workspace home's composer.
func (s *Shell) homeLayerCompactCard(c *ui.Context, pal *palette, v *wsView) {
	t := c.Theme()
	switch {
	case v.layer.confirm:
		wellLook(pal, ui.Row(c)).Key("compact-confirm:"+v.ws.ID).Gap(12).Padding(12, 12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				title := tx("清理这个工作区的会话层？")
				if v.layer.spaceLoaded {
					title = tx("清理会话层？（当前占用 ") + formatBytes(v.layer.space) + "）"
				}
				ui.Text(c, title).FontSize(13).FontWeight(600).FontFeatures("tnum")
				ui.Text(c, tx("会先停掉本工作区空闲的会话层并回收已删会话的空间，下次发消息时自动挂回；有任务在跑时请等这一轮结束。")).FontSize(12.5).TextColor(t.TextMuted)
			})
			if button(c, btnSecondary, tx("取消")).Clicked() {
				v.layer.confirm = false
			}
			if button(c, btnDanger, tx("清理")).Clicked() {
				v.layer.confirm = false
				s.compactLayers(v)
			}
		})
	case v.layer.compacting:
		wellLook(pal, ui.Row(c)).Key("compact-busy:"+v.ws.ID).Gap(8).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(13, 13)
			ui.Text(c, tx("正在清理会话层，已停掉本工作区空闲的会话层，可能需要一两分钟…")).FontSize(12.5).TextColor(t.TextMuted)
		})
	case v.layer.compactErr != "" && !s.sideShown(v):
		errorNote(c, v.layer.compactErr)
	}
}

// layerSettings shows session-layer disk usage and cleanup controls in
// 设置 › 通用 whenever at least one workspace has initialized layers.
func (s *Shell) layerSettings(c *ui.Context, pal *palette) {
	active := s.activeLayerViews()
	if len(active) == 0 {
		return
	}
	settingsGroup(c, pal, tx("会话层"), func() {
		s.renderLayerRows(c, pal, active)
	})
}

func (s *Shell) layerRows(c *ui.Context, pal *palette) {
	active := s.activeLayerViews()
	if len(active) == 0 {
		return
	}
	s.renderLayerRows(c, pal, active)
}

func (s *Shell) activeLayerViews() []*wsView {
	if s.App == nil || s.App.Layers == nil || s.isRemote() {
		return nil
	}
	var active []*wsView
	for _, w := range s.projects() {
		v := s.view(w.ID)
		if v == nil {
			continue
		}
		s.ensureLayerInfo(v)
		if v.layer.checked && v.layer.info.Eligible && v.layer.info.Initialized {
			active = append(active, v)
		}
	}
	return active
}

func (s *Shell) renderLayerRows(c *ui.Context, pal *palette, active []*wsView) {
	t := c.Theme()
	for _, v := range active {
		prefRowKey(c, pal, "layer:"+v.ws.ID, tx("会话层 · ")+s.wsName(v.ws), "", func() {
			ui.Column(c).Key("settings-layer:" + v.ws.ID).Gap(8).Grow(1).MinWidth(0).Children(func() {
				label := tx("会话层占用 计算中…")
				if v.layer.spaceLoaded {
					label = tx("会话层占用 ") + formatBytes(v.layer.space)
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, label).FontSize(13).FontFeatures("tnum")
					switch {
					case v.layer.compacting:
						ui.Spinner(c).Size(12, 12)
						ui.Text(c, tx("正在清理…")).FontSize(12).TextColor(t.TextMuted)
					case v.layer.confirm:
						if button(c, btnDanger, tx("确认清理")).Clicked() {
							v.layer.confirm = false
							s.compactLayers(v)
						}
						if button(c, btnSecondary, tx("取消")).Clicked() {
							v.layer.confirm = false
						}
					default:
						if button(c, btnSecondary, tx("清理")).Clicked() {
							v.layer.confirm = true
							v.layer.compactErr = ""
							v.layer.compactNote = ""
						}
					}
				})
				if v.layer.compactNote != "" {
					ui.Text(c, v.layer.compactNote).FontSize(12).TextColor(t.TextMuted)
				}
				if v.layer.compactErr != "" {
					errorNote(c, v.layer.compactErr)
				}
			})
		})
	}
}

func (s *Shell) compactLayers(v *wsView) {
	if v == nil || v.layer.compacting || s.App == nil {
		return
	}
	v.layer.compacting = true
	v.layer.compactErr = ""
	v.layer.compactNote = ""
	wsID := v.ws.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		err := s.App.CompactLayers(ctx, wsID)
		space, serr := s.App.LayerSpace(wsID)
		s.post(func() {
			s.withLocalState(func() {
				v := s.views[wsID]
				if v == nil {
					return
				}
				v.layer.compacting = false
				if serr == nil {
					v.layer.space = space
					v.layer.spaceLoaded = true
				}
				if err != nil {
					v.layer.compactErr = describe(err)
				} else if v.layer.spaceLoaded {
					v.layer.compactNote = tx("清理完成，当前占用 ") + formatBytes(v.layer.space)
				} else {
					v.layer.compactNote = tx("清理完成")
				}
				if v.ws.OwnerName() == workspace.Personal {
					for _, other := range s.views {
						if other != v && other.ws.OwnerName() == workspace.Personal {
							other.layer.stale = true
						}
					}
				}
			})
		})
	}()
}

// formatBytes prints a disk size concisely for the UI.
func formatBytes(n int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return fmt.Sprintf("%.2f GB", float64(n)/gb)
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/mb)
	case n >= kb:
		return fmt.Sprintf("%.0f KB", float64(n)/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// layerKinds name a conflict's kind on the card.
var layerKinds = map[string]string{
	"content": "两边改了同一处",
	"binary":  "二进制文件两边都改了",
	"delete":  "一边删了、一边改了",
	"undo":    "撤销时工作区已经又改过",
}

func conflictKind(k string) string {
	if s := layerKinds[k]; s != "" {
		return tx(s)
	}
	if k == "" {
		return tx("冲突")
	}
	return k
}

// layerPill is the task's layer state in its top bar.
func (s *Shell) layerPill(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	st := s.App.LayerStatus(v.ws.ID, tk.meta.ID)
	if st.Layer == nil {
		if st.Fallback != "" {
			statusTag(c, pal, markRest, tx("未开会话层"))
		}
		return
	}
	switch st.Layer.State {
	case layers.StateMerged:
		statusTag(c, pal, markDone, tx("已合回"))
	case layers.StateWaiting:
		statusTag(c, pal, markWait, tx("等写入权"))
	case layers.StateConflict:
		statusTag(c, pal, markFail, tx("有冲突"))
	case layers.StateError:
		statusTag(c, pal, markFail, tx("合回出错"))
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
		// Without a layer (a git repository, Windows, a layer that could
		// not open) the executor itself runs read-only while another place
		// holds the write permission: say so here, or the person only finds
		// out when the model cannot write.
		if line := s.orgWriteLine(v, tk, st.Fallback != ""); line != "" {
			ui.Text(c, line).FontSize(12.5).TextColor(pal.waiting)
		}
		if st.Fallback != "" {
			ui.Text(c, tx(st.Fallback)+tx("；这个任务直接在工作区文件夹里执行，同一工作区的任务按顺序执行。")).FontSize(12.5).TextColor(t.TextMuted)
		} else if tk.starting && v.layer.checked && v.layer.info.Eligible && !v.layer.info.Initialized {
			ui.Text(c, tx("首次开会话层会导入整个文件夹，约多占等于文件夹大小的空间，稍等片刻…")).FontSize(12.5).TextColor(t.TextMuted)
		}
		return
	}
	l := st.Layer
	switch l.State {
	case layers.StateMerged, layers.StateActive:
		s.layerTurnLine(c, v, tk, l)
	case layers.StateWaiting:
		if blocked, ok := orgGateBlocked[l.Holder]; ok {
			// The gate names no holder: the organization does not let the
			// workspace run here at all.
			why := blocked
			if ow, known := s.orgWriteFor(v); known && ow.Blocked != "" {
				why = ow.Blocked
			}
			ui.Text(c, fmt.Sprintf(tx("组织暂不允许在本机运行：%s。改动留在本会话里，组织允许后再合回。"), tx(why))).FontSize(12.5).TextColor(t.TextMuted)
			s.layerTurnLine(c, v, tk, l)
			break
		}
		holder := tx(l.Holder)
		if holder == "" {
			holder = tx("持有者")
		}
		ui.Text(c, tx("改动在本会话里，等 ")+holder+tx(" 交还写入权后合回")).FontSize(12.5).TextColor(t.TextMuted)
		s.layerTurnLine(c, v, tk, l)
	case layers.StateError:
		errorNote(c, tx("合回工作区失败：")+l.Err)
		s.layerTurnLine(c, v, tk, l)
	case layers.StateConflict:
		s.conflictCard(c, pal, v, tk, l)
		s.layerTurnLine(c, v, tk, l)
	}
}

func (s *Shell) conflictCard(c *ui.Context, pal *palette, v *wsView, tk *taskView, l *layers.Session) {
	t := c.Theme()
	slip(c, pal, "layer-conflict:"+tk.meta.ID).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			slipMark(c, markColor(c, pal, markFail).Alpha(0.16), func() { ui.Text(c, "!").FontSize(14).Bold() })
			ui.Text(c, txn("合回工作区时有 %d 个文件冲突", len(l.Conflicts))).FontSize(13.5).Bold().Grow(1)
			if smallButton(c, btnGhost, tx("查看 diff")).Clicked() {
				s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
			}
		})
		ui.Text(c, tx("工作区的版本留在原处；每个文件选一种做法，选完就接着合回。")).FontSize(12.5).TextColor(t.TextMuted)
		for i, x := range l.Conflicts {
			ui.Column(c).Key(fmt.Sprint("cf", i)).Gap(4).Padding(8, 0, 0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, x.Path).FontSize(13).FontWeight(600).Selectable().Shrink(1).MinWidth(0).Ellipsis("…")
					tag(c, pal, conflictKind(x.Kind))
				})
				busy := tk.resolving[x.Path]
				ui.Row(c).Gap(8).Children(func() {
					for _, ch := range []struct{ choice, label string }{
						{layers.KeepWorkspace, tx("留工作区的")},
						{layers.UseSession, tx("用会话的")},
						{layers.KeepBoth, tx("两份都留")},
					} {
						if usableButton(c, btnSecondary, ch.label, !busy).Clicked() {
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

// layerTurnLine sits under the last turn: what its merge back wrote and
// 撤销这一轮 (ADR 0015 决定 6), offered once the turn ended.
func (s *Shell) layerTurnLine(c *ui.Context, v *wsView, tk *taskView, l *layers.Session) {
	t := c.Theme()
	running := tk.session.Running() || tk.starting
	undo := l.Undoable() && !running
	if (l.State != layers.StateMerged || l.Merged == 0) && !undo && !tk.undoing && tk.undoErr == "" {
		return
	}
	ui.Row(c).Key("layer-turn:" + tk.meta.ID).Gap(8).AlignItems(ui.Center).Children(func() {
		if l.State == layers.StateMerged && l.Merged > 0 {
			ui.Text(c, txn("已合回 %d 个文件", l.Merged)).FontSize(12.5).TextColor(t.TextMuted)
		}
		ui.Row(c).Grow(1)
		switch {
		case tk.undoing:
			ui.Spinner(c).Size(12, 12)
			ui.Text(c, tx("正在撤销这一轮…")).FontSize(12.5).TextColor(t.TextMuted)
		case undo:
			if button(c, btnSecondary, tx("撤销这一轮")).Clicked() {
				s.ask = &askBox{
					title: tx("撤销这一轮？"),
					body:  tx("这一轮改过的文件会还原，新写的内容会丢失。"),
					ok:    tx("撤销这一轮"),
					run: func() {
						if !tk.undoing && !tk.session.Running() && !tk.starting {
							s.undoLayerTurn(v, tk)
						}
					},
				}
			}
		}
	})
	if tk.undoErr != "" {
		errorNote(c, tk.undoErr)
	}
}

func (s *Shell) undoLayerTurn(v *wsView, tk *taskView) {
	tk.undoing, tk.undoErr = true, ""
	wsID, sid, dir := v.ws.ID, tk.meta.ID, v.ws.Dir
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		err := s.App.UndoLayerTurn(ctx, wsID, sid)
		s.post(func() {
			tk.undoing = false
			if err != nil {
				tk.undoErr = describe(err)
			}
			s.staleFiles(dir)
		})
	}()
}

// orgGateBlocked are the merge gate's words when an org workspace may not
// run here at all (app.layerGate), and what to say when the launch hook
// gives no reason of its own.
var orgGateBlocked = map[string]string{
	"组织":   "组织没有说明原因",
	"组织插件": "组织插件没有应答，请在插件设置里检查它是否在运行",
}

// orgLeaseHolders are the names the organization plugin gives who holds an
// org workspace's write permission (PRECINCT_LEASE_HOLDER), kept here so
// the catalogs may translate them where they are shown.
var orgLeaseHolders = []string{"云端任务", "云端日常助手", "你的另一台设备", "云端机器人", "另一台设备"}

// orgBlockedLine is the one way the window says the organization keeps a
// workspace from running on this computer.
func orgBlockedLine(why string) string {
	return fmt.Sprintf(tx("组织暂不允许在本机运行：%s"), tx(app.OrgBlockedReason(why)))
}

// orgWriteCheck is an org workspace's last OrgWriteStatus answer.
type orgWriteCheck struct {
	st     app.OrgWriteState
	ok     bool
	at     time.Time
	asking bool
}

// orgWriteEvery is how long an answer stands before it is asked again.
const orgWriteEvery = 15 * time.Second

// orgWriteFor is whether this computer may write the org workspace v
// shows, as last known, asking the owner again off the UI thread when the
// answer is old. ok is false until it is known, for a personal workspace
// and for another device's.
func (s *Shell) orgWriteFor(v *wsView) (app.OrgWriteState, bool) {
	if s.App == nil || s.elsewhere() || v == nil || v.ws.OwnerName() == workspace.Personal {
		return app.OrgWriteState{}, false
	}
	id := v.ws.ID
	ck := s.orgWrites[id]
	if ck == nil {
		if s.orgWrites == nil {
			s.orgWrites = map[string]*orgWriteCheck{}
		}
		ck = &orgWriteCheck{}
		s.orgWrites[id] = ck
	}
	if !ck.asking && time.Since(ck.at) >= orgWriteEvery {
		ck.asking = true
		a := s.App
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			st, ok := a.OrgWriteStatus(ctx, id)
			cancel()
			s.post(func() { ck.st, ck.ok, ck.at, ck.asking = st, ok, time.Now(), false })
		}()
	}
	return ck.st, ck.ok
}

// orgWriteLine is the line over the composer of a task (nil: a new task's
// draft) in an org workspace this computer cannot write now, or "".
// Sessions with layers of their own write them, read-only or not (the
// waiting merge says the rest): unlayered says a task runs without one
// although its folder would have them.
func (s *Shell) orgWriteLine(v *wsView, tk *taskView, unlayered bool) string {
	if v == nil || v.ws.OwnerName() == workspace.Personal {
		return ""
	}
	s.ensureLayerInfo(v)
	layered := !unlayered && (!v.layer.checked || v.layer.info.Eligible)
	ow, ok := s.orgWriteFor(v)
	if !ok && s.App != nil && s.App.Runtimes != nil && !s.elsewhere() && tk != nil && tk.runtimeID != "" {
		// Not asked yet: an executor already running read-only (never one
		// in a layer) says as much, without the holder.
		if p := s.App.Runtimes.ByID(tk.runtimeID); p != nil && p.Spec.ReadOnly {
			ow, ok, layered = app.OrgWriteState{ReadOnly: true}, true, false
		}
	}
	switch {
	case !ok:
		return ""
	case ow.Blocked != "":
		return orgBlockedLine(ow.Blocked)
	case ow.ReadOnly && !layered:
		return orgReadOnlyLine(ow.Holder)
	}
	return ""
}

// orgDraftWriteLine is orgWriteLine over a new task's composer.
func (s *Shell) orgDraftWriteLine(c *ui.Context, pal *palette, v *wsView) {
	if line := s.orgWriteLine(v, nil, false); line != "" {
		ui.Text(c, line).FontSize(12.5).TextColor(pal.waiting)
	}
}

// orgReadOnlyLine says an org workspace is read-only here, and who holds
// its write permission when that is known.
func orgReadOnlyLine(holder string) string {
	if holder == "" {
		return tx("这个组织工作区现在只读：本机没有写入权，写入权在另一台设备或云端任务上。")
	}
	if slices.Contains(orgLeaseHolders, holder) {
		holder = tx(holder)
	}
	return fmt.Sprintf(tx("这个组织工作区现在只读：写入权在%s。"), holder)
}
