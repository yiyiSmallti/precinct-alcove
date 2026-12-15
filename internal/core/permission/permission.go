// Package permission is the executors' permission tiers (ADR 0018): what a
// task's executor may do without asking. Every task has one; an executor
// that cannot honor a tier runs at the stricter one below it. Index tasks
// pick among modes like Claude Code's (IndexModes), which Index takes with
// each prompt rather than per process.
package permission

import "slices"

// The tiers, strictest first.
const (
	// ReadOnly reads, searches and runs read-only commands; writes and
	// commands with side effects are refused, not asked about.
	ReadOnly = "read-only"
	// Plan reads and researches, then hands the user a plan; approved, the
	// task switches to the mode they pick and carries it out. Index only:
	// other executors run it read-only.
	Plan = "plan"
	// Ask confirms every write, command and network access.
	Ask = "ask"
	// AcceptEdits writes files in the workspace without asking and asks
	// for every command. Index only: other executors run it as Ask.
	AcceptEdits = "accept-edits"
	// Workspace writes and runs commands inside the task's worktree or
	// workspace, and asks for what goes beyond it. It is what executors did
	// before tiers, and the default.
	Workspace = "workspace"
	// Full does everything without asking. A default only when the user
	// picks it in settings, after a confirmation.
	Full = "full"
)

// Tiers lists the tiers, strictest first.
var Tiers = []string{ReadOnly, Plan, Ask, AcceptEdits, Workspace, Full}

// ExecutorTiers are the tiers offered for tasks of executors other than
// Index (ADR 0018).
var ExecutorTiers = []string{ReadOnly, Ask, Workspace, Full}

// IndexModes are the modes offered for Index tasks, in the picker's order.
var IndexModes = []string{Ask, AcceptEdits, Plan, Workspace, Full}

// Labels are the tiers' names in the window.
// Hints say in a line what each tier lets the executor do without asking.
var Hints = map[string]string{
	ReadOnly:    "只看不改：不写文件、不跑命令",
	Plan:        "先出计划，你同意后才动手",
	Ask:         "每次写文件、跑命令都先问你",
	AcceptEdits: "改文件不问，跑命令前问你",
	Workspace:   "在项目文件夹里随意改和跑，出了文件夹才问",
	Full:        "做什么都不问，包括项目以外",
}

var Labels = map[string]string{ReadOnly: "只读", Plan: "计划模式", Ask: "确认每一步", AcceptEdits: "自动接受编辑", Workspace: "工作区内直接做", Full: "完全放行"}

// Norm is tier as stored: "" and unknown tiers are Workspace.
func Norm(tier string) string {
	for _, t := range Tiers {
		if t == tier {
			return t
		}
	}
	return Workspace
}

// rank orders the tiers, strictest lowest.
func rank(tier string) int {
	for i, t := range Tiers {
		if t == Norm(tier) {
			return i
		}
	}
	return slices.Index(Tiers, Workspace)
}

// Stricter reports whether a allows less than b.
func Stricter(a, b string) bool { return rank(a) < rank(b) }

// Min is the strictest of tiers; "" ones are skipped, and none is Workspace.
func Min(tiers ...string) string {
	out := ""
	for _, t := range tiers {
		if t == "" {
			continue
		}
		if out == "" || Stricter(t, out) {
			out = Norm(t)
		}
	}
	if out == "" {
		return Workspace
	}
	return out
}

// Fit is the tier an executor that supports supported (Workspace always,
// the rest as it declares) runs a task asking for want at: want itself, or
// nearest stricter one it supports; never a looser one. ok is false when none is, as for
// read-only on an executor that cannot keep to it.
func Fit(want string, supported func(string) bool) (string, bool) {
	want = Norm(want)
	for i := rank(want); i >= 0; i-- {
		if t := Tiers[i]; t == Workspace || supported(t) {
			return t, true
		}
	}
	return "", false
}
