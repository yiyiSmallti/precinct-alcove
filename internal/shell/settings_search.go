package shell

import (
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// settingTrace, when set by a test, sees the rows and groups settings draws
// and the targets a jump highlights.
var settingTrace func(event, key, label string)

func traceSetting(event, key, label string) {
	if settingTrace != nil {
		settingTrace(event, key, label)
	}
}

const tabShortcuts = 7

// settingIndex adds one row or group of a settings page to the search: fold
// is the collapsible group it is in ("" for none), target what the jump
// highlights (a group's key, or a row's label).
type settingIndex func(fold, target, title, keywords string)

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
		traceSetting("reveal", id, "")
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
	if tab == tabUsage {
		s.cli.page = 0 // where the rows below are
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
	pageAliases := []string{
		"appearance theme look",
		"models services providers credentials",
		"executors runtimes agents",
		"general other",
		"devices remote hosts",
		"usage tokens",
		"notifications alerts",
		"shortcuts keybindings keyboard",
		"terminal shell",
		"chat conversation composer",
		"browser web",
		"workspace worktree git project issue",
	}
	for i, t := range tabs {
		add(i, "", "", t.label, strings.TrimSpace(t.about+" "+pageAliases[i]))
	}
	row := func(tab int, fold, title, keywords string) { add(tab, fold, title, title, keywords) }

	// 外观
	row(tabLook, "", tx("模式"), "主题 跟随系统 深色 浅色 暗色 dark light theme mode")
	row(tabLook, "", tx("主题色"), "强调色 自定义 颜色 accent color")
	row(tabLook, "", tx("浅色主题"), "主题 浅色 light theme")
	row(tabLook, "", tx("深色主题"), "主题 深色 暗色 dark theme")
	row(tabLook, "", tx("导入与导出"), "主题 导入 导出 导入主题 导出主题 JSON VS Code Warp import export theme")
	row(tabLook, "", tx("界面语言"), "语言 简体中文 English 跟随系统 language locale interface")
	row(tabLook, "", tx("界面大小"), "显示 缩放 字号 zoom size")
	row(tabLook, "", tx("界面密度"), "显示 紧凑 标准 宽松 density compact roomy")
	row(tabLook, "", tx("窗口材质"), "显示 透明 毛玻璃 不透明 material vibrancy window")
	row(tabLook, "", tx("减少动效"), "显示 动画 动效 动态效果 motion animation reduce")
	row(tabLook, "", tx("实时预览"), "字体与动效 预览 主题 外观 preview")
	add(tabLook, "look:more", "look:more", tx("字体与动效"), "字体 动效 代码字体 字体与动效 font typography")
	row(tabLook, "look:more", tx("代码字体"), "字体与动效 等宽 font mono code")
	row(tabLook, "look:more", tx("界面字体"), "字体 界面 font ui")
	row(tabLook, "look:more", tx("聊天字体"), "字体 聊天 font chat")
	row(tabLook, "look:more", tx("编辑器字体"), "字体 编辑器 font editor")
	row(tabLook, "look:more", tx("聊天字号"), "字体与动效 字号 聊天 字体大小 font size chat")
	row(tabLook, "look:more", tx("聊天行高"), "字体与动效 行高 聊天 line height chat")
	row(tabLook, "look:more", tx("编辑器主题（浅色）"), "字体与动效 编辑器 主题 浅色 editor theme light")
	row(tabLook, "look:more", tx("编辑器主题（深色）"), "字体与动效 编辑器 主题 深色 editor theme dark")
	add(tabTerminalPage, "look:terminal", "look:terminal", tx("终端"), "终端 主题 字体 光标 Shell terminal")
	row(tabTerminalPage, "look:terminal", tx("终端主题"), "终端 主题 配色 terminal theme")
	row(tabTerminalPage, "look:terminal", tx("配色预览"), "终端 预览 配色 preview")
	row(tabTerminalPage, "look:terminal", tx("逐色覆盖"), "终端 颜色 覆盖 配色 color override")
	if s.terminalPrefs.pick != nil {
		row(tabTerminalPage, "look:terminal", tx("导入配置或主题"), "终端 导入 配置 主题 Ghostty Kitty Warp import theme")
	}
	row(tabTerminalPage, "look:terminal", tx("终端字体"), "终端 字体 font")
	row(tabTerminalPage, "look:terminal", tx("终端字号"), "终端 字号 字体大小 font size")
	row(tabTerminalPage, "look:terminal", tx("行高"), "终端 行高 line height")
	row(tabTerminalPage, "look:terminal", tx("回滚行数"), "终端 回滚 行数 scrollback")
	row(tabTerminalPage, "look:terminal", tx("光标"), "终端 光标 cursor")
	row(tabTerminalPage, "look:terminal", tx("光标闪烁"), "终端 光标 闪烁 blink")
	row(tabTerminalPage, "look:terminal", tx("选中即复制"), "终端 复制 选中 copy")
	if runtime.GOOS == "darwin" {
		row(tabTerminalPage, "look:terminal", tx("Option 作 Alt"), "终端 Option Alt 按键 key")
	}
	row(tabTerminalPage, "look:terminal", tx("默认 Shell"), "终端 Shell 命令 shell")

	// 模型服务
	add(tabModel, "model:add", "model:add", tx("添加服务"), "服务商 模型凭据 API 密钥 接口地址 协议 自定义 key provider")
	if !s.isRemote() && s.cloisterMember.joined() {
		row(tabModel, "", tx("组织模型"), "内部级 组织服务 组织模型 organization")
	}
	if len(s.creds) > 0 {
		row(tabModel, "", tx("已连接的服务"), "默认模型 凭据 模型服务")
		row(tabModel, "model:advanced", tx("后台活用的模型"), "工具模型 高级设置 后台 background tool model")
	}
	add(tabModel, "model:websearch", "model:websearch", tx("联网搜索"), "联网搜索 web search 搜索")
	add(tabModel, "model:websearch", "model:websearch:kind", tx("搜索方式"), "联网搜索 搜索用的模型 API 密钥 接口地址 web search")
	switch s.settings.WebSearch.Kind {
	case app.SearchModel:
		add(tabModel, "model:websearch", "model:websearch:model", tx("搜索用的模型"), "联网搜索 模型 model")
	case "":
	default:
		add(tabModel, "model:websearch", "model:websearch:key", tx("API 密钥"), "联网搜索 key")
		add(tabModel, "model:websearch", "model:websearch:url", tx("接口地址"), "联网搜索 API URL")
	}
	add(tabModel, "model:advanced", "model:advanced", tx("高级设置"), "高级设置 自动压缩 压缩时机 思考强度样式 工具模型 advanced")
	row(tabModel, "model:advanced", tx("自动压缩"), "高级设置 上下文 自动 auto context compact compaction")
	if !s.isRemote() {
		row(tabModel, "model:advanced", tx("空闲时自动压缩"), "高级设置 上下文 自动压缩 空闲 auto compact compaction idle")
	}
	row(tabModel, "model:advanced", tx("压缩时机"), "高级设置 上下文 阈值 threshold")
	row(tabModel, "model:advanced", tx("思考强度样式"), "高级设置 推理 思考 环绕 流光 火星 effort thinking reasoning style")

	// 执行者
	row(tabAgents, "", tx("新任务默认用"), "默认执行者 默认 默认运行时 default executor runtime")
	add(tabAgents, "agents:task-defaults", "agents:task-defaults", tx("自动化默认用的执行者"), "自动化默认用 自动化 定时任务 默认执行者 automation default executor")
	row(tabAgents, "agents:task-defaults", s.agentName()+tx(" 派的任务"), "自动化默认执行者")
	row(tabAgents, "agents:task-defaults", tx("定时任务"), "自动化默认执行者 定时 schedule")
	if s.recovery.store != nil && !s.isRemote() {
		row(tabAgents, "", tx("中断后自动继续"), "回合恢复 中断 崩溃 断网 续跑 resume recovery")
		row(tabAgents, "", tx("用量重置后自动继续"), "回合恢复 用量 限额 重置 resume usage limit reset")
	}
	running := 0
	if s.isRemote() {
		running = len(s.remote.remoteRuntimes)
	} else if s.App != nil {
		running = len(s.App.RunningRuntimes())
	}
	if running > 0 {
		add(tabAgents, "agents:running", "agents:running", tx("正在运行的执行者"), "执行者 运行中 停止 runtime")
	}
	if !s.isRemote() && s.App != nil {
		row(tabAgents, "", tx("新会话打开为"), "执行者 默认 对话 终端 chat terminal default")
		row(tabAgents, "", tx("自动更新执行者"), "执行者 自动更新 auto update agents")
	}
	if !s.isRemote() {
		if s.daemon.manager != nil {
			add(tabAgents, "agents:terminal-daemon", "agents:terminal-daemon", tx("终端守护进程"), "终端 守护进程 后台终端 daemon terminal")
		}
		installable := s.agents.report == nil
		if report := s.agents.report; report != nil {
			for _, a := range report.Agents {
				fold := ""
				if _, hasPlugin := s.runtimePlugin(runtimeKindOf(a.ID)); !a.Installed() && !hasPlugin {
					fold = "agents:installable"
					installable = true
				}
				add(tabAgents, fold, "agent:"+a.ID, a.Title, "执行者 "+a.Vendor+" "+a.ID+" agent runtime")
			}
		}
		if installable {
			add(tabAgents, "agents:installable", "agents:installable", tx("可以安装"), "执行者 检测 安装 卸载 CLI agent")
		}
		if s.App != nil {
			row(tabAgents, "", tx("Git AI 动作"), "Git 提交 分支 PR 提示词 commit branch pull request prompt")
		}
	}

	// 通用
	row(tabOther, "", tx("新任务的默认权限"), "权限 审批 完全放行 permission")
	row(tabOther, "", tx("主 Bot 代审"), "授权 子代理 审批 bot review")
	row(tabOther, "", tx("记忆"), "bot memory 隔离 互通 只读")
	add(tabOther, "other:scheduler", "other:scheduler", tx("任务并发"), "并发 并发上限 单轮时长 调度 concurrency limit scheduler")
	row(tabOther, "other:scheduler", tx("全局"), "并发 并发上限 global concurrency")
	row(tabOther, "other:scheduler", tx("每台设备"), "并发 并发上限 device concurrency")
	row(tabOther, "other:scheduler", tx("每个工作区"), "并发 并发上限 workspace concurrency")
	row(tabOther, "other:scheduler", tx("每种执行者"), "并发 并发上限 executor runtime concurrency")
	row(tabOther, "other:scheduler", tx("每个 Bot"), "并发 并发上限 bot concurrency")
	row(tabOther, "other:scheduler", tx("单轮时长"), "并发 超时 时长 一轮 timeout turn")
	add(tabOther, "other:cli", "other:cli", tx("命令行与编排"), "命令行 编排 终端命令 技能 cli command line orchestration skill")
	row(tabOther, "other:cli", tx("alcove 命令"), "命令行 安装 PATH cli install")
	for _, h := range s.cliHosts {
		row(tabOther, "other:cli", h.Title, "命令行与编排 技能 安装 skill "+h.ID)
	}
	if !s.showsHost() && s.cliLimits.Workers != 0 {
		row(tabOther, "other:cli", tx("同时工作的执行者"), "编排 并发 上限 workers limit")
		row(tabOther, "other:cli", tx("执行者嵌套层数"), "编排 主控 层数 depth nesting")
		row(tabOther, "other:cli", tx("做完后自动关闭终端"), "编排 执行者 释放 关闭 auto release workers")
		row(tabOther, "other:cli", tx("主控可以替执行者审批"), "编排 主控 审批 权限 coordinator approve")
	}
	add(tabOther, "other:project-secrets", "other:project-secrets", tx("项目密钥"), "密钥 项目 环境变量 钥匙串 secret secrets project env keychain")
	row(tabOther, "other:project-secrets", tx("工作区"), "项目密钥 工作区 secret workspace")
	add(tabOther, "other:voice", "other:voice", tx("语音输入"), "语音 麦克风 录音 识别 转写 voice speech input microphone whisper")
	row(tabOther, "other:voice", tx("语音输入"), "语音 开关 麦克风 voice")
	if cfg := s.voice.cfg.Normalized(); cfg.Enabled {
		row(tabOther, "other:voice", tx("快捷键"), "语音 快捷键 shortcut")
		row(tabOther, "other:voice", tx("操作方式"), "语音 按住说话 点按 自动 voice mode")
		row(tabOther, "other:voice", tx("识别方式"), "语音 本机识别 OpenAI 引擎 voice engine")
		if cfg.Engine == speech.EngineOpenAI {
			row(tabOther, "other:voice", tx("转写接口"), "语音 转写 OpenAI 接口 API transcription")
		} else {
			row(tabOther, "other:voice", tx("识别程序"), "语音 识别 程序 whisper.cpp whisper")
			row(tabOther, "other:voice", tx("识别模型"), "语音 识别 模型 model")
			row(tabOther, "other:voice", tx("使用显卡加速"), "语音 显卡 GPU 加速 acceleration")
			if speech.WhisperServer(s.voice.form.engine) != "" {
				row(tabOther, "other:voice", tx("识别模型留在内存里"), "语音 模型 常驻 加载 内存 keep model loaded")
			}
		}
		row(tabOther, "other:voice", tx("说话的语言"), "语音 语言 language")
		row(tabOther, "other:voice", tx("麦克风"), "语音 麦克风 输入 microphone")
		row(tabOther, "other:voice", tx("没声音时停止"), "语音 静音 自动停止 silence")
		row(tabOther, "other:voice", tx("去掉语气词"), "语音 语气词 填充词 filler")
		row(tabOther, "other:voice", tx("词表"), "语音 词表 术语 vocabulary")
		row(tabOther, "other:voice", tx("提示工作区名"), "语音 工作区 名称 hint")
		row(tabOther, "other:voice", tx("AI 润色"), "语音 润色 AI 清理 polish cleanup")
	}
	if !s.isRemote() && s.App != nil && s.App.ChatLinks.Manager != nil {
		add(tabOther, "other:chatLinks", "other:chatLinks", tx("外部聊天"), "外部聊天 外部对话 Telegram Slack Discord 飞书 Webhook 聊天机器人 external chat connectors")
		row(tabOther, "other:chatLinks", tx("连接"), "外部聊天 添加连接 chat connection")
	}
	row(tabOther, "", tx("当前版本"), "检查更新 版本 check update version")
	if s.Updater != nil && s.Updater.Enabled() {
		row(tabOther, "", tx("更新渠道"), "更新 稳定版 预发布 update channel stable prerelease")
		row(tabOther, "", tx("更新方式"), "更新 自动下载 自动下载更新 仅提示 关闭 update mode auto automatic download notify off")
		if s.deviceSettings().EffectiveUpdateMode() != update.ModeOff {
			row(tabOther, "", tx("更新延迟"), "更新 延迟 天数 update delay")
		}
	}
	row(tabOther, "", tx("接受派来的任务"), "后台运行 远程设备 派任务 remote task")
	row(tabOther, "", tx("agent 互发消息"), "消息 信箱 提问 交接 mail message agents")
	row(tabOther, "", tx("防止睡眠"), "后台运行 不睡眠 sleep keep awake")
	add(tabOther, "other:editor", "other:editor", tx("编辑器"), "编辑器 代码 缩进 自动保存 格式化 editor")
	row(tabOther, "other:editor", tx("自动保存"), "编辑器 保存 editor autosave")
	if s.settings.Editor.AutoSave {
		row(tabOther, "other:editor", tx("自动保存延迟"), "编辑器 自动保存 延迟 editor autosave delay")
	}
	row(tabOther, "other:editor", tx("保存时格式化"), "编辑器 格式化 format save")
	if s.settings.Editor.FormatOnSave {
		row(tabOther, "other:editor", tx("自定义格式化命令"), "编辑器 格式化 命令 formatter command")
	}
	row(tabOther, "other:editor", tx("缩进方式"), "编辑器 缩进 空格 制表符 indent tab spaces")
	row(tabOther, "other:editor", tx("缩进宽度"), "编辑器 缩进 宽度 tab size indent")
	row(tabOther, "other:editor", tx("自动换行"), "编辑器 换行 word wrap")
	row(tabOther, "other:editor", tx("行尾符"), "编辑器 换行 LF CRLF EOL")
	row(tabOther, "other:editor", tx("末尾补齐换行"), "编辑器 换行 final newline")
	row(tabOther, "other:editor", tx("编辑器字号"), "编辑器 字号 字体大小 font size")
	row(tabOther, "other:editor", tx("Markdown 并排预览"), "编辑器 Markdown 预览 并排 preview split")
	if s.localFiles() {
		add(tabOther, "other:editors", "other:editors", tx("用…打开"), "用…打开 编辑器 外部编辑器 默认编辑器 open with editor VS Code")
	}
	add(tabOther, "other:soul", "other:soul", tx("身份与气质"), "助手 性格 身份 气质 人设 SOUL.md "+s.agentName())
	add(tabOther, "other:advanced", "other:advanced", tx("高级与诊断"), "高级 诊断 网络代理 更新源 会话层 诊断包 advanced diagnostics")
	row(tabOther, "other:advanced", tx("网络代理"), "高级与诊断 HTTP 代理 不走代理 proxy")
	if s.prefs.proxyDraft.mode == 1 || !s.prefs.proxyDraft.loaded && s.settings.NetworkProxy.Mode == "manual" {
		row(tabOther, "other:advanced", tx("HTTP 代理"), "代理地址 proxy")
		row(tabOther, "other:advanced", tx("不走代理"), "no proxy")
	}
	if !s.isRemote() {
		row(tabOther, "other:advanced", tx("只用 HTTP/1.1"), "高级与诊断 网络 兼容 代理 http2 http/1.1 compatibility")
	}
	row(tabOther, "other:advanced", tx("诊断包"), "高级与诊断 导出日志 diagnostics")
	if s.App != nil && s.App.DefaultScratchDir() != "" {
		row(tabOther, "other:advanced", tx("默认文件夹"), "目录 scratch")
	}
	for _, v := range s.activeLayerViews() {
		add(tabOther, "other:advanced", "layer:"+v.ws.ID, tx("会话层 · ")+s.wsName(v.ws), "会话层 占用 清理 空间 layers")
	}
	if s.Updater != nil && s.Updater.Enabled() {
		row(tabOther, "other:advanced", tx("更新源"), "下载镜像 更新 update source mirror")
	}
	add(tabOther, "other:guidance", "other:guidance", tx("引导、通知与反馈"), "引导 通知 反馈 新手引导 情境提示 guidance onboarding feedback tips")
	row(tabOther, "other:guidance", tx("桌面通知"), "通知 系统通知 引导 notification desktop")
	row(tabOther, "other:guidance", tx("情境提示"), "提示 引导 tips")
	if !s.isRemote() {
		row(tabOther, "other:guidance", tx("新手引导"), "引导 设置清单 向导 onboarding guide wizard")
	}
	row(tabOther, "other:guidance", tx("反馈"), "反馈 崩溃 问题 GitHub feedback crash")
	add(tabOther, "other:uninstall", "other:uninstall", tx("卸载与清理"), "卸载 清理 钩子 缓存 日志 uninstall cleanup")

	// 设备
	if s.App != nil && s.App.Mesh != nil {
		sshTitle := tx("SSH 主机")
		sshKeywords := "SSH 主机 WSL 远程主机 ssh remote host"
		if runtime.GOOS == "windows" {
			sshTitle += tx(" 与 WSL")
			sshKeywords = "SSH 主机 WSL 远程主机 ssh remote host"
		}
		add(tabDevices, "", sshTitle, sshTitle, sshKeywords)
		row(tabDevices, "", tx("可用主机"), "SSH 主机 WSL 读取主机列表 ssh hosts")
		if len(s.links.targets) > 0 && s.links.selected.Kind == "ssh" {
			add(tabDevices, "", "端口转发", tx("端口转发"), "SSH 主机 转发 端口 隧道 forward forwarding port tunnel")
		}
	}
	if s.App != nil && s.App.Mesh != nil && s.hostID == "" {
		row(tabDevices, "", tx("本机设备"), "本机 设备 名称 remote device")
		row(tabDevices, "", tx("设备名称"), "本机设备 device name")
		row(tabDevices, "", tx("允许远程控制本机"), "远程桌面 允许 控制 allow remote control")
		if !s.isRemote() {
			add(tabDevices, "", "网页客户端", tx("网页客户端"), "网页 浏览器 局域网 网页客户端 web client")
			row(tabDevices, "", tx("在本机和局域网提供网页"), "网页客户端 局域网 网页 web client LAN")
		}
		if runtime.GOOS == "darwin" {
			row(tabDevices, "", tx("远程桌面权限"), "屏幕录制 辅助功能 权限 remote desktop permission")
			row(tabDevices, "", tx("屏幕录制"), "远程桌面权限 屏幕 screen recording")
			row(tabDevices, "", tx("辅助功能"), "远程桌面权限 accessibility")
			row(tabDevices, "", tx("权限状态"), "远程桌面权限 重新检查 permission status")
		}
		row(tabDevices, "", tx("在外面连这台电脑"), "外网 打洞 远程访问 punch remote access")
		row(tabDevices, "", tx("通过 Alcove 服务从外网连接"), "外网连接 打洞 punch")
		row(tabDevices, "", tx("已信任设备"), "移除设备 信任设备 trusted devices")
		add(tabDevices, "devices:pair", "devices:pair", tx("快速配对"), "快速配对 配对码 pair")
		row(tabDevices, "devices:pair", tx("生成本机配对码"), "快速配对 配对码")
		row(tabDevices, "devices:pair", tx("配对码里的网络"), "快速配对 网络接口 网卡 局域网 network interface")
		row(tabDevices, "devices:pair", tx("自定义地址"), "快速配对 公网 域名 端口转发 custom address")
		row(tabDevices, "devices:pair", tx("配对另一台设备"), "快速配对 输入配对码")
		add(tabDevices, "devices:auth", "devices:auth", tx("账号绑定"), "登录 账户 账号 account login")
		if s.App.Mesh.AccountBinding() != nil {
			row(tabDevices, "devices:auth", tx("已绑定账号"), "账号绑定 登录 账户 account")
		} else {
			row(tabDevices, "devices:auth", tx("绑定账号"), "账号绑定 登录 账户 account login")
		}
		add(tabDevices, "devices:network", "devices:network", tx("网络高级设置"), "网络 高级设置 中继 打洞 relay network")
		row(tabDevices, "devices:network", tx("中继地址"), "网络高级设置 relay")
		if s.App.Mesh.PunchEnabled() {
			row(tabDevices, "devices:network", tx("协调服务地址"), "网络高级设置 打洞 signal")
		}
	}
	if s.usage.loaded && s.usage.report.Total.Total > 0 {
		row(tabUsage, "", tx("本月合计"), "用量 token usage")
		if len(s.usage.report.Days) > 0 {
			row(tabUsage, "", tx("按天的 token"), "用量 每天 usage")
		}
		if len(s.usage.report.Workspaces) > 0 {
			row(tabUsage, "", tx("按工作区排行"), "用量 工作区 usage")
		}
	}
	if s.App != nil && s.App.CLI != nil && !s.isRemote() {
		sub := func(page int, title, keywords string) {
			row(tabUsage, "", title, keywords)
			jump := out[len(out)-1].run
			out[len(out)-1].run = func() { jump(); s.cliOpen(page) }
		}
		for _, p := range []string{cliusage.Claude, cliusage.Codex} {
			sub(usageAccounts, p, "账号与额度 账号 登录 切换 限额 重置 account login quota limit "+p)
		}
		sub(usageAccounts, tx("自动换号"), "账号与额度 达到限额时 限额 切换账号 switch account limit")
		sub(usageBar, tx("底部状态栏"), "状态栏 显示 隐藏 额度 远程 任务数 status bar")
		sub(usageBar, tx("Claude 缓存倒计时"), "提示缓存 缓存 计时 过期 prompt cache timer")
		sub(usageBar, tx("本机防睡眠"), "防睡眠 不睡眠 始终 sleep keep awake")
	}

	// 通知
	cfg := s.notificationSettings()
	add(tabNotifications, "", "通知", tx("通知"), "通知 系统通知 提醒 notification")
	row(tabNotifications, "", tx("启用通知"), "通知 开关 启用 enable notifications")
	row(tabNotifications, "", tx("任务完成"), "通知 任务完成 开关 task complete")
	add(tabNotifications, "", "等你处理", tx("需要审批、回答提问或确认开工时通知。"), "通知 审批 提问 等你处理 开关 needs input approval")
	row(tabNotifications, "", tx("终端响铃"), "通知 终端 响铃 开关 terminal bell")
	add(tabNotifications, "", "显示与免打扰", tx("显示与免打扰"), "通知 免打扰 前台 focus do not disturb")
	row(tabNotifications, "", tx("应用在前台时不弹"), "通知 免打扰 前台 suppress when focused")
	if runtime.GOOS == "darwin" {
		add(tabNotifications, "", "Dock 角标计入等你处理", tx("系统通知、提示音与 Dock 角标"), "通知 Dock 角标 未读 等你处理 dock badge")
	}
	row(tabNotifications, "", tx("电脑与设备"), "通知 电脑 设备 computer devices")
	row(tabNotifications, "", tx("磁盘快满"), "通知 磁盘 空间 disk space low")
	row(tabNotifications, "", tx("后台浏览器标签过多"), "通知 浏览器 标签 内存 hidden browser tabs")
	if s.hostID == "" {
		row(tabNotifications, "", tx("聊天记录过大"), "通知 聊天记录 占用 空间 chat history size")
		row(tabNotifications, "", tx("设备上线和离线"), "通知 设备 上线 下线 离线 断开 device online offline")
	}
	add(tabNotifications, "", "声音与测试", tx("声音与测试"), "通知 声音 提示音 测试 sound test")
	row(tabNotifications, "", tx("提示音"), "通知 声音 提示音 sound")
	if app.UsesCustomNotificationSound(cfg.Sound) {
		row(tabNotifications, "", tx("音量"), "通知 提示音 音量 volume")
	}
	row(tabNotifications, "", tx("测试通知"), "通知 测试 发送测试通知 test notification")

	// 快捷键
	add(tabShortcuts, "", "窗口快捷键", tx("窗口快捷键"), "快捷键 键盘 shortcut keybinding")
	for _, d := range windowShortcuts {
		add(tabShortcuts, "", "shortcut:"+d.id, tx(d.title), "按键 录制 禁用 重置 shortcut keybinding "+d.id+" "+s.shortcutHint(d.id))
	}
	// Pages and sections that index themselves, each in its own file.
	for _, x := range []struct {
		tab  int
		rows func(*Shell, settingIndex)
	}{
		{tabTerminalPage, (*Shell).terminalSettingRows},
		{tabChatPage, (*Shell).chatSettingRows},
		{tabBrowserPage, (*Shell).browserSettingRows},
		{tabGitPage, (*Shell).gitSettingRows},
		{tabGitPage, (*Shell).projectSettingRows},
		{tabLook, (*Shell).interfaceSettingRows},
		{tabOther, (*Shell).editorExtraSettingRows},
		{tabOther, (*Shell).moreSettingRows},
	} {
		x.rows(s, func(fold, target, title, keywords string) { add(x.tab, fold, target, title, keywords) })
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
