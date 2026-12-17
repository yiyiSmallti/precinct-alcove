package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

// A patrol runs only commands the owner listed, and only those this file can
// tell read: gh and git with a known reading subcommand, written as plain
// words. No shell ever sees them, so no pipe, redirect or expansion exists.

const (
	maxPatrolCommands = 5
	commandLimit      = 20 * time.Second
	commandOutput     = 8 << 10
)

// readSubcommands are what gh and git may do on a patrol, first words after
// the program.
var readSubcommands = map[string][][]string{
	"gh": {
		{"pr", "list"}, {"pr", "view"}, {"pr", "checks"}, {"pr", "diff"}, {"pr", "status"},
		{"issue", "list"}, {"issue", "view"}, {"issue", "status"},
		{"run", "list"}, {"run", "view"},
		{"release", "list"}, {"release", "view"},
		{"repo", "view"},
		{"workflow", "list"}, {"workflow", "view"},
	},
	"git": {{"log"}, {"show"}, {"diff"}, {"status"}, {"branch"}, {"rev-parse"}, {"ls-files"}, {"shortlog"}, {"describe"}},
}

var (
	plainWord  = regexp.MustCompile(`^[A-Za-z0-9._/:=@,+%#~^-]+$`)
	githubRepo = regexp.MustCompile(`^(?:github\.com/)?[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	ghBundled  = regexp.MustCompile(`^-[^-]*[wXfFR]`)
	gitBundled = regexp.MustCompile(`^-[^-]*o`)
	gitBranch  = []string{"-a", "-r", "--all", "--remotes", "-v", "-vv", "--list", "--show-current"}
)

// commandWords splits a command into its words: plain words, or text in
// single quotes with no quote inside. Anything else is refused.
func commandWords(line string) ([]string, error) {
	var out []string
	rest := strings.TrimSpace(line)
	for rest != "" {
		var word string
		if rest[0] == '\'' {
			end := strings.IndexByte(rest[1:], '\'')
			if end < 0 {
				return nil, errors.New("引号没有配对")
			}
			word, rest = rest[1:end+1], rest[end+2:]
			if strings.ContainsAny(word, "\n\r\x00") {
				return nil, errors.New("不能有换行")
			}
		} else {
			end := strings.IndexAny(rest, " \t")
			if end < 0 {
				end = len(rest)
			}
			word, rest = rest[:end], rest[end:]
			if !plainWord.MatchString(word) {
				return nil, errors.New("只能写普通的词，不能用管道、重定向或变量")
			}
		}
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			return nil, errors.New("引号后面要有空格")
		}
		out = append(out, word)
		rest = strings.TrimLeft(rest, " \t")
	}
	if len(out) == 0 {
		return nil, errors.New("命令是空的")
	}
	return out, nil
}

// readOnlyCommand checks one command line and returns its words, or why it
// is not one a patrol may run.
func readOnlyCommand(line string) ([]string, error) {
	words, err := commandWords(line)
	if err != nil {
		return nil, err
	}
	prog, args := words[0], words[1:]
	lists, ok := readSubcommands[prog]
	if !ok {
		return nil, errors.New("只能用 gh 和 git")
	}
	rest := args
	if prog == "git" && len(rest) >= 2 && rest[0] == "-C" {
		rest = rest[2:]
	}
	i := slices.IndexFunc(lists, func(sub []string) bool {
		return len(rest) >= len(sub) && slices.Equal(rest[:len(sub)], sub)
	})
	if i < 0 {
		return nil, errors.New("这个子命令不在只读清单里")
	}
	after := rest[len(lists[i]):]
	for k, w := range after {
		var bad bool
		switch prog {
		case "gh":
			prev := ""
			if k > 0 {
				prev = after[k-1]
			}
			switch {
			case prev == "-R" || prev == "--repo":
				bad = !githubRepo.MatchString(w)
			case strings.HasPrefix(w, "--repo="):
				bad = !githubRepo.MatchString(strings.TrimPrefix(w, "--repo="))
			case w == "--web" || strings.HasPrefix(w, "--web="), strings.HasPrefix(w, "--method"), strings.HasPrefix(w, "--input"),
				strings.HasPrefix(w, "--field"), strings.HasPrefix(w, "--raw-field"), strings.HasPrefix(w, "--hostname"):
				bad = true
			case w != "-R" && ghBundled.MatchString(w):
				bad = true
			case strings.Contains(w, "://"):
				bad = !strings.HasPrefix(w, "https://github.com/")
			}
		case "git":
			bad = strings.HasPrefix(w, "-c") || strings.HasPrefix(w, "--output") || strings.HasPrefix(w, "--exec") ||
				strings.HasPrefix(w, "--ext-diff") || strings.HasPrefix(w, "--textconv") || strings.HasPrefix(w, "--upload-pack") ||
				strings.HasPrefix(w, "--receive-pack") || strings.HasPrefix(w, ":") || gitBundled.MatchString(w)
			if lists[i][0] == "branch" && !slices.Contains(gitBranch, w) {
				bad = true
			}
		}
		if bad {
			return nil, errors.New("参数「" + w + "」可能会写入、联网到别处或打开程序")
		}
	}
	return words, nil
}

// CheckPatrolCommands says which of the owner's lines a patrol cannot run.
func CheckPatrolCommands(lines []string) error {
	var n int
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if n++; n > maxPatrolCommands {
			return errors.New("最多 5 条命令")
		}
		if _, err := readOnlyCommand(line); err != nil {
			return errors.New("「" + strings.TrimSpace(line) + "」不能用：" + err.Error())
		}
	}
	return nil
}

// runReadOnly runs a command the check passed, in dir, and returns what it
// printed, cut short.
func runReadOnly(ctx context.Context, dir string, words []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandLimit)
	defer cancel()
	args := words[1:]
	if words[0] == "git" {
		// What a repository's own settings could start: an external diff,
		// a text filter, a file monitor, a pager.
		at := 0
		if len(args) >= 2 && args[0] == "-C" {
			at = 2
		}
		safe := append(slices.Clone(args[:at]), "-c", "core.fsmonitor=false", "-c", "core.pager=cat", args[at])
		switch args[at] {
		case "log", "show", "diff":
			safe = append(safe, "--no-ext-diff", "--no-textconv")
		}
		args = append(safe, args[at+1:]...)
	}
	cmd := exec.CommandContext(ctx, words[0], args...)
	proctree.NoWindow(cmd)
	cmd.Dir, cmd.WaitDelay = dir, time.Second
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "PAGER=cat", "NO_COLOR=1", "CLICOLOR=0")
	var out capped
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := strings.TrimSpace(out.b.String())
	if out.cut {
		text += "\n…（后面的输出没有给出）"
	}
	if ctx.Err() != nil {
		return text, errors.New("超过 20 秒，已停止")
	}
	return text, err
}

type capped struct {
	b   bytes.Buffer
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := commandOutput - c.b.Len(); room < len(p) {
		c.b.Write(p[:max(room, 0)])
		c.cut = true
		return len(p), nil
	}
	return c.b.Write(p)
}
