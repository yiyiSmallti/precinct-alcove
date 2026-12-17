package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The runtime half of 设置 › Agent: default runtimes for new conversations
// and tasks, and the runtimes running now. Which runtimes are installed and
// ready is told on the agent rows (agents_view.go).

// runtimesState is the runtime panel's own state, by runtime key.
type runtimesState struct {
	confirm  string          // the busy runtime whose stop waits for a second click
	stopping map[string]bool // stops under way
	errs     map[string]string
	ticking  bool // a look again is scheduled
}

func (s *Shell) runtimeList() []alrt.ProviderInfo {
	if len(s.availRuntimes) > 0 {
		return s.availRuntimes
	}
	if s.App != nil {
		return s.App.AvailableRuntimes()
	}
	return []alrt.ProviderInfo{{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true}}
}

func (s *Shell) readyRuntimes() []alrt.ProviderInfo {
	var out []alrt.ProviderInfo
	for _, r := range s.runtimeList() {
		if r.Ready {
			out = append(out, r)
		}
	}
	return out
}

func (s *Shell) isRuntimeReady(kind string) bool {
	kind = alrt.NormalizeKind(kind)
	for _, r := range s.runtimeList() {
		if r.Kind == kind {
			return r.Ready
		}
	}
	return false
}

func (s *Shell) runtimeUnavailableSuffix(kind string) string {
	for _, rt := range s.runtimeList() {
		if rt.Kind == kind {
			return tx("（未就绪）")
		}
	}
	for _, rec := range s.plugins {
		if rec.Name == "@precinct/"+kind && !rec.Incomplete {
			return tx("（未就绪）")
		}
	}
	return tx("（未安装）")
}

// A command can be reused in managed mode or run with its own login.
// Only the managed mode takes the workspace's model selection.
func (s *Shell) nativeModel(v *wsView, tk *taskView) bool {
	kind := v.draftRuntime
	if tk != nil {
		kind = tk.meta.RuntimeKind()
	} else if kind == "" {
		kind = s.settings.ProjectRuntime(v.ws.ID)
	}
	for _, r := range s.runtimeList() {
		if r.Kind == kind {
			return r.Mode == "native" || strings.HasSuffix(kind, "-native")
		}
	}
	return strings.HasSuffix(kind, "-native")
}

// runtimeGoneTitle names a configured runtime that cannot run now, and why.
// The older executor is 旧版 Index, as its tasks' card has it
// (legacyEnvName): 「Index（未安装）」 would be read as Index herself being
// gone while she is there.
func (s *Shell) runtimeGoneTitle(kind string) string {
	name := s.runtimeTitle(kind)
	if kind == "dsh" {
		name = s.legacyEnvName()
	}
	return name + s.runtimeUnavailableSuffix(kind)
}

func (s *Shell) runtimeTitle(kind string) string {
	kind = alrt.NormalizeKind(kind)
	for _, r := range s.runtimeList() {
		if r.Kind == kind && r.Title != "" {
			if r.Mode == "native" {
				return strings.TrimSuffix(r.Title, "（本机）") + runtimeModeSuffix(r.Mode)
			}
			if r.Kind == "codex" && r.Mode == "" {
				return r.Title + runtimeModeSuffix("managed")
			}
			return r.Title + runtimeModeSuffix(r.Mode)
		}
	}
	switch kind {
	case alrt.KindIndex:
		return "Index"
	case "dsh":
		// The built-in executor is Index, as she is everywhere else: one
		// name for her, whoever reads the page.
		return "Index"
	case "pi":
		return "Pi"
	case "codex":
		return tx("Codex · 托管")
	case "codex-native":
		return tx("Codex · 本机")
	case "terminal":
		return tx("终端会话")
	}
	// A coding agent is named the way its own page names it (claude-code is
	// Claude Code), never by the kind the code passes around.
	for _, a := range agents.Catalog {
		if runtimeKindOf(a.ID) == kind {
			return tx(a.Title)
		}
	}
	if p, ok := strings.CutPrefix(kind, draftTerminal); ok {
		return termsess.Title(p) + tx("（我的账号）")
	}
	return kind
}

type rtOption struct {
	kind  string
	label string
}

func (s *Shell) defaultRuntimeOptions(cur string, followLabel string) ([]rtOption, string) {
	var opts []rtOption
	if followLabel != "" {
		opts = append(opts, rtOption{kind: "", label: followLabel})
	}
	normCur := cur
	if followLabel == "" {
		normCur = (app.Settings{DefaultRuntime: cur}).RuntimeFor("")
	} else if cur != "" {
		normCur = alrt.NormalizeKind(cur)
	}
	foundCur := normCur == ""
	for _, r := range s.readyRuntimes() {
		lbl := r.Title
		if followLabel == "" && r.Kind == alrt.KindIndex {
			lbl += tx("（内置）")
		}
		if r.Kind == normCur {
			foundCur = true
		}
		opts = append(opts, rtOption{kind: r.Kind, label: lbl})
	}
	if !foundCur && normCur != "" {
		opts = append(opts, rtOption{kind: normCur, label: s.runtimeGoneTitle(normCur)})
	}
	picked := opts[0].label
	for _, o := range opts {
		if o.kind == normCur {
			picked = o.label
			break
		}
	}
	return opts, picked
}

// runtimeChooser is one executor to choose: the settings' one control for
// a pick among several, the drop-down field every such setting uses.
func (s *Shell) runtimeChooser(c *ui.Context, pal *palette, label string, opts []rtOption, pick string, onPick func(kind string)) {
	labels := make([]string, len(opts))
	for i, o := range opts {
		labels[i] = o.label
	}
	ui.Row(c).Key("chooser:" + label).Shrink(0).Children(func() {
		cur := pick
		if ui.Select(c, &cur, labels).Label(label).Width(260).Changed() {
			for _, o := range opts {
				if o.label == cur {
					onPick(o.kind)
				}
			}
		}
	})
}

func (s *Shell) primaryRuntimeSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	hint := ""
	if pending := s.pendingRuntimePlugins(); len(pending) > 0 && !s.isRemote() {
		hint = strings.Join(pending, "、") + tx(" 就绪后才能选，见下方执行者列表")
	}
	hasTaskOverride := s.settings.DailyTaskRuntime != "" || s.settings.ScheduledTaskRuntime != ""
	taskOpen := s.isSectionOpen("agents:task-defaults", hasTaskOverride)
	settingsGroup(c, pal, tx("默认执行者"), func() {
		prefRow(c, pal, tx("新任务默认用"), hint, func() {
			opts, pick := s.defaultRuntimeOptions(s.settings.DefaultRuntime, "")
			s.runtimeChooser(c, pal, tx("新任务默认用的执行者"), opts, pick, func(kind string) {
				st := s.settings
				st.DefaultRuntime = kind
				s.saveSettings(st)
			})
		})
		traceSetting("group", "agents:task-defaults", tx("自动化默认用的执行者"))
		head := ui.Row(c).Key("fold:agents:task-defaults").Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(tx("自动化默认用的执行者"))
		revealSetting(c, pal, head, "agents:task-defaults")
		if head.Hovered() {
			head.Background(pal.hover)
		}
		head.Children(func() {
			ui.Text(c, tx("自动化默认用")).FontSize(12.5).TextColor(t.Text).Shrink(0)
			ui.Spacer(c)
			if !taskOpen {
				ui.Text(c, tx("跟随新任务")).FontSize(12).TextColor(pal.subtle).SingleLine()
			}
			arrow := ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
			target := float32(0)
			if !taskOpen {
				target = -90
			}
			arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
		})
		if head.Clicked() {
			s.setSectionOpen("agents:task-defaults", !taskOpen)
		}
		if taskOpen {
			prefRow(c, pal, s.agentName()+tx(" 派的任务"), "", func() {
				opts, pick := s.defaultRuntimeOptions(s.settings.DailyTaskRuntime, tx("跟随新任务"))
				s.runtimeChooser(c, pal, s.agentName()+tx(" 派的任务默认执行者"), opts, pick, func(kind string) {
					st := s.settings
					st.DailyTaskRuntime = kind
					s.saveSettings(st)
				})
			})
			prefRow(c, pal, tx("定时任务"), "", func() {
				opts, pick := s.defaultRuntimeOptions(s.settings.ScheduledTaskRuntime, tx("跟随 ")+s.agentName()+tx(" 派的任务"))
				s.runtimeChooser(c, pal, tx("定时任务默认执行者"), opts, pick, func(kind string) {
					st := s.settings
					st.ScheduledTaskRuntime = kind
					s.saveSettings(st)
				})
			})
		}
	})
	s.recoverySettings(c, pal)
}

func (s *Shell) runtimeAdvancedSettings(c *ui.Context, pal *palette) {
	s.daemonSettings(c, pal)
	var list []alrt.Info
	if s.isRemote() {
		list = s.remote.remoteRuntimes
	} else {
		list = s.App.RunningRuntimes()
	}
	// Nothing running is no news: the section shows only while it lists
	// something to watch or stop.
	if len(list) == 0 {
		return
	}
	summary := fmt.Sprintf(tx("%d 个运行中"), len(list))
	s.collapsibleGroup(c, pal, "agents:running", tx("正在运行的执行者"), summary, false, func() {
		{
			for _, info := range list {
				s.runtimeRow(c, pal, info)
			}
		}
		// Runtimes come and go on their own (idle exits, plugins): look again
		// in a while when expanded.
		if !s.runtimes.ticking {
			s.runtimes.ticking = true
			time.AfterFunc(5*time.Second, func() { s.post(func() { s.runtimes.ticking = false }) })
		}
	})
}

// runtimeSettings keeps compatibility with callers/tests that render runtime
// settings directly.
func (s *Shell) runtimeSettings(c *ui.Context, pal *palette) {
	s.primaryRuntimeSettings(c, pal)
	s.runtimeAdvancedSettings(c, pal)
}

func (s *Shell) runtimeRow(c *ui.Context, pal *palette, info alrt.Info) {
	t := c.Theme()
	key := info.Key.String()
	name, owned := s.runtimeName(info.Key)
	st := &s.runtimes
	stopping := st.stopping[key]
	ui.Row(c).Key(key).Padding(12, 16).Gap(16).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(13).SingleLine().Shrink(1).MinWidth(0)
				tag(c, pal, s.runtimeTitle(info.Kind))
				if !owned {
					tag(c, pal, tx("插件"))
				}
			})
			ui.Text(c, shortDir(info.Cwd)).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Selectable()
			if e := st.errs[key]; e != "" {
				ui.Text(c, e).FontSize(11.5).TextColor(t.Danger).Selectable()
			}
		})
		ui.Column(c).Width(150).Shrink(0).Gap(2).Children(func() {
			switch {
			case stopping:
				status(c, pal, markRest, tx("正在停止"))
			case info.Busy:
				status(c, pal, markRun, tx("运行中"))
			case info.Held:
				// The pane shows a page a plugin serves from it (a preview).
				status(c, pal, markDone, tx("空闲 · 预览中"))
			case info.Pinned:
				status(c, pal, markDone, tx("空闲 · 已钉住"))
			default:
				status(c, pal, markDone, tx("空闲"))
			}
			sub := tx("启动于 ") + when(info.Started)
			if !info.IdleExit.IsZero() && !stopping {
				sub = info.IdleExit.Local().Format("15:04") + tx(" 空闲退出")
			}
			ui.Text(c, sub).FontSize(11).TextColor(pal.subtle).SingleLine()
		})
		pinned := info.Pinned
		if toggle(c, &pinned).Label(tx("钉住")).Disabled(stopping).Changed() && !stopping {
			if s.isRemote() {
				if rc := s.remote.activeClient; rc != nil {
					k, p := info.Key, pinned
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_ = rc.Call(ctx, mesh.MethodRuntimePin, mesh.RuntimePinRequest{Key: k, Pin: p}, nil)
						s.refreshActiveRemote()
					}()
				}
			} else {
				s.App.PinRuntime(info.Key, pinned)
			}
		}
		label, level := tx("停止"), btnSecondary
		if st.confirm == key {
			label, level = tx("确认停止"), btnDanger
		}
		if b := smallUsableButton(c, level, label, !stopping); b.Clicked() && !stopping {
			if info.Busy && st.confirm != key && !s.confirms().SkipEndSession {
				st.confirm = key
				return
			}
			s.stopRuntime(info.Key)
		}
	})
}

// runtimeName is what a runtime is called: its workspace's name, or for a
// plugin's own profile the profile's.
func (s *Shell) runtimeName(k alrt.Key) (string, bool) {
	for _, w := range s.workspaces {
		if w.Profile == k.Profile && w.Dir == k.Cwd {
			return s.wsName(w), true
		}
	}
	return k.Profile, false
}

func (s *Shell) stopRuntime(k alrt.Key) {
	st := &s.runtimes
	key := k.String()
	if st.stopping == nil {
		st.stopping, st.errs = map[string]bool{}, map[string]string{}
	}
	st.confirm, st.stopping[key] = "", true
	delete(st.errs, key)
	go func() {
		var err error
		if s.isRemote() {
			if rc := s.remote.activeClient; rc != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				err = rc.Call(ctx, mesh.MethodRuntimeStop, mesh.RuntimeStopRequest{Key: k}, nil)
				cancel()
			}
		} else {
			err = s.App.StopRuntime(k)
		}
		s.post(func() {
			delete(st.stopping, key)
			if err != nil {
				st.errs[key] = tx("停止时出错：") + err.Error()
			} else if s.isRemote() {
				s.refreshActiveRemote()
			}
		})
	}()
}

// runtimeModeSuffix marks a plugin runtime's mode: 本机 for native,
// 托管 for managed (ADR 0008 决定 7).
func runtimeModeSuffix(mode string) string {
	switch mode {
	case "native":
		return tx(" · 本机")
	case "managed":
		return tx(" · 托管")
	}
	return ""
}
