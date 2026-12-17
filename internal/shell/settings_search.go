package shell

import (
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

const tabShortcuts = 7

type settingsFinder struct {
	query    string
	selected int
	target   string
	tab      int
	until    time.Time
	reveal   bool
	// The page's scroll. ScrollIntoView leaves a row below at the very foot,
	// where fadingPage hides a card it cuts, so the jump then moves the row
	// up to a third of the page: the next frame measures where it landed, the
	// one after scrolls.
	scroll                ui.ScrollState
	view                  ui.Rect
	placed, measure, move bool
	to                    float32
}

// The row helpers are shared by several pages. Scope the jump to this
// window's settings subtree, including rows in groups opened by the jump.
type settingJumpKey struct{}

func settingJump(c *ui.Context) **settingsFinder {
	return ui.Local(c.Root(), settingJumpKey{}, func() *settingsFinder { return nil })
}

func (s *Shell) beginSettingJump(c *ui.Context) {
	f := &s.finder
	if f.tab != s.prefs.tab {
		// Each page starts at its top.
		f.tab, f.target, f.scroll = s.prefs.tab, "", ui.ScrollState{}
	}
	if f.target != "" && !f.reveal && !c.Now().Before(f.until) {
		f.target = ""
	}
	*settingJump(c) = f
}

func (s *Shell) endSettingJump(c *ui.Context) {
	*settingJump(c) = nil
}

func revealSetting(c *ui.Context, pal *palette, e ui.Element, id string) {
	if f := *settingJump(c); f != nil && id != "" && f.target == id {
		if f.reveal {
			e.ScrollIntoView()
			f.until = c.Now().Add(1500 * time.Millisecond)
			f.reveal, f.placed = false, true
		} else if r := e.LayoutBounds(); f.measure && r.H > 0 {
			f.measure, f.move = false, true
			f.to = f.scroll.Y + r.Y - f.view.Y - f.view.H/3
		}
		if f.placed || f.measure || f.move {
			// A frame later, not a rebuild of this one: rows have no place
			// until they are laid out.
			c.After(time.Millisecond)
		}
		e.Background(pal.selected)
		c.After(f.until.Sub(c.Now()))
	}
}

// trackSetting lets a jump scroll the settings page shown in sc; elsewhere it
// does nothing.
func trackSetting(c *ui.Context, sc ui.Element) {
	f := *settingJump(c)
	if f == nil {
		return
	}
	// The same name may be on a group and a row in it: measuring waits for
	// the next frame, where the first of them comes first again.
	if f.placed {
		f.placed, f.measure = false, true
	}
	if f.move {
		f.move = false
		f.scroll.Y = max(0, min(f.to, f.scroll.MaxY))
	}
	sc.TrackScroll(&f.scroll)
	f.view = sc.LayoutBounds()
}

func (s *Shell) jumpSetting(tab int, fold, target string) {
	s.page, s.prefs.tab = PageSettings, tab
	if fold != "" {
		s.setSectionOpen(fold, true)
	}
	if tab == tabShortcuts {
		s.keys.query, s.keys.filter = "", 0
	}
	f := &s.finder
	if f.tab != tab {
		f.tab, f.scroll = tab, ui.ScrollState{}
	}
	f.query, f.selected = "", 0
	f.target, f.reveal = target, target != ""
	f.placed, f.measure, f.move = false, false, false
}

// Index the controls, never their values. A conditional field that isn't
// currently shown is discoverable by its parent without changing the setting.
func (s *Shell) settingCommands() []command {
	tabs := s.settingsTabs()
	var out []command
	add := func(tab int, fold, target, title, keywords string) {
		page := tabs[tab].label
		out = append(out, command{key: "pref:" + page + ":" + target, source: "setting", icon: settingsTabIcon(tab), title: title, alias: keywords, sub: tx("设置") + " › " + page, run: func() { s.jumpSetting(tab, fold, target) }})
	}
	for i, t := range tabs {
		add(i, "", "", t.label, t.about)
	}
	row := func(tab int, fold, title, keywords string) { add(tab, fold, title, title, keywords) }
	row(tabLook, "", tx("模式"), "主题 跟随系统 深色 浅色 暗色 dark light theme")
	row(tabLook, "", tx("主题色"), "强调色 自定义 颜色 accent color")
	row(tabLook, "", tx("界面大小"), "显示 缩放 字号 zoom")
	row(tabLook, "look:more", tx("代码字体"), "字体与动效 等宽 font mono")
	row(tabLook, "look:more", tx("预览"), "字体与动效 字体预览")
	add(tabModel, "model:add", "model:add", tx("添加服务"), "服务商 模型凭据 API 密钥 接口地址 协议 自定义 key provider")
	if !s.isRemote() && s.cloisterMember.joined() {
		row(tabModel, "", tx("组织模型"), "内部级 组织服务")
	}
	if len(s.creds) > 0 {
		row(tabModel, "", tx("已连接的服务"), "默认模型 凭据")
		row(tabModel, "model:advanced", tx("后台活用的模型"), "工具模型 高级设置")
	}
	add(tabModel, "model:websearch", "model:websearch:kind", tx("搜索方式"), "联网搜索 搜索用的模型 API 密钥 接口地址 web search")
	switch s.settings.WebSearch.Kind {
	case app.SearchModel:
		add(tabModel, "model:websearch", "model:websearch:model", tx("搜索用的模型"), "联网搜索")
	case "":
	default:
		add(tabModel, "model:websearch", "model:websearch:key", tx("API 密钥"), "联网搜索 key")
		add(tabModel, "model:websearch", "model:websearch:url", tx("接口地址"), "联网搜索 API")
	}
	row(tabModel, "model:advanced", tx("自动压缩"), "高级设置 上下文 context compact")
	row(tabModel, "model:advanced", tx("压缩时机"), "高级设置 上下文 阈值 threshold")
	row(tabModel, "model:advanced", tx("思考强度样式"), "高级设置 推理 环绕 流光 火星 effort")
	row(tabAgents, "", tx("新任务默认用"), "默认执行者 agent runtime")
	row(tabAgents, "agents:task-defaults", s.agentName()+tx(" 派的任务"), "自动化默认执行者")
	row(tabAgents, "agents:task-defaults", tx("定时任务"), "自动化默认执行者")
	running := 0
	if s.isRemote() {
		running = len(s.remote.remoteRuntimes)
	} else if s.App != nil {
		running = len(s.App.RunningRuntimes())
	}
	if running > 0 {
		add(tabAgents, "agents:running", "agents:running", tx("正在运行的执行者"), "执行者 运行中 停止 runtime")
	}
	if !s.isRemote() {
		installable := s.agents.report == nil
		if report := s.agents.report; report != nil {
			for _, a := range report.Agents {
				fold := ""
				if _, hasPlugin := s.runtimePlugin(runtimeKindOf(a.ID)); !a.Installed() && !hasPlugin {
					fold = "agents:installable"
					installable = true
				}
				add(tabAgents, fold, "agent:"+a.ID, a.Title, "执行者 "+a.Vendor+" "+a.ID)
			}
		}
		if installable {
			add(tabAgents, "agents:installable", "agents:installable", tx("可以安装"), "执行者 检测 安装 卸载 CLI agent")
		}
	}
	row(tabOther, "", tx("新任务的默认权限"), "权限 审批 完全放行 permission")
	row(tabOther, "", tx("主 Bot 代审"), "授权 子代理 审批")
	row(tabOther, "", tx("记忆"), "bot memory 隔离 互通 只读")
	row(tabOther, "", tx("当前版本"), "检查更新 update version")
	row(tabOther, "", tx("接受派来的任务"), "后台运行 远程设备")
	row(tabOther, "", tx("防止睡眠"), "后台运行 不睡眠 sleep")
	add(tabOther, "other:soul", "other:soul", tx("身份与气质"), "助手 性格 SOUL.md "+s.agentName())
	row(tabOther, "other:advanced", tx("网络代理"), "高级与诊断 HTTP 代理 不走代理 proxy")
	if s.prefs.proxyDraft.mode == 1 || !s.prefs.proxyDraft.loaded && s.settings.NetworkProxy.Mode == "manual" {
		row(tabOther, "other:advanced", tx("HTTP 代理"), "代理地址")
		row(tabOther, "other:advanced", tx("不走代理"), "no proxy")
	}
	row(tabOther, "other:advanced", tx("诊断包"), "高级与诊断 导出日志 diagnostics")
	if s.App != nil && s.App.DefaultScratchDir() != "" {
		row(tabOther, "other:advanced", tx("默认文件夹"), "目录 scratch")
	}
	for _, v := range s.activeLayerViews() {
		add(tabOther, "other:advanced", "layer:"+v.ws.ID, tx("会话层 · ")+s.wsName(v.ws), "会话层 占用 清理 空间 layers")
	}
	if s.Updater != nil && s.Updater.Enabled() {
		row(tabOther, "", tx("自动下载更新"), "update")
		row(tabOther, "other:advanced", tx("更新源"), "下载镜像")
	}
	if s.App != nil && s.App.Mesh != nil && s.hostID == "" {
		row(tabDevices, "", tx("设备名称"), "本机设备")
		row(tabDevices, "", tx("允许远程控制本机"), "远程桌面 remote")
		if runtime.GOOS == "darwin" {
			row(tabDevices, "", tx("屏幕录制"), "远程桌面权限")
			row(tabDevices, "", tx("辅助功能"), "远程桌面权限")
		}
		row(tabDevices, "", tx("已信任设备"), "移除设备")
		row(tabDevices, "", tx("通过 Alcove 服务从外网连接"), "外网连接 打洞")
		row(tabDevices, "devices:pair", tx("生成本机配对码"), "快速配对")
		row(tabDevices, "devices:pair", tx("配对另一台设备"), "快速配对 输入配对码")
		add(tabDevices, "devices:auth", "devices:auth", tx("账号绑定"), "登录 账户")
		row(tabDevices, "devices:network", tx("中继地址"), "网络高级设置 relay")
		if s.App.Mesh.PunchEnabled() {
			row(tabDevices, "devices:network", tx("协调服务地址"), "网络高级设置 打洞")
		}
	}
	if s.usage.loaded && s.usage.report.Total.Total > 0 {
		row(tabUsage, "", tx("本月合计"), "token")
		if len(s.usage.report.Days) > 0 {
			row(tabUsage, "", tx("按天的 token"), "用量")
		}
		if len(s.usage.report.Workspaces) > 0 {
			row(tabUsage, "", tx("按工作区排行"), "用量")
		}
	}
	for _, d := range windowShortcuts {
		add(tabShortcuts, "", "shortcut:"+d.id, tx(d.title), "按键 录制 禁用 重置 shortcut keybinding "+d.id+" "+s.shortcutHint(d.id))
	}
	return out
}

func (s *Shell) settingsSearch(c *ui.Context, pal *palette) bool {
	f := &s.finder
	var field ui.Element
	ui.Column(c).Padding(12, 8, 0).Children(func() {
		field = ui.SearchField(c.Key("settings-search"), &f.query).Placeholder(tx("搜索设置")).Label(tx("搜索设置"))
	})
	if strings.TrimSpace(f.query) == "" {
		return false
	}
	list := matchCommands(s.settingCommands(), f.query)
	move := field.Changed()
	if move {
		f.selected = 0
	}
	if field.Shortcut(0, ui.KeyDown) {
		f.selected++
		move = true
	}
	if field.Shortcut(0, ui.KeyUp) {
		f.selected--
		move = true
	}
	f.selected = max(0, min(f.selected, len(list)-1))
	if field.Submitted() && len(list) > 0 {
		list[f.selected].run()
		return true
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(8).Gap(2).Children(func() {
			if len(list) == 0 {
				ui.Text(c, tx("没有匹配的设置")).FontSize(13).TextColor(pal.subtle).Padding(8)
			}
			for i, item := range list {
				r := ui.Column(c).Key(item.key).Padding(8).Gap(4).Radius(radS).Focusable().Cursor(ui.CursorPointer).Label(tx("跳转到") + item.title)
				if i == f.selected {
					r.Background(pal.selected)
					if move {
						r.ScrollIntoView()
					}
				} else if r.Hovered() {
					r.Background(pal.hover)
				}
				r.Children(func() {
					ui.Text(c, item.title).SingleLine().Ellipsis("…").FontSize(13)
					ui.Text(c, item.sub).FontSize(11).TextColor(pal.subtle)
				})
				if r.Clicked() {
					item.run()
				}
			}
		})
	})
	return true
}
