package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The runtime panel (settings, 运行时): default runtimes for personal tasks,
// installed built-in and plugin runtimes, and currently running processes.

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
			return "（未就绪）"
		}
	}
	for _, rec := range s.plugins {
		if rec.Name == "@precinct/"+kind && !rec.Incomplete {
			return "（未就绪）"
		}
	}
	return "（未安装）"
}

func (s *Shell) runtimeTitle(kind string) string {
	kind = alrt.NormalizeKind(kind)
	for _, r := range s.runtimeList() {
		if r.Kind == kind && r.Title != "" {
			return r.Title + runtimeModeSuffix(r.Mode)
		}
	}
	switch kind {
	case alrt.KindIndex:
		return "Index"
	case "pi":
		return "Pi"
	case "codex":
		return "Codex"
	case "terminal":
		return "终端会话"
	}
	if p, ok := strings.CutPrefix(kind, draftTerminal); ok {
		return termsess.Title(p) + "（我的账号）"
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
			lbl += "（内置默认）"
		}
		if r.Kind == normCur {
			foundCur = true
		}
		opts = append(opts, rtOption{kind: r.Kind, label: lbl})
	}
	if !foundCur && normCur != "" {
		opts = append(opts, rtOption{kind: normCur, label: s.runtimeTitle(normCur) + s.runtimeUnavailableSuffix(normCur)})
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

func (s *Shell) runtimeSettings(c *ui.Context, pal *palette) {
	t := c.Theme()

	settingsGroup(c, pal, "默认运行时", func() {
		prefRow(c, pal, "新建会话", "未设置时使用 Index。新建工作区会话时默认选中此运行时，发第一条消息前可以在输入框下方切换。", func() {
			opts, pick := s.defaultRuntimeOptions(s.settings.DefaultRuntime, "")
			labels := make([]string, len(opts))
			for i, o := range opts {
				labels[i] = o.label
			}
			if ui.Select(c, &pick, labels).Label("新建会话默认运行时").Width(220).Changed() {
				for _, o := range opts {
					if o.label == pick {
						st := s.settings
						st.DefaultRuntime = o.kind
						s.saveSettings(st)
						break
					}
				}
			}
		})
		prefRow(c, pal, s.agentName()+" 派的任务", s.agentName()+"（助手）在个人工作区为你派任务时使用的运行时。", func() {
			opts, pick := s.defaultRuntimeOptions(s.settings.DailyTaskRuntime, "跟随新建会话（未设置时 Index）")
			labels := make([]string, len(opts))
			for i, o := range opts {
				labels[i] = o.label
			}
			if ui.Select(c, &pick, labels).Label(s.agentName() + " 派的任务默认运行时").Width(220).Changed() {
				for _, o := range opts {
					if o.label == pick {
						st := s.settings
						st.DailyTaskRuntime = o.kind
						s.saveSettings(st)
						break
					}
				}
			}
		})
		prefRow(c, pal, "定时任务", "定时触发的任务在个人工作区执行时使用的运行时。", func() {
			opts, pick := s.defaultRuntimeOptions(s.settings.ScheduledTaskRuntime, "跟随日常任务")
			labels := make([]string, len(opts))
			for i, o := range opts {
				labels[i] = o.label
			}
			if ui.Select(c, &pick, labels).Label("定时任务默认运行时").Width(220).Changed() {
				for _, o := range opts {
					if o.label == pick {
						st := s.settings
						st.ScheduledTaskRuntime = o.kind
						s.saveSettings(st)
						break
					}
				}
			}
		})
	})

	avail := s.runtimeList()
	settingsGroup(c, pal, "已安装的运行时", func() {
		for _, rt := range avail {
			ui.Row(c).Key("avail:"+rt.Kind).Padding(12, 16).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, rt.Title).FontSize(13).FontWeight(600)
						if rt.Builtin {
							tag(c, pal, "内置")
						} else if rt.Plugin != "" {
							tag(c, pal, rt.Plugin)
						}
					})
					desc := "Alcove 宿主内置运行时"
					switch rt.Kind {
					case alrt.KindIndex:
						desc = "内置轻量自研运行时（@precinct/index），共享系统凭据、审批与个人上下文。"
					default:
						desc = "由插件提供的可选运行时，使用 Alcove 系统凭据与隔离目录运行。"
					}
					ui.Text(c, desc).FontSize(11.5).TextColor(t.TextMuted)
				})
				if rt.Ready {
					status(c, pal, markDone, "已就绪")
				} else {
					status(c, pal, markRest, "未就绪")
				}
			})
		}
	})
	ui.Text(c, "dsh（@precinct/dsh）、Pi（@precinct/pi）与 Codex（@precinct/codex）由插件提供；卸载后旧任务保留原运行时绑定，不会静默切换。旧 dsh 任务可从随包插件重新安装运行时。").FontSize(11.5).TextColor(t.TextMuted).Padding(0, 2)

	var list []alrt.Info
	if s.isRemote() {
		list = s.remote.remoteRuntimes
	} else {
		list = s.App.RunningRuntimes()
	}
	settingsGroup(c, pal, fmt.Sprintf("运行中 · %d", len(list)), func() {
		if len(list) == 0 {
			ui.Text(c, "没有运行中的运行时。在工作区里发消息时按需启动，空闲 10 分钟后自动退出。").FontSize(12.5).TextColor(t.TextMuted).Padding(14, 16)
			return
		}
		for _, info := range list {
			s.runtimeRow(c, pal, info)
		}
	})
	ui.Text(c, "钉住的运行时空闲时也不退出，重新启动后仍然钉住，直到取消或退出 Alcove。停止会中断正在进行的任务，下次发消息时接着原来的会话。").FontSize(11.5).TextColor(t.TextMuted).Padding(0, 2)
	// Runtimes come and go on their own (idle exits, plugins): look again
	// in a while.
	if !s.runtimes.ticking {
		s.runtimes.ticking = true
		time.AfterFunc(5*time.Second, func() { s.post(func() { s.runtimes.ticking = false }) })
	}
}

func (s *Shell) runtimeRow(c *ui.Context, pal *palette, info alrt.Info) {
	t := c.Theme()
	key := info.Key.String()
	name, owned := s.runtimeName(info.Key)
	st := &s.runtimes
	stopping := st.stopping[key]
	ui.Row(c).Key(key).Padding(14, 16).Gap(16).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(13).SingleLine().Shrink(1).MinWidth(0)
				tag(c, pal, s.runtimeTitle(info.Kind))
				if !owned {
					tag(c, pal, "插件")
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
				status(c, pal, markRest, "正在停止")
			case info.Busy:
				status(c, pal, markRun, "运行中")
			case info.Held:
				// The pane shows a page a plugin serves from it (a preview).
				status(c, pal, markDone, "空闲 · 预览中")
			case info.Pinned:
				status(c, pal, markDone, "空闲 · 已钉住")
			default:
				status(c, pal, markDone, "空闲")
			}
			sub := "启动于 " + when(info.Started)
			if !info.IdleExit.IsZero() && !stopping {
				sub = info.IdleExit.Local().Format("15:04") + " 空闲退出"
			}
			ui.Text(c, sub).FontSize(11).TextColor(pal.subtle).SingleLine()
		})
		pinned := info.Pinned
		if toggle(c, &pinned).Label("钉住").Disabled(stopping).Changed() && !stopping {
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
		var b ui.Element
		if st.confirm == key {
			b = styledButton(c, "确认停止", "danger")
		} else {
			b = flatButton(c, "停止")
		}
		if b.Disabled(stopping).Clicked() && !stopping {
			if info.Busy && st.confirm != key {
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
			return w.Name, true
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
				st.errs[key] = "停止时出错：" + err.Error()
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
		return " · 本机"
	case "managed":
		return " · 托管"
	}
	return ""
}
