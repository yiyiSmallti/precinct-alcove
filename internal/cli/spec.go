package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Command is one thing the alcove command does. The table below is all
// there is: help, agent-context and the parser read it, and the control
// service refuses what is not in it.
type Command struct {
	Path        []string
	Aliases     [][]string
	Summary     string
	Arg         string // its one positional argument
	ArgRequired bool
	Flags       []Flag
	Notes       []string
	Examples    []string
	// Destructive commands lose something for good; they need --yes.
	Destructive bool

	local   func(context.Context, *Env, Call) (any, error) // runs without Alcove
	window  bool                                           // asks for something to be shown
	waits   bool                                           // may take long
	list    string                                         // the result's rows, shown as a table of
	columns []string                                       // "field=heading"
	text    string                                         // the result's field that is the answer
}

// Flag is an option. Value names what it takes; "" is a switch. File lets
// the text come from --<name>-file, or stdin with "-".
type Flag struct {
	Name, Value, Help string
	Required, File    bool
}

func (c *Command) flag(name string) (f *Flag, fromFile bool) {
	for i := range c.Flags {
		if f := &c.Flags[i]; f.Name == name {
			return f, false
		} else if f.File && f.Name+"-file" == name {
			return f, true
		}
	}
	if name == "retry-request" {
		return &Flag{Name: name, Value: "id"}, false
	}
	return nil, false
}

// Usage is the command line.
func (c *Command) Usage() string {
	var b strings.Builder
	b.WriteString("用法：alcove " + strings.Join(c.Path, " "))
	if c.Arg != "" {
		if c.ArgRequired {
			fmt.Fprintf(&b, " <%s>", c.Arg)
		} else {
			fmt.Fprintf(&b, " [<%s>]", c.Arg)
		}
	}
	for _, f := range c.Flags {
		s := "--" + f.Name
		if f.Value != "" {
			s += " <" + f.Value + ">"
		}
		if !f.Required {
			s = "[" + s + "]"
		}
		b.WriteString(" " + s)
	}
	return b.String() + " [--json]"
}

// Help is the command's --help.
func (c *Command) Help() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n%s\n", c.Summary, c.Usage())
	if len(c.Flags) > 0 {
		b.WriteString("\n选项：\n")
		for _, f := range c.Flags {
			name := "--" + f.Name
			if f.Value != "" {
				name += " <" + f.Value + ">"
			}
			help := f.Help
			if f.File {
				help += "（也可用 --" + f.Name + "-file <路径>，或写 - 从标准输入读）"
			}
			fmt.Fprintf(&b, "  %s%s%s\n", name, strings.Repeat(" ", max(2, 30-width(name))), help)
		}
	}
	if len(c.Aliases) > 0 {
		var names []string
		for _, a := range c.Aliases {
			names = append(names, "alcove "+strings.Join(a, " "))
		}
		b.WriteString("\n也可以写成：" + strings.Join(names, "、") + "\n")
	}
	for i, n := range c.Notes {
		if i == 0 {
			b.WriteString("\n说明：\n")
		}
		b.WriteString("  - " + n + "\n")
	}
	for i, x := range c.Examples {
		if i == 0 {
			b.WriteString("\n例子：\n")
		}
		b.WriteString("  " + x + "\n")
	}
	return b.String()
}

// help lists the commands whose path starts with words.
func help(words []string) (any, *Command, error) {
	var b strings.Builder
	n := 0
	if len(words) == 0 {
		b.WriteString("alcove：在命令行里操作正在运行的 Alcove，也供 agent 使用。\n\n用法：alcove <命令> [选项]\n\n")
	}
	for i := range Commands {
		c := &Commands[i]
		if len(c.Path) < len(words) || !slices.Equal(c.Path[:len(words)], words) {
			continue
		}
		n++
		name := strings.Join(c.Path, " ")
		fmt.Fprintf(&b, "  %s%s%s\n", name, strings.Repeat(" ", max(2, 34-width(name))), c.Summary)
	}
	if n == 0 {
		return nil, nil, usageError("没有命令「%s」。用 alcove --help 查看全部命令", strings.Join(words, " "))
	}
	b.WriteString("\n所有命令都支持 --json。用 alcove <命令> --help 查看选项，alcove agent-context --json 输出机器可读的完整规格。\n")
	return b.String(), nil, nil
}

// contextFlag and contextCommand are agent-context's shape.
type contextFlag struct {
	Name        string `json:"name"`
	Value       string `json:"value,omitempty"`
	Required    bool   `json:"required,omitempty"`
	FileVariant string `json:"fileVariant,omitempty"`
	Description string `json:"description,omitempty"`
}

type contextCommand struct {
	Command      string        `json:"command"`
	Path         []string      `json:"path"`
	Aliases      [][]string    `json:"aliases"`
	ArgumentMode string        `json:"argumentMode"`
	Summary      string        `json:"summary"`
	Usage        string        `json:"usage"`
	Flags        []contextFlag `json:"flags"`
	Positional   []string      `json:"positionalArgs"`
	Destructive  bool          `json:"destructive,omitempty"`
	Examples     []string      `json:"examples"`
	Notes        []string      `json:"notes"`
}

// AgentContext is every command as data, for agents and tools.
func AgentContext() any {
	list := make([]contextCommand, 0, len(Commands))
	for _, c := range Commands {
		cc := contextCommand{Command: "alcove " + strings.Join(c.Path, " "), Path: c.Path, Aliases: orEmpty(c.Aliases), ArgumentMode: "flags", Summary: c.Summary,
			Usage: strings.TrimPrefix(c.Usage(), "用法："), Positional: []string{}, Destructive: c.Destructive, Examples: orEmpty(c.Examples), Notes: orEmpty(c.Notes)}
		for _, f := range c.Flags {
			cf := contextFlag{Name: f.Name, Value: f.Value, Required: f.Required, Description: f.Help}
			if f.File {
				cf.FileVariant = f.Name + "-file"
			}
			cc.Flags = append(cc.Flags, cf)
		}
		cc.Flags = append(cc.Flags, contextFlag{Name: "json", Description: "输出 {ok, result} 或 {ok, error}"},
			contextFlag{Name: "retry-request", Value: "id", Description: "重发连接中断的那次请求，不会重复执行"})
		if c.Arg != "" {
			cc.Positional = append(cc.Positional, c.Arg)
		}
		list = append(list, cc)
	}
	slices.SortFunc(list, func(a, b contextCommand) int { return strings.Compare(a.Command, b.Command) })
	return map[string]any{"schemaVersion": 1, "commandCount": len(list), "commands": list}
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Flags more than one command takes.
var (
	fWorkspace = Flag{Name: "workspace", Value: "id|名称|路径", Help: "工作区；不写就是当前目录所在的那个"}
	fYes       = Flag{Name: "yes", Help: "确认执行"}
	fTimeout   = Flag{Name: "timeout-ms", Value: "毫秒", Help: "最多等多久"}
	fFrom      = Flag{Name: "from", Value: "地址", Help: "以谁的身份：dispatch:<派发 ID> 或 session:<会话 ID>；不写就按当前终端或目录判断"}
	fRun       = Flag{Name: "run", Value: "运行 ID", Help: "哪次编排运行；不写就是当前绑定的"}
	fDispatch  = Flag{Name: "dispatch", Value: "派发 ID", Help: "哪次派发", Required: true}
	fAgent     = Flag{Name: "agent", Value: "agent", Help: "index，或 claude、codex 等已安装的命令行 agent"}
)

func cmd(path, summary string) Command {
	return Command{Path: strings.Fields(path), Summary: summary}
}
func (c Command) flags(f ...Flag) Command { c.Flags = f; return c }
func (c Command) note(n ...string) Command {
	c.Notes = n
	return c
}
func (c Command) eg(x ...string) Command { c.Examples = x; return c }
func (c Command) arg(name string, required bool) Command {
	c.Arg, c.ArgRequired = name, required
	return c
}
func (c Command) alias(paths ...string) Command {
	for _, p := range paths {
		c.Aliases = append(c.Aliases, strings.Fields(p))
	}
	return c
}
func (c Command) rows(list string, columns ...string) Command {
	c.list, c.columns = list, columns
	return c
}
func (c Command) prints(field string) Command { c.text = field; return c }
func (c Command) long() Command               { c.waits = true; return c }
func (c Command) shows() Command              { c.window = true; return c }
func (c Command) destroys() Command {
	c.Destructive = true
	c.Flags = append(c.Flags, fYes)
	return c
}
func (c Command) here(fn func(context.Context, *Env, Call) (any, error)) Command {
	c.local = fn
	return c
}

// Commands is the whole command line. It is filled in by init: some of its
// own commands read it.
var Commands []Command

func init() {
	Commands = slices.Concat(appCommands(), workCommands(), orchestrationCommands(), toolCommands())
}

func appCommands() []Command {
	return []Command{
		cmd("status", "查看 Alcove 是否在运行、命令是谁在用").here(localStatus).eg("alcove status --json"),
		cmd("open", "启动 Alcove，或在窗口里打开一个工作区").arg("工作区", false).
			flags(Flag{Name: "task", Value: "会话 ID", Help: "打开这个会话"}).here(localOpen).shows().
			note("不带参数时启动 Alcove，已经在运行就把窗口调出来。", "会打扰正在看窗口的用户：agent 只在 Alcove 没运行或用户要求时用。").
			eg("alcove open", "alcove open 我的项目", "alcove open --task chat-1a2b3c"),
		cmd("file open", "在 Alcove 窗口里预览一个文件").arg("路径", true).flags(fWorkspace).shows().eg("alcove file open docs/report.md"),
	}
}

func workCommands() []Command {
	worktreeFlag := Flag{Name: "worktree", Value: "ID|分支|路径|current", Help: "哪个工作树"}
	return []Command{
		cmd("workspace list", "列出工作区").rows("workspaces", "id=ID", "name=名称", "dir=文件夹"),
		cmd("workspace current", "当前目录属于哪个工作区"),
		cmd("workspace create", "把一个文件夹添加为工作区").flags(
			Flag{Name: "dir", Value: "路径", Help: "文件夹；不写就是当前目录"}, Flag{Name: "name", Value: "名称", Help: "显示的名称"}).alias("workspace add"),
		cmd("workspace rename", "给工作区改名").flags(fWorkspace, Flag{Name: "name", Value: "名称", Help: "新名称", Required: true}),
		cmd("workspace remove", "从 Alcove 移除工作区").flags(fWorkspace).destroys().alias("workspace rm").
			note("只从列表移除并停掉它的会话，文件夹留在磁盘上。"),

		cmd("worktree list", "列出任务用的独立工作树").flags(fWorkspace).rows("worktrees", "id=ID", "branch=分支", "path=路径", "state=状态"),
		cmd("worktree current", "当前目录在哪个工作树里"),
		cmd("worktree show", "查看一个工作树，含未提交和未合并的改动").flags(worktreeFlag),
		cmd("worktree create", "建一个独立工作树，需要时让 agent 在里面开工").flags(
			Flag{Name: "name", Value: "名称", Help: "用作分支名 alcove/<名称>", Required: true},
			Flag{Name: "base-branch", Value: "分支", Help: "从哪里分出；不写就是当前提交"}, fWorkspace, fAgent,
			Flag{Name: "prompt", Value: "文字", Help: "交给 agent 的第一句话", File: true}).
			eg("alcove worktree create --name fix-login --agent claude --prompt \"修好登录页的报错\" --json"),
		cmd("worktree remove", "删掉一个工作树和它的会话").flags(worktreeFlag, Flag{Name: "force", Help: "连没提交、没合并的改动一起丢掉"}).destroys().alias("worktree rm", "worktree delete").
			note("有没提交或没合并的改动时会拒绝，除非加 --force。", "不能用 current，要写明是哪个。"),

		cmd("task list", "列出会话").flags(fWorkspace, Flag{Name: "all", Help: "所有工作区"}, Flag{Name: "limit", Value: "个数", Help: "默认 50"}).
			rows("tasks", "id=ID", "state=状态", "agent=执行者", "workspaceName=工作区", "title=标题"),
		cmd("task create", "开一个新会话并发出第一句话").flags(
			Flag{Name: "prompt", Value: "文字", Help: "第一句话", Required: true, File: true}, fAgent, fWorkspace,
			Flag{Name: "title", Value: "标题", Help: "不写就从第一句话取"},
			Flag{Name: "worktree", Value: "current|new", Help: "new 会先建独立工作树"},
			Flag{Name: "name", Value: "名称", Help: "新工作树的分支名"}, Flag{Name: "base-branch", Value: "分支", Help: "新工作树从哪里分出"},
			Flag{Name: "model", Value: "模型", Help: "用哪个模型，可选值见 agent models"}, Flag{Name: "effort", Value: "强度", Help: "推理强度，要和 --model 一起写"},
			Flag{Name: "permission", Value: "权限", Help: "Index 会话的权限，只能比默认更严"}).
			note("交出去就不管了用这个；要它汇报结果用 orchestration worker-start。"),
		cmd("task read", "读会话内容").flags(Flag{Name: "task", Value: "会话 ID", Help: "哪个会话", Required: true},
			Flag{Name: "limit", Value: "条数", Help: "最近多少条，默认 20"}, Flag{Name: "tools", Help: "连工具调用一起显示"}).prints("text"),
		cmd("task send", "给会话发消息").flags(Flag{Name: "task", Value: "会话 ID", Help: "哪个会话", Required: true},
			Flag{Name: "text", Value: "文字", Help: "消息", Required: true, File: true}, Flag{Name: "steer", Help: "插到正在跑的这一轮里（只有 Index 会话支持）"}),
		cmd("task wait", "等会话停下来").flags(Flag{Name: "task", Value: "会话 ID", Help: "哪个会话", Required: true}, fTimeout).long().
			note("停下、退出或等用户处理时返回，state 说明是哪一种。默认最多等 10 分钟。"),
		cmd("task stop", "停掉会话正在跑的这一轮").flags(Flag{Name: "task", Value: "会话 ID", Help: "哪个会话", Required: true}),
		cmd("task note", "给自己所在的会话留一句进度").arg("一句话", true).flags(Flag{Name: "stage", Value: "阶段", Help: "现在在哪个阶段，例如 写测试，最多 20 字"}, fFrom).
			note("用户在侧栏和看板上看到最新的一句和时间；新的一句替换旧的，下一轮开始时清掉。", "最多 200 字，只写一行。在编排里做任务时，主控也看得到。").
			eg("alcove task note \"接口改完了，在补测试\" --stage 测试"),

		cmd("terminal list", "列出终端会话").flags(fWorkspace, Flag{Name: "all", Help: "连已经退出的也列出"}).
			rows("terminals", "id=ID", "state=状态", "program=程序", "workspaceName=工作区", "title=标题"),
		cmd("terminal open", "开一个终端会话").flags(Flag{Name: "program", Value: "程序", Help: "shell（默认）或 claude、codex 等"}, fWorkspace,
			Flag{Name: "title", Value: "标题", Help: "显示的名称"}, Flag{Name: "text", Value: "文字", Help: "开好后输入并回车", File: true}).alias("terminal create"),
		cmd("terminal read", "读终端屏幕上的文字").flags(Flag{Name: "terminal", Value: "ID", Help: "不写就是当前终端"}, Flag{Name: "lines", Value: "行数", Help: "最后多少行，默认 200"}).prints("text"),
		cmd("terminal send", "往终端里输入").flags(Flag{Name: "terminal", Value: "ID", Help: "不写就是当前终端"}, Flag{Name: "text", Value: "文字", Help: "要输入的内容", File: true},
			Flag{Name: "enter", Help: "输入后按回车"}, Flag{Name: "interrupt", Help: "先按 Ctrl+C"}).
			note("用于普通终端和开发服务器。给别的 agent 发消息用 orchestration send 或 task send。"),
		cmd("terminal wait", "等终端到达某个状态").flags(Flag{Name: "terminal", Value: "ID", Help: "哪个终端", Required: true},
			Flag{Name: "for", Value: "idle|exit", Help: "默认 idle：agent 停下来；exit：程序退出"}, fTimeout).long(),
		cmd("terminal close", "关掉终端里的程序").flags(Flag{Name: "terminal", Value: "ID", Help: "哪个终端", Required: true}).
			note("对话记录留着，agent 的会话以后可以接着开。"),

		cmd("agent list", "列出能用的执行者").rows("agents", "id=ID", "title=名称", "kind=运行方式", "default=默认"),
		cmd("agent models", "一个执行者能选的模型和推理强度").flags(Flag{Name: "agent", Value: "agent", Help: "哪个执行者", Required: true}),

		cmd("automations list", "列出自动化").rows("automations", "id=ID", "bot=Bot", "name=名称", "cron=时间", "paused=暂停", "next=下次"),
		cmd("automations create", "新建自动化").flags(Flag{Name: "name", Value: "名称", Help: "叫什么", Required: true},
			Flag{Name: "prompt", Value: "文字", Help: "每次做什么", Required: true, File: true}, Flag{Name: "cron", Value: "cron", Help: "什么时候，五段 cron", Required: true},
			Flag{Name: "bot", Value: "Bot", Help: "交给谁，不写就是 Index"}, fWorkspace, Flag{Name: "tz", Value: "时区", Help: "例如 Asia/Shanghai"}, Flag{Name: "paused", Help: "建好先不启用"}).
			eg("alcove automations create --name 日报 --cron \"0 18 * * 1-5\" --prompt \"总结今天的提交\""),
		cmd("automations pause", "暂停自动化").flags(automationID),
		cmd("automations resume", "恢复自动化").flags(automationID),
		cmd("automations run", "马上试跑一次").flags(automationID),
		cmd("automations remove", "删掉自动化").flags(automationID).destroys().alias("automations rm"),

		cmd("bot list", "列出 Bot").rows("bots", "id=ID", "name=名称", "status=状态", "homeName=设备", "signature=签名"),
		cmd("bot send", "给 Bot 发消息").flags(botID, Flag{Name: "text", Value: "文字", Help: "消息", Required: true, File: true}),
		cmd("bot read", "读和 Bot 的对话").flags(botID, Flag{Name: "limit", Value: "条数", Help: "最近多少条，默认 20"}).prints("text"),
		cmd("bot assign", "给 Bot 派一张卡片").flags(botID, Flag{Name: "title", Value: "标题", Help: "要做什么", Required: true},
			Flag{Name: "body", Value: "文字", Help: "细节", File: true}, fWorkspace),
	}
}

var (
	automationID = Flag{Name: "id", Value: "ID", Help: "哪个自动化", Required: true}
	botID        = Flag{Name: "bot", Value: "ID|名称", Help: "哪个 Bot", Required: true}
)

func orchestrationCommands() []Command {
	task := Flag{Name: "task", Value: "任务 ID", Help: "哪个任务", Required: true}
	dispatchRows := []string{"id=派发", "task=任务", "state=状态", "agent=执行者", "depth=层", "session=会话", "reason=原因", "title=标题"}
	return []Command{
		cmd("orchestration run-create", "新建一次编排运行，并由你来主控").flags(Flag{Name: "objective", Value: "文字", Help: "这次要达到什么", Required: true, File: true}, fWorkspace, fFrom),
		cmd("orchestration run-use", "接手一次已有的运行").flags(Flag{Name: "run", Value: "运行 ID", Help: "哪次运行", Required: true}, fFrom).
			note("之后它的消息都叫醒你，不再叫醒原来的主控。"),
		cmd("orchestration run-current", "当前绑定的运行").flags(fFrom),
		cmd("orchestration run-list", "列出运行").flags(Flag{Name: "all", Help: "连已结束的也列出"}).rows("runs", "id=ID", "state=状态", "coordinator=主控", "objective=目标"),
		cmd("orchestration run-show", "查看一次运行：任务、执行者、没答复的决策").flags(fRun, fFrom),
		cmd("orchestration run-close", "结束一次运行").flags(Flag{Name: "run", Value: "运行 ID", Help: "哪次运行", Required: true}, fFrom).destroys().
			note("停掉还在跑的执行者，丢弃没做的任务。对话、工作树和文件都留着。"),

		cmd("orchestration task-create", "往任务图里加一个任务").flags(Flag{Name: "spec", Value: "文字", Help: "任务说明，执行者看到的就是它", Required: true, File: true},
			Flag{Name: "title", Value: "标题", Help: "不写就从说明取"}, Flag{Name: "deps", Value: "任务 ID,…", Help: "要等哪些任务完成，逗号分隔或 JSON 数组"},
			Flag{Name: "parent", Value: "任务 ID", Help: "在看板上归到哪个任务下"}, fRun, fWorkspace, fFrom),
		cmd("orchestration task-list", "列出任务和状态").flags(Flag{Name: "ready", Help: "只看可以派发的"}, Flag{Name: "status", Value: "状态", Help: "pending、ready、dispatched、blocked、completed、failed、cancelled"},
			Flag{Name: "brief", Help: "不带任务说明"}, fRun, fFrom).rows("tasks", "id=ID", "status=状态", "deps=前置", "blockedBy=被挡住", "dispatch=派发", "title=标题"),
		cmd("orchestration task-update", "改任务状态，或留一句进度").flags(task, Flag{Name: "status", Value: "状态", Help: "ready、pending、blocked、failed 或 completed"},
			Flag{Name: "note", Value: "文字", Help: "进度，最多 500 字"}, Flag{Name: "result", Value: "文字", Help: "结果，会写给依赖它的任务", File: true}, fFrom).
			note("执行者只能留进度，结果用 worker_done 汇报。", "连续 3 次中途断掉的任务按失败处理，设回 ready 才能再派。"),
		cmd("orchestration task-depend", "让任务等另一些任务完成").flags(task, Flag{Name: "on", Value: "任务 ID,…", Help: "要等的任务，逗号分隔或 JSON 数组", Required: true}, fFrom).
			note("会成环的不加，返回 dependency_cycle。", "已经排队的派发也会等；执行者已经开工的任务不能再加。"),
		cmd("orchestration task-undepend", "不再让任务等某些任务").flags(task, Flag{Name: "on", Value: "任务 ID,…", Help: "不再等的任务，逗号分隔或 JSON 数组", Required: true}, fFrom).
			note("前置失败或取消时，去掉它就能接着做。决策门要答复，不能去掉。"),
		cmd("orchestration task-graph", "看任务的依赖图").flags(fRun, fFrom).prints("text"),

		cmd("orchestration worker-start", "派一个执行者做任务").flags(
			Flag{Name: "task", Value: "任务 ID", Help: "做哪个任务"}, Flag{Name: "spec", Value: "文字", Help: "直接写任务说明，会自动建任务；没有运行时也一起建", File: true},
			Flag{Name: "title", Value: "标题", Help: "配合 --spec"}, Flag{Name: "deps", Value: "任务 ID,…", Help: "配合 --spec"}, fAgent,
			Flag{Name: "model", Value: "模型", Help: "用哪个模型，可选值见 agent models"}, Flag{Name: "effort", Value: "强度", Help: "推理强度，要和 --model 一起写"},
			Flag{Name: "worktree", Value: "current|new|ID|分支|路径", Help: "默认 current：和你同一个文件夹；new：独立工作树"},
			Flag{Name: "name", Value: "名称", Help: "新工作树的分支名"}, Flag{Name: "base-branch", Value: "分支", Help: "新工作树从哪里分出"},
			Flag{Name: "permission", Value: "权限", Help: "Index 执行者的权限，只能比默认更严"}, Flag{Name: "keep-open", Help: "做完也不自动关终端"},
			Flag{Name: "retry-of", Value: "派发 ID", Help: "接替哪次已结束的派发；不写 --worktree 就沿用它的工作树设置"}, fWorkspace, fRun, fFrom).long().
			note("前置没完成或名额已满时先排队，之后自动开始，返回的 reason 说明在等什么。", "做完约 2 分钟后自动关掉终端；在独立工作树里的默认留着。",
				"几个执行者要同时改文件时，各用各的工作树。").
			eg("alcove orchestration worker-start --spec \"给 parser 补测试\" --agent codex --worktree new --name parser-tests --json"),
		cmd("orchestration worker-list", "列出执行者").flags(Flag{Name: "all", Help: "连已结束的也列出"}, fRun, fFrom).rows("workers", dispatchRows...),
		cmd("orchestration worker-show", "查看一个执行者").flags(fDispatch).alias("orchestration dispatch-show"),
		cmd("orchestration worker-read", "读执行者的会话").flags(fDispatch, Flag{Name: "limit", Value: "条数", Help: "最近多少条，默认 20"}, Flag{Name: "tools", Help: "连工具调用一起显示"}).prints("text"),
		cmd("orchestration worker-stop", "停掉执行者和它派出的执行者").flags(fDispatch).note("之后它的汇报不再算数，任务回到就绪。工作树和对话都留着。"),
		cmd("orchestration worker-approve", "允许执行者正在等审批的一次操作").flags(fDispatch, Flag{Name: "request", Value: "请求 ID", Help: "消息里给的那个", Required: true},
			Flag{Name: "reason", Value: "文字", Help: "为什么可以，用户会看到", Required: true}).note("用户在设置里打开「主控可以替执行者审批」后才能用，只管这一次。"),
		cmd("orchestration worker-deny", "拒绝执行者正在等审批的一次操作").flags(fDispatch, Flag{Name: "request", Value: "请求 ID", Help: "消息里给的那个", Required: true},
			Flag{Name: "reason", Value: "文字", Help: "为什么不行、该怎么做，执行者和用户都会看到", Required: true, File: true}).note("不用另外打开设置。执行者会收到理由，换个做法继续。"),
		cmd("orchestration worker-abandon", "不再认这次派发，但不碰它的程序").flags(fDispatch),
		cmd("orchestration worker-release", "马上关掉已结束执行者的终端").flags(fDispatch),
		cmd("orchestration worker-keep-open", "执行者做完也不自动关").flags(fDispatch, Flag{Name: "off", Help: "改回自动关"}).alias("orchestration worker-retain"),
		cmd("orchestration brief", "执行者收到的完整任务说明").flags(fDispatch).prints("text"),

		cmd("orchestration send", "发消息").flags(Flag{Name: "to", Value: "地址", Help: "dispatch:<ID>、run:<ID>、session:<ID>、bot:<名称>、@all 或 @idle；执行者不写就是发给主控"},
			Flag{Name: "type", Value: "类型", Help: "status（默认）、worker_done、escalation、handoff"},
			Flag{Name: "subject", Value: "文字", Help: "一句话", Required: true}, Flag{Name: "body", Value: "文字", Help: "正文", File: true},
			Flag{Name: "outcome", Value: "succeeded|failed", Help: "worker_done 必须写"}, Flag{Name: "priority", Value: "normal|high|urgent", Help: "默认 normal"},
			Flag{Name: "task-id", Value: "任务 ID", Help: "关于哪个任务"}, Flag{Name: "dispatch-id", Value: "派发 ID", Help: "worker_done 汇报的派发"},
			Flag{Name: "files-modified", Value: "路径,…", Help: "改了哪些文件"}, Flag{Name: "report-path", Value: "路径", Help: "报告文件"}, fRun, fFrom).
			note("对方空闲时会被叫醒，正忙时等它停下来再叫。", "执行者主动发的 status 只记录，不叫醒主控。", "给已经做完的执行者发消息，会重新打开它的会话。停掉或中断的收不到消息，要再派。"),
		cmd("orchestration check", "读自己的新消息").flags(Flag{Name: "wait", Help: "没有新消息就等着"}, fTimeout, Flag{Name: "peek", Help: "只看，不标为已读"},
			Flag{Name: "all", Help: "连读过的一起列出"}, Flag{Name: "types", Value: "类型,…", Help: "只要这些类型"}, fFrom).prints("text").long().
			note("会话或终端里的 agent 空闲时，有新消息会自动叫醒，不用一直等。从 Alcove 外面启动的 agent 叫不醒，要用 --wait。"),
		cmd("orchestration inbox", "列出一次运行里的全部消息").flags(Flag{Name: "limit", Value: "条数", Help: "默认 50"}, fRun, fFrom).
			rows("messages", "id=ID", "type=类型", "from=来自", "to=发给", "read=已读", "subject=主题"),
		cmd("orchestration ask", "问主控一个问题").flags(Flag{Name: "question", Value: "文字", Help: "问什么", File: true}, Flag{Name: "options", Value: "选项,…", Help: "可选的答案，逗号分隔或 JSON 数组"},
			Flag{Name: "wait", Help: "原地等答复，而不是结束这一轮等叫醒"}, Flag{Name: "resume", Value: "消息 ID", Help: "接着等之前问的那个"}, fTimeout, fFrom).long(),
		cmd("orchestration reply", "答复一条消息").flags(Flag{Name: "id", Value: "消息 ID", Help: "答复哪条", Required: true}, Flag{Name: "body", Value: "文字", Help: "答复内容", Required: true, File: true}, fFrom),

		cmd("orchestration gate-create", "给任务设一个决策门，答复前不能派发").flags(task, Flag{Name: "question", Value: "文字", Help: "要决定什么", Required: true, File: true},
			Flag{Name: "options", Value: "选项,…", Help: "可选的答案，逗号分隔或 JSON 数组"}, fFrom).note("用户会在 Alcove 的「待处理」里看到它，可以直接选。", "已经排队的派发也会等答复；执行者已经开工的任务不能再设。"),
		cmd("orchestration gate-resolve", "答复决策门").flags(Flag{Name: "id", Value: "决策门 ID", Help: "哪一个", Required: true}, Flag{Name: "resolution", Value: "文字", Help: "决定", Required: true, File: true}, fFrom),
		cmd("orchestration gate-list", "列出决策门").flags(Flag{Name: "all", Help: "连已答复的也列出"}, fRun, fFrom).rows("gates", "id=ID", "task=任务", "question=问题", "answer=答复"),
	}
}

func toolCommands() []Command {
	agentFlag := Flag{Name: "agent", Value: "agent,…", Help: "装给谁：" + strings.Join(skillAgentNames(), "、") + "；不写就是本机装过的"}
	return []Command{
		cmd("skills list", "列出随 Alcove 附带的技能").here(localSkillsList).rows("skills", "name=名称", "description=用途"),
		cmd("skills get", "打印技能的完整说明").arg("名称", true).here(localSkillsGet).prints("text"),
		cmd("skills install", "把附带的技能装进各个 agent").arg("名称", false).flags(agentFlag, Flag{Name: "yes", Help: "替换已有的同名技能，原来的会先备份"}).here(localSkillsInstall).
			rows("installed", "agent=agent", "skill=技能", "state=结果", "path=位置"),
		cmd("cli status", "alcove 命令装在哪里").here(localCLIStatus),
		cmd("cli install", "把 alcove 命令装到 PATH").here(localCLIInstall),
		cmd("cli uninstall", "从 PATH 移除 alcove 命令").here(localCLIUninstall),
		cmd("agent-context", "输出全部命令的机器可读规格").here(func(context.Context, *Env, Call) (any, error) { return AgentContext(), nil }),
	}
}

// Find is the command with the path, as the control service checks it.
func Find(path string) (*Command, bool) {
	for i := range Commands {
		if strings.Join(Commands[i].Path, " ") == path {
			return &Commands[i], true
		}
	}
	return nil, false
}
