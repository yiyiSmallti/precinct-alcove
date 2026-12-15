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
