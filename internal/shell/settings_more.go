package shell

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/aivault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/computeruse"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/emulator"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// moreUI is what the settings of the remaining features know, and what
// their features keep between frames. Guarded by Shell.mu.
type moreUI struct {
	emulatorRead, emulatorBusy bool
	emulatorTools              []emulator.Tool
	emulatorDevices            []emulator.Device
	emulatorErr                string

	computerRead, computerBusy bool
	computerState              computeruse.Result
	computerErr                string

	turnEnds map[string]time.Time // when each Claude session's last turn ended

	watch deviceWatch

	pairInterfaces    []mesh.PairingInterface
	pairAddress       string
	pairRead          bool
	pairErr, pairDone string
}

// runComputerTool asks the helper about its permissions; a test replaces it.
var runComputerTool = func(ctx context.Context, tool string) (computeruse.Result, error) {
	return (computeruse.Native{}).Run(ctx, computeruse.Request{Tool: tool})
}

// listEmulators finds the devices the settings offer; a test replaces it.
var listEmulators = emulator.List

// more are this device's choices for the remaining features.
func (s *Shell) more() app.MoreOptions { return s.deviceSettings().More }

func (s *Shell) updateMore(change func(*app.MoreOptions)) {
	s.updateDeviceSettings(func(st *app.Settings) { change(&st.More) })
}

// moreSettings draws the settings of the remaining features, on the 通用 page.
func (s *Shell) moreSettings(c *ui.Context, pal *palette) {
	if s.App == nil {
		return
	}
	s.automationDefaults(c, pal)
	if !s.isRemote() {
		s.historySettings(c, pal)
		s.artifactSettings(c, pal)
	}
	if s.emulatorHere() {
		s.emulatorSettings(c, pal)
	}
	if s.computerSettingsShown() {
		s.computerSettings(c, pal)
	}
}

// moreSettingRows indexes what moreSettings draws.
func (s *Shell) moreSettingRows(add settingIndex) {
	if s.App == nil {
		return
	}
	row := func(fold, title, keywords string) { add(fold, title, title, keywords) }
	add("other:automation", "other:automation", tx("新建自动化时"), "自动化 定时任务 默认 automation defaults")
	row("other:automation", tx("结果发到"), "自动化 默认 结果 通知 automation results")
	row("other:automation", tx("错过后多久内补跑"), "自动化 默认 错过 补跑 宽限 automation grace missed")
	if !s.isRemote() {
		add("other:history", "other:history", tx("历史会话"), "历史 会话 来源 搜索 history sessions")
		row("other:history", tx("打开时显示"), "历史 时间 天数 history days")
		for _, id := range aivault.Agents {
			add("other:history", "history:"+id, agentNamed(id), "历史会话 来源 history source "+id)
		}
		add("other:artifacts", "other:artifacts", tx("成果库"), "成果 发布 归档 artifacts publish")
		row("other:artifacts", tx("自动收进成果库"), "成果 自动 归档 artifacts archive")
		row("other:artifacts", tx("允许发布到网上"), "成果 发布 公开 分享 artifacts publish public")
	}
	if s.emulatorHere() {
		add("other:emulator", "other:emulator", tx("模拟器"), "模拟器 手机 iOS Android simulator emulator")
		if runtime.GOOS == "darwin" {
			row("other:emulator", tx("默认平台"), "模拟器 iOS Android platform")
		}
		row("other:emulator", tx("自动连接的设备"), "模拟器 默认设备 simulator emulator default device")
		row("other:emulator", tx("Android SDK 文件夹"), "模拟器 安卓 SDK adb path")
		row("other:emulator", tx("需要的工具"), "模拟器 可用性 adb ffmpeg scrcpy Xcode serve-sim")
	}
	if s.computerSettingsShown() {
		add("other:computer", "other:computer", tx("电脑操作"), "电脑操作 控制 点击 截图 computer use")
		row("other:computer", tx("允许使用电脑操作"), "电脑操作 开关 computer use")
		if runtime.GOOS == "darwin" && !s.more().ComputerOff {
			add("other:computer", "computer:accessibility", tx("辅助功能权限"), "电脑操作 权限 accessibility permission")
			add("other:computer", "computer:screen", tx("屏幕录制权限"), "电脑操作 权限 screen recording permission")
		}
	}
}

// settingToggle is a row with a switch.
func settingToggle(c *ui.Context, pal *palette, key, label, hint string, on bool, set func(bool)) {
	prefRowKey(c, pal, key, label, hint, func() {
		if toggle(c, &on).Label(fmt.Sprintf(tx("%s开关"), label)).Changed() {
			set(on)
		}
	})
}

// settingSelect is a row with a menu of values; a value none of them names
// shows as the first.
func settingSelect(c *ui.Context, pal *palette, label, hint, cur string, ids, names []string, set func(string)) {
	prefRow(c, pal, label, hint, func() {
		pick := names[max(slices.Index(ids, cur), 0)]
		if ui.Select(c, &pick, names).Label(label).Width(240).Changed() {
			if i := slices.Index(names, pick); i >= 0 {
				set(ids[i])
			}
		}
	})
}

func agentNamed(id string) string {
	if a, ok := agents.Get(id); ok {
		return a.Title
	}
	return id
}

// 自动化

var autoGraces = []int{60, 180, 720, 1440}

func hoursLabel(minutes int) string { return txn("%d 小时", minutes/60) }

func (s *Shell) automationDefaults(c *ui.Context, pal *palette) {
	o := s.more()
	s.collapsibleGroup(c, pal, "other:automation", tx("新建自动化时"), "", false, func() {
		prefRow(c, pal, tx("结果发到"), tx("只影响以后新建的自动化，每个自动化里还能单独改。"), func() {
			i := 0
			if o.AutoResults == "notify" {
				i = 1
			}
			if segmentPick(c, pal, "auto-results", tx("结果发到"), &i, tx("对话"), tx("系统通知")) {
				v := []string{"", "notify"}[i]
				s.updateMore(func(o *app.MoreOptions) { o.AutoResults = v })
			}
		})
		var ids, names []string
		for _, m := range autoGraces {
			ids, names = append(ids, strconv.Itoa(m)), append(names, hoursLabel(m))
		}
		cur := o.AutoGrace
		if cur == 0 {
			cur = 720
		}
		settingSelect(c, pal, tx("错过后多久内补跑"), tx("到点时电脑没开或在睡眠，在这段时间内恢复就补跑一次。"), strconv.Itoa(cur), ids, names, func(id string) {
			m, _ := strconv.Atoi(id)
			s.updateMore(func(o *app.MoreOptions) { o.AutoGrace = m })
		})
	})
}

// newAutoDefaults is newAutoEditor with the user's defaults.
func (s *Shell) newAutoDefaults() autoEditor {
	f, o := newAutoEditor(), s.more()
	if o.AutoResults != "" {
		f.opts.Results = o.AutoResults
	}
	if o.AutoGrace > 0 {
		f.grace = strconv.Itoa(o.AutoGrace)
	}
	return f
}

// 历史

var historyDays = []int{0, 7, 30, 90}

func (s *Shell) historySettings(c *ui.Context, pal *palette) {
	o := s.more()
	summary := tx("全部来源")
	if n := len(o.HistorySkip); n > 0 {
		summary = txn("%d 个来源已关闭", n)
	}
	s.collapsibleGroup(c, pal, "other:history", tx("历史会话"), summary, false, func() {
		var ids, names []string
		for _, d := range historyDays {
			label := tx("全部时间")
			if d > 0 {
				label = txn("近 %d 天", d)
			}
			ids, names = append(ids, strconv.Itoa(d)), append(names, label)
		}
		settingSelect(c, pal, tx("打开时显示"), tx("打开「历史」时先显示这段时间的会话。"), strconv.Itoa(o.HistoryDays), ids, names, func(id string) {
			d, _ := strconv.Atoi(id)
			s.history.days = d
			s.updateMore(func(o *app.MoreOptions) { o.HistoryDays = d })
		})
		for _, id := range aivault.Agents {
			settingToggle(c, pal, "history:"+id, agentNamed(id), "", !slices.Contains(o.HistorySkip, id), func(on bool) {
				s.updateMore(func(o *app.MoreOptions) {
					skip := slices.DeleteFunc(slices.Clone(o.HistorySkip), func(x string) bool { return x == id })
					if !on {
						skip = append(skip, id)
					}
					o.HistorySkip = skip
				})
			})
		}
		ui.Text(c, tx("关掉的来源不会被读取，也搜不到。会话本身不受影响，下次打开「历史」时生效。")).FontSize(12).TextColor(pal.subtle).Wrap().Padding(12, 16)
	})
}

// 成果

func (s *Shell) artifactSettings(c *ui.Context, pal *palette) {
	o := s.more()
	s.collapsibleGroup(c, pal, "other:artifacts", tx("成果库"), "", false, func() {
		settingToggle(c, pal, tx("自动收进成果库"), tx("自动收进成果库"), tx("任务每轮结束后，把其中的网页、文档和图表收进「成果」。"), !o.ArchiveOff, func(on bool) {
			s.updateMore(func(o *app.MoreOptions) { o.ArchiveOff = !on })
		})
		settingToggle(c, pal, tx("允许发布到网上"), tx("允许发布到网上"), tx("关闭后不能再发布成果或分享技能，已经发布的不会撤下。"), !o.PublishOff, func(on bool) {
			s.updateMore(func(o *app.MoreOptions) { o.PublishOff = !on })
		})
	})
}

// 模拟器

// emulatorKey names a device the same whether it runs or not: an Android
// emulator's id changes with each start.
func emulatorKey(d emulator.Device) string {
	if d.AVD != "" {
		return "avd:" + d.AVD
	}
	return d.ID
}

func emulatorPlatform(o app.EmulatorOptions) emulator.Platform {
	if runtime.GOOS != "darwin" || o.Platform == string(emulator.Android) {
		return emulator.Android
	}
	return emulator.IOS
}

// newEmulatorPane is the panel as it first opens.
func (s *Shell) newEmulatorPane() *emulatorPane {
	o := s.more().Emulator
	return &emulatorPane{platform: emulatorPlatform(o), want: o.Device}
}

// connectWanted connects to the device the user has the panel open with,
// once.
func (p *emulatorPane) connectWanted(s *Shell) {
	want := p.want
	p.want = ""
	if want == "" {
		return
	}
	for _, d := range p.devices {
		if emulatorKey(d) == want && (d.Ready() || d.CanBoot()) {
			p.connect(s, d)
			return
		}
	}
}

func (s *Shell) readEmulator() {
	u := &s.moreUI
	if u.emulatorBusy {
		return
	}
	u.emulatorRead, u.emulatorBusy, u.emulatorErr = true, true, ""
	o := s.more().Emulator
	p := emulatorPlatform(o)
	go func() {
		// The choice may not have reached the file yet.
		emulator.SetAndroidSDK(o.AndroidSDK)
		tools := emulator.Tools(p)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		devices, err := listEmulators(ctx, p)
		s.post(func() {
			u.emulatorBusy, u.emulatorTools, u.emulatorDevices = false, tools, devices
			if err != nil && len(devices) == 0 {
				u.emulatorErr = describe(err)
			}
		})
	}()
}

func (s *Shell) emulatorSettings(c *ui.Context, pal *palette) {
	o := s.more().Emulator
	u := &s.moreUI
	set := func(change func(*app.EmulatorOptions)) {
		s.updateMore(func(o *app.MoreOptions) { change(&o.Emulator) })
	}
	s.collapsibleGroup(c, pal, "other:emulator", tx("模拟器"), o.Name, false, func() {
		if !u.emulatorRead {
			s.readEmulator()
		}
		if runtime.GOOS == "darwin" {
			prefRow(c, pal, tx("默认平台"), "", func() {
				i := 0
				if emulatorPlatform(o) == emulator.Android {
					i = 1
				}
				if segmentPick(c, pal, "emulator-platform", tx("默认平台"), &i, "iOS", "Android") {
					p := []string{"", string(emulator.Android)}[i]
					// A device of the other platform is not found there.
					set(func(e *app.EmulatorOptions) { e.Platform, e.Device, e.Name = p, "", "" })
					s.readEmulator()
				}
			})
		}
		ids, names := []string{""}, []string{tx("不自动连接")}
		for _, d := range u.emulatorDevices {
			if !d.Ready() && !d.CanBoot() || slices.Contains(ids, emulatorKey(d)) {
				continue
			}
			name := d.Name
			if d.Runtime != "" {
				name += " · " + d.Runtime
			}
			if slices.Contains(names, name) {
				name += " · " + d.ID
			}
			ids, names = append(ids, emulatorKey(d)), append(names, name)
		}
		if o.Device != "" && !slices.Contains(ids, o.Device) {
			ids, names = append(ids, o.Device), append(names, o.Name+tx("（现在不可用）"))
		}
		settingSelect(c, pal, tx("自动连接的设备"), tx("打开「模拟器」面板时直接连上它，没启动就先启动。"), o.Device, ids, names, func(id string) {
			name := ""
			if id != "" {
				name = names[slices.Index(ids, id)]
			}
			set(func(e *app.EmulatorOptions) { e.Device, e.Name = id, name })
		})
		prefRow(c, pal, tx("Android SDK 文件夹"), tx("一般会自动找到，装在别处时再选。"), func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if usableButton(c, btnSecondary, tx("选择文件夹…"), s.PickFolder != nil).Key("emulator-sdk").Clicked() && s.PickFolder != nil {
						s.pickAndroidSDK()
					}
					if o.AndroidSDK != "" && smallButton(c, btnGhost, tx("改回自动查找")).Clicked() {
						set(func(e *app.EmulatorOptions) { e.AndroidSDK = "" })
						s.readEmulator()
					}
				})
				if o.AndroidSDK != "" {
					ui.Text(c, shortDir(o.AndroidSDK)).FontSize(12).TextColor(pal.subtle).Selectable()
				}
			})
		})
		prefRow(c, pal, tx("需要的工具"), "", func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				for _, t := range u.emulatorTools {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, t.Name).FontSize(12).Width(96).Shrink(0)
						if t.Path != "" {
							ui.Text(c, tx("已找到")).FontSize(12).TextColor(pal.done).Tooltip(t.Path)
						} else {
							ui.Text(c, emulatorToolUse(t.Name)).FontSize(12).TextColor(pal.subtle).Wrap().MinWidth(0)
						}
					})
				}
				if u.emulatorErr != "" {
					ui.Text(c, u.emulatorErr).FontSize(12).TextColor(c.Theme().Danger).Wrap().Selectable()
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if smallUsableButton(c, btnSecondary, tx("重新检查"), !u.emulatorBusy).Key("emulator-check").Clicked() {
						s.readEmulator()
					}
					if u.emulatorBusy {
						ui.Spinner(c)
					}
				})
			})
		})
	})
}

// emulatorToolUse is what a missing tool is for.
func emulatorToolUse(name string) string {
	switch name {
	case "adb":
		return tx("没找到。连接 Android 设备必须有它。")
	case "emulator":
		return tx("没找到。没有它就不能启动 Android 模拟器。")
	case "ffmpeg":
		return tx("没找到。装上后画面更流畅。")
	case "scrcpy":
		return tx("没找到。剪贴板和中文输入要用。")
	case "serve-sim":
		return tx("没找到。点击、滑动和输入要用。")
	}
	return tx("没找到。请先安装 Xcode。")
}

func (s *Shell) pickAndroidSDK() {
	pick := s.PickFolder
	go func() {
		dir, err := pick()
		s.post(func() {
			u := &s.moreUI
			switch {
			case err != nil:
				u.emulatorErr = describe(err)
			case dir == "":
			case !emulator.ValidAndroidSDK(dir):
				u.emulatorErr = tx("这个文件夹里没有 platform-tools/adb，请选 Android SDK 的文件夹。")
			default:
				s.updateMore(func(o *app.MoreOptions) { o.Emulator.AndroidSDK = dir })
				s.readEmulator()
			}
		})
	}()
}

// 电脑操作

func (s *Shell) computerSettingsShown() bool { return computeruse.Supported && !s.isRemote() }

func (s *Shell) readComputer(tool string) {
	u := &s.moreUI
	if u.computerBusy {
		return
	}
	u.computerRead, u.computerBusy, u.computerErr = true, true, ""
	run := runComputerTool
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var err error
		if tool != "" {
			_, err = run(ctx, tool)
		}
		var r computeruse.Result
		if err == nil {
			r, err = run(ctx, "list_apps")
		}
		s.post(func() {
			u.computerBusy = false
			if err != nil {
				u.computerErr = describe(err)
				return
			}
			u.computerState = r
		})
	}()
}

func (s *Shell) computerSettings(c *ui.Context, pal *palette) {
	u := &s.moreUI
	on := !s.more().ComputerOff
	summary := ""
	if !on {
		summary = tx("已关闭")
	}
	s.collapsibleGroup(c, pal, "other:computer", tx("电脑操作"), summary, false, func() {
		settingToggle(c, pal, tx("允许使用电脑操作"), tx("允许使用电脑操作"), tx("关闭后所有工作区都不能让 Agent 看或点别的应用，已经开启的会立即停止。"), on, func(on bool) {
			s.updateMore(func(o *app.MoreOptions) { o.ComputerOff = !on })
			if !on {
				s.mcp.computer = nil
			}
		})
		if !on || runtime.GOOS != "darwin" {
			return
		}
		if !u.computerRead {
			s.readComputer("")
		}
		permission := func(key, label, hint, tool string, ok bool) {
			prefRowKey(c, pal, key, label, hint, func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					switch {
					case u.computerBusy:
						ui.Spinner(c)
					case u.computerErr != "":
						ui.Text(c, u.computerErr).FontSize(12).TextColor(c.Theme().Danger).Wrap().MinWidth(0)
					case ok:
						ui.Text(c, tx("已授权")).FontSize(12).TextColor(pal.done)
					default:
						if smallButton(c, btnSecondary, tx("请求权限")).Key(key).Label(label + " " + tx("请求权限")).Clicked() {
							s.readComputer(tool)
						}
					}
					if !u.computerBusy && !ok && smallButton(c, btnGhost, tx("重新检查")).Key(key+":again").Clicked() {
						s.readComputer("")
					}
				})
			})
		}
		permission("computer:accessibility", tx("辅助功能权限"), tx("点击和输入要用。"), "request_accessibility", u.computerState.Accessibility)
		permission("computer:screen", tx("屏幕录制权限"), tx("看应用窗口要用。"), "request_screenshots", u.computerState.Screenshots)
	})
}

// 执行者

// agentPref is p with the choices for all agents where it has none.
func (s *Shell) agentPref(p agents.Preferences) agents.Preferences {
	o := s.more()
	if p.Surface == "" {
		p.Surface = o.AgentSurface
	}
	p.AutoUpdate = p.AutoUpdate || o.AgentAutoUpdate
	return p
}

// agentReport is r as agentPref has it.
func (s *Shell) agentReport(r *agents.Report) *agents.Report {
	if r == nil {
		return nil
	}
	out := *r
	out.Agents = slices.Clone(r.Agents)
	for i := range out.Agents {
		out.Agents[i].Pref = s.agentPref(out.Agents[i].Pref)
	}
	return &out
}

func (s *Shell) allAgentsSettings(c *ui.Context, pal *palette) {
	if s.App == nil || s.isRemote() {
		return
	}
	o := s.more()
	settingsGroup(c, pal, tx("所有执行者"), func() {
		prefRow(c, pal, tx("新会话打开为"), tx("没单独设过的执行者按这个来。不支持对话的总是用终端。"), func() {
			i := 0
			if o.AgentSurface == "terminal" {
				i = 1
			}
			if segmentPick(c, pal, "agent-surface", tx("新会话打开为"), &i, tx("对话"), tx("终端")) {
				v := []string{"", "terminal"}[i]
				s.updateMore(func(o *app.MoreOptions) { o.AgentSurface = v })
			}
		})
		settingToggle(c, pal, tx("自动更新执行者"), tx("自动更新执行者"), tx("有新版本且没在使用时自动更新。关闭后，单独打开过自动更新的仍会更新。"), o.AgentAutoUpdate, func(on bool) {
			s.updateMore(func(o *app.MoreOptions) { o.AgentAutoUpdate = on })
			if on {
				s.autoUpdateAgent()
			}
		})
	})
}

// Claude 缓存倒计时

var cacheTimers = []int{0, 5, 60}

// turnEnded notes when Claude last used what it has cached.
func (s *Shell) turnEnded(tk *taskView) {
	if agentOfTask(tk) != termsess.Claude {
		return
	}
	if s.turnEnds == nil {
		s.turnEnds = map[string]time.Time{}
	}
	now := s.nowTime()
	for id, at := range s.turnEnds {
		if now.Sub(at) > 2*time.Hour {
			delete(s.turnEnds, id)
		}
	}
	s.turnEnds[tk.meta.ID] = now
}

func agentOfTask(tk *taskView) string {
	if tk.isTerminal() {
		return tk.meta.Terminal.Program
	}
	return agentOfKind(tk.meta.RuntimeKind())
}

// cacheLeft is how long the task on screen can go on before Claude has to
// read its whole conversation again; ok is false when there is nothing to
// count.
func (s *Shell) cacheLeft() (left time.Duration, ok bool) {
	lasts := time.Duration(s.more().CacheTimer) * time.Minute
	v := s.views[s.curWS]
	if lasts <= 0 || s.isRemote() || v == nil || s.page != pageWS+s.curWS {
		return 0, false
	}
	tk := v.tasks[v.current]
	if tk == nil || tk.session != nil && tk.session.Running() {
		return 0, false
	}
	at, ok := s.turnEnds[tk.meta.ID]
	if !ok {
		return 0, false
	}
	return max(0, lasts-s.nowTime().Sub(at)), true
}

func (s *Shell) cacheBarLabel() (string, bool) {
	left, ok := s.cacheLeft()
	if !ok {
		return "", false
	}
	if left == 0 {
		return tx("缓存已过期"), true
	}
	sec := int(left.Round(time.Second) / time.Second)
	return tx("缓存 ") + strconv.Itoa(sec/60) + ":" + strings.Repeat("0", 1-min(sec%60/10, 1)) + strconv.Itoa(sec%60), true
}

func (s *Shell) cacheTimerRow(c *ui.Context, pal *palette) {
	if s.isRemote() {
		return
	}
	ids, names := []string{}, []string{tx("不显示"), tx("5 分钟"), tx("1 小时")}
	for _, m := range cacheTimers {
		ids = append(ids, strconv.Itoa(m))
	}
	settingSelect(c, pal, tx("Claude 缓存倒计时"), tx("Claude 停下后，这段时间内继续对话更省额度。按你的套餐选择缓存时长，剩余时间显示在状态栏。"), strconv.Itoa(s.more().CacheTimer), ids, names, func(id string) {
		m, _ := strconv.Atoi(id)
		s.updateMore(func(o *app.MoreOptions) { o.CacheTimer = m })
	})
}

// 快速配对

// pairingAddressRows choose what this computer's pairing codes say about
// where it is.
func (s *Shell) pairingAddressRows(c *ui.Context, pal *palette, m *mesh.Manager) {
	o, u := s.more(), &s.moreUI
	set := func(change func(*app.MoreOptions)) {
		s.updateMore(change)
		// The next code may be asked for before the file is written, and one
		// on screen says the old place.
		next := s.more()
		_ = m.SetPairing(next.PairInterface, next.PairAddress)
		s.remote.pairCode, s.remote.pairQR = "", nil
	}
	ids, names := []string{""}, []string{tx("全部")}
	for _, i := range u.pairInterfaces {
		ids, names = append(ids, i.Name), append(names, i.Name+" · "+i.Addr)
	}
	if o.PairInterface != "" && !slices.Contains(ids, o.PairInterface) {
		ids, names = append(ids, o.PairInterface), append(names, o.PairInterface+tx("（现在不可用）"))
	}
	settingSelect(c, pal, tx("配对码里的网络"), tx("电脑同时连着几个网络时，可以只给其中一个的地址。选的网络没连上时给全部。"), o.PairInterface, ids, names, func(id string) {
		set(func(o *app.MoreOptions) { o.PairInterface = id })
	})
	if !u.pairRead {
		u.pairRead, u.pairAddress = true, o.PairAddress
		u.pairInterfaces = mesh.PairingInterfaces()
	}
	prefRow(c, pal, tx("自定义地址"), tx("做了端口转发或有自己的域名时填写，会和其他地址一起放进配对码。不写端口就用本机的。"), func() {
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				textField(c, pal, &u.pairAddress, btnS, true).Label(tx("自定义地址")).Placeholder("home.example.com:7443").Grow(1)
				if smallButton(c, btnSecondary, tx("保存地址")).Clicked() {
					address, err := mesh.PairAddress(u.pairAddress)
					if err != nil {
						u.pairErr, u.pairDone = describe(err), ""
					} else {
						u.pairAddress, u.pairErr = address, ""
						u.pairDone = tx("已保存，请重新生成配对码。")
						set(func(o *app.MoreOptions) { o.PairAddress = address })
					}
				}
			})
			if u.pairErr != "" {
				ui.Text(c, u.pairErr).FontSize(12).TextColor(c.Theme().Danger)
			} else if u.pairDone != "" {
				ui.Text(c, u.pairDone).FontSize(12).TextColor(pal.subtle)
			}
		})
	})
}
