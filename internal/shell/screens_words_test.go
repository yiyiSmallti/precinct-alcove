package shell

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// internalNames are the words the code uses for its own parts. A screen a
// person reads says what a thing does for them instead: nobody outside
// this repository has heard of a worktree, and the package in the drawer
// is the plugin's own business. A screenshot showing one fails
// TestScreens, so the structure holds it rather than a review of each
// round's pictures.
var internalNames = []struct{ word, instead string }{
	{"worktree", "say 分支 or 任务的分支文件夹"},
	{"poteto-mode", "say what the mode does, or leave it out"},
	{"@precinct/", "say the plugin's display name"},
	{"claude-code", "say Claude Code"},
	{"签名索引", "say 插件市场, or where the plugins come from"},
	{"本机镜像", "say 本机文件夹"},
	{"Gitea", "say 代码托管服务, or the host's own name"},
	{"组织成员 ID", "say 成员"},
	{"组织网关", "say 组织提供的模型服务"},
	{"0.1.0-alpha", "say 最新版本, or the number without its build suffix"},
	{"运行环境", "say 执行者 or 运行时, as the page does"},
	{"最近会话", "say 默认文件夹"},
	{"Ticket", "say Issue, as the organization's project board does"},
	{"工单", "say Issue, as the organization's project board does"},
	{"Loop 模式", "say 循环模式, beside 目标模式 and 计划模式"},
	{"Bot · ", "show the bot's picture beside its name, not a type in words"},
	{"dovetail", "say 插件市场"},
	{"cloister", "say 组织, or 连廊 for its project board"},
	// Old names for the states in taskGroups: one word per state.
	{"未运行", "say 未开始, or the state the task is in"},
	{"会话分布", "say 任务分布: a unit of work is a 任务"},
	{"会话列表", "say 全部: the list is the task's subagents"},
	{"返回主会话", "say 返回主任务"},
	// macOS names a Chinese user's Mac 「1的Mac mini」: write it through
	// deviceTitle, 「1 的 Mac mini」.
	{"的Mac", "write a device's name through deviceTitle"},
	// Copy the judges could not read at a glance: each says what it means
	// in plain words now.
	{"Index 已经不在了", "say what happened (没装好, or 已停止) and what to do"},
	{"API key", "say API 密钥"},
	{"能用的", "say 可交给"},
	{"才能开工", "say 才能开始"},
	{"越界前先问你", "say 要动文件夹外的东西会先问你"},
	{"点击后在原文件夹填入提示", "the suggestion itself names the next action"},
	{"回车把消息排到下一轮", "say 补充要求，这一轮结束后发送"},
	{"思考了", "say 思考 N 秒: how long it thought, not how many times"},
	{"改了的文件", "say 改动的文件"},
	{"最近通知", "say 通知历史"},
	{"在哪儿跑", "say 运行位置"},
	{"执行者就是替你", "say 执行者负责把任务做完"},
	{"现在没有在跑的执行者", "say 无: the row's title already names them"},
	{"正在看这台电脑上装了哪些执行者", "say 正在检测执行者"},
	{"国内 / 国际 / 自定义网关", "say 选一家服务商"},
	{"装着的插件有新版本", "the group's title 有更新 says it"},
	{"还没装的插件", "the group's title 可以安装 says it"},
	{"这台机器上还没有插件市场", "say what the market is in one sentence"},
	{"下轮 ", "say 下一轮, to the minute"},
	{"先审阅计划再决定是否执行", "say 先出计划给你看"},
	{"继续推进", "say 未达成，继续"},
	{"由她分派", "say 交给 Index, as the bots beside it are"},
	{"其他（可选）", "say 或自己写一个答案（可选）"},
	// A shortcut is a keycap beside its button, not the button's verb again.
	{"↵ 允许", "show the keycap alone"},
	{"↵ 提交", "show the keycap alone"},
	// Round 12: words the judges stopped on.
	{"新会话", "say 新终端: a unit of work is a 任务; 会话 is only a CLI's own session"},
	{"退出码", "say 命令失败（代码 N）"},
	{"内部执行", "say 子代理另外做了 N 步"},
	{"有事情等你", "say 等你 · 在看板里处理, the shape of Index's other states"},
	{"住在「", "say 运行在「…」"},
	{"1 的 Mac", "the screens' device is 小林的 Mac mini, not a bare number"},
	// Round 15.
	{"旧组件", "say what the task needs: 重新安装, or the executor's name"},
	{"查看会话", "say 任务: a unit of work is a 任务"},
	{"关联会话", "say 关联任务"},
}

// screenWords fails the shot when any text it draws names one of
// internalNames.
func screenWords(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	texts := strings.Join(tt.Texts(), "\n")
	for _, w := range internalNames {
		if strings.Contains(texts, w.word) {
			t.Errorf("%s shows the internal name %q: %s", name, w.word, w.instead)
		}
	}
}
