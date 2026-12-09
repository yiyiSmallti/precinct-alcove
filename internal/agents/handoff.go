package agents

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Handing a task over (切换 Agent 继续): the user stops one agent midway and
// another goes on in the same folder or worktree. The new agent starts a
// session of its own, so what it needs of the old one goes in its first
// message: the task, the conversation so far (the user's words whole, the
// agent's replies and tool calls cut short, the latest kept over the
// earliest), and what the folder holds now. The folder is the truth; the
// brief tells the new agent to check it rather than trust the summary.

// Handoff is what the brief is made of.
type Handoff struct {
	Title string
	From  string // the agent that worked on it so far
	To    string
	Dir   string
	// Entries are the old session's conversation; Screen is a terminal
	// agent's screen text, for one whose conversation Alcove cannot read.
	Entries []*events.Entry
	Screen  string
	// Git is the folder's state (GitState), "" when it is no repository.
	Git string
}

// maxBrief bounds the brief: agents take a first message of this size on
// their command line and in a paste.
const maxBrief = 24 * 1024

// Brief is the first message of the agent that takes over.
func (h Handoff) Brief() string {
	var b strings.Builder
	fmt.Fprintf(&b, "你接手一个进行到一半的任务。之前由 %s 在做，用户把它切换给了你（%s），请接着做完。\n\n", h.From, h.To)
	fmt.Fprintf(&b, "任务：%s\n工作目录：%s\n\n", h.Title, h.Dir)
	b.WriteString("先看工作目录的现状（git status、git diff、相关文件）确认已经做了什么，以目录里的实际状态为准；下面的记录只是参考，可能不完整。不要重做已经完成的部分，也不要回退之前的改动，除非它们确实有问题。\n\n")
	if h.Git != "" {
		b.WriteString("## 目录现状\n\n```\n" + h.Git + "\n```\n\n")
	}
	head := b.String()
	tail := "\n\n请先用一两句话说明你对当前进度的理解，然后继续。"
	budget := maxBrief - len(head) - len(tail)
	var conv string
	if len(h.Entries) > 0 {
		conv = "## 之前的对话\n\n" + transcript(h.Entries, budget-len("## 之前的对话\n\n"))
	} else if s := strings.TrimSpace(h.Screen); s != "" {
		conv = "## 之前终端里的最后画面\n\n```\n" + clipHead(s, budget-64) + "\n```"
	}
	return head + conv + tail
}

// transcript renders entries within budget bytes. The user's messages are
// kept whole as far as they go (they are the task); the rest is cut short,
// and when it all does not fit, the earliest turns go first, the first
// user message staying.
func transcript(entries []*events.Entry, budget int) string {
	var lines []string
	firstUser := -1
	for _, e := range entries {
		if e == nil {
			continue
		}
		var l string
		switch e.Kind {
		case events.User:
			t := strings.TrimSpace(e.Text)
			if t == "" {
				continue
			}
			if firstUser < 0 {
				firstUser = len(lines)
			}
			l = "**用户**：" + clip(t, 4000)
		case events.Assistant:
			t := strings.TrimSpace(e.Text)
			if t == "" {
				continue
			}
			l = "**" + "助手" + "**：" + clip(t, 1500)
		case events.Tool:
			l = "- 工具 `" + e.ToolName + "`"
			if a := oneLine(e.Args); a != "" {
				l += " " + clip(a, 200)
			}
			if e.IsError {
				l += "（出错：" + clip(oneLine(e.Result), 200) + "）"
			}
		case events.Notice:
			if t := strings.TrimSpace(e.Text); t != "" {
				l = "（" + clip(oneLine(t), 200) + "）"
			}
		}
		if l != "" {
			lines = append(lines, l)
		}
	}
	size := func(ls []string) int {
		n := 0
		for _, l := range ls {
			n += len(l) + 2
		}
		return n
	}
	if size(lines) <= budget {
		return strings.Join(lines, "\n\n")
	}
	// Keep the first user message and as many of the latest lines as fit.
	var keep []string
	if firstUser >= 0 {
		keep = append(keep, lines[firstUser])
	}
	skip := "（中间较早的记录已省略）"
	left := budget - size(keep) - len(skip) - 2
	start := len(lines)
	for start > firstUser+1 && left-len(lines[start-1])-2 >= 0 {
		start--
		left -= len(lines[start]) + 2
	}
	if start > firstUser+1 {
		keep = append(keep, skip)
	}
	keep = append(keep, lines[start:]...)
	out := strings.Join(keep, "\n\n")
	if len(out) > budget {
		out = clip(out, budget)
	}
	return out
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// clip cuts s to n bytes on a rune boundary.
func clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	i := n
	for i > 0 && i < len(s) && s[i]&0xC0 == 0x80 {
		i--
	}
	return s[:i] + "…"
}

// clipHead keeps the last n bytes of s (a screen's latest lines).
func clipHead(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && s[i]&0xC0 == 0x80 {
		i++
	}
	return "…" + s[i:]
}

// GitState is dir's branch, changed files and diff size, for the brief;
// "" when dir is not a git repository or git is missing.
func GitState(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	run := func(args ...string) string {
		c := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		out, err := c.Output()
		if err != nil {
			return ""
		}
		return strings.TrimRight(string(out), "\n")
	}
	branch := run("rev-parse", "--abbrev-ref", "HEAD")
	if branch == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("分支 " + branch + "\n")
	if st := run("status", "--short"); st != "" {
		b.WriteString("$ git status --short\n" + clip(st, 3000) + "\n")
	} else {
		b.WriteString("工作区没有未提交的改动\n")
	}
	if ds := run("diff", "--stat", "HEAD"); ds != "" {
		b.WriteString("$ git diff --stat HEAD\n" + clip(ds, 2000) + "\n")
	}
	if lg := run("log", "--oneline", "-5"); lg != "" {
		b.WriteString("$ git log --oneline -5\n" + lg)
	}
	return strings.TrimRight(b.String(), "\n")
}
