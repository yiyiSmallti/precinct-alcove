// Package permission is the executors' permission tiers (ADR 0018): what a
// task's executor may do without asking. Every task has one; an executor
// that cannot honor a tier runs at the stricter one below it.
package permission

// The tiers, strictest first.
const (
	// ReadOnly reads, searches and runs read-only commands; writes and
	// commands with side effects are refused, not asked about.
	ReadOnly = "read-only"
	// Ask confirms every write, command and network access.
	Ask = "ask"
	// Workspace writes and runs commands inside the task's worktree or
	// workspace, and asks for what goes beyond it. It is what executors did
	// before tiers, and the default.
	Workspace = "workspace"
	// Full does everything without asking. Never a default.
	Full = "full"
)

// Tiers lists the tiers, strictest first.
var Tiers = []string{ReadOnly, Ask, Workspace, Full}

// Labels are the tiers' names in the window.
var Labels = map[string]string{ReadOnly: "只读", Ask: "确认每一步", Workspace: "工作区内放行", Full: "完全放行"}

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
	return 2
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
