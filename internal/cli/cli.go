// Package cli is the alcove command: its commands and flags, how they are
// read and shown, and the connection to the running Alcove that carries
// them out (internal/app's control service). It holds no logic of its own
// beyond that, so every client, the bundled skills and `alcove
// agent-context` speak of the same commands.
package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Variables Alcove sets for the agents it starts.
const (
	EnvCommand = termsess.EnvCLI
	EnvSession = termsess.EnvSession // set in terminal sessions only
)

// Call is one command on its way to Alcove.
type Call struct {
	Command string            `json:"command"` // its path: "task list"
	Flags   map[string]string `json:"flags,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Caller  Caller            `json:"caller"`
	// Request names this call: the same one again changes nothing twice.
	Request string `json:"request"`
}

// Caller is where the command was run.
type Caller struct {
	Cwd string `json:"cwd"`
	// Session is the terminal session the command runs in.
	Session string `json:"session,omitempty"`
	// Agent: the command runs under an agent Alcove started.
	Agent bool `json:"agent,omitempty"`
}

// Error is a refusal, with the code scripts test and what to do next.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Next    string `json:"next,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Errors of the connection itself.
const (
	CodeUnavailable  = "runtime_unavailable"
	CodeAccessDenied = "runtime_access_denied"
	CodeUsage        = "invalid_argument"
)

func usageError(format string, args ...any) error {
	return &Error{Code: CodeUsage, Message: fmt.Sprintf(format, args...)}
}

// Env is what a command runs with; tests replace it.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	Cwd            string
	Data           string // Alcove's data directory
	Exe            string // Alcove's executable
	Version        string
	// Keepalive is how often a waiting command says it still waits.
	Keepalive time.Duration
}

// Wanted reports whether args (os.Args) are a command rather than a start
// of the app. Anything else, an alcove:// link of the system included,
// still opens the window.
func Wanted(args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch args[1] {
	case "help", "--help", "-h", "--version":
		return true
	}
	return slices.ContainsFunc(Commands, func(c Command) bool {
		return c.Path[0] == args[1] || slices.ContainsFunc(c.Aliases, func(p []string) bool { return p[0] == args[1] })
	})
}

// Main runs args (without the program's name) and returns the exit code: 0
// done, 1 refused or failed, 2 the command line was wrong.
func Main(ctx context.Context, e *Env, args []string) int {
	asJSON := slices.Contains(args, "--json")
	out, cmd, err := run(ctx, e, args)
	if err != nil {
		var refused *Error
		if !errors.As(err, &refused) {
			refused = &Error{Code: "failed", Message: err.Error()}
		}
		if asJSON {
			writeJSON(e.Stdout, map[string]any{"ok": false, "error": refused})
		} else {
			fmt.Fprintf(e.Stderr, "错误（%s）：%s\n", refused.Code, refused.Message)
			if refused.Next != "" {
				fmt.Fprintln(e.Stderr, refused.Next)
			}
		}
		if refused.Code == CodeUsage {
			return 2
		}
		return 1
	}
	if text, ok := out.(string); ok { // help, guides
		if asJSON {
			writeJSON(e.Stdout, map[string]any{"ok": true, "result": map[string]any{"text": text}})
		} else {
			fmt.Fprintln(e.Stdout, strings.TrimRight(text, "\n"))
		}
		return 0
	}
	raw, err := json.Marshal(out)
	if err != nil {
		fmt.Fprintln(e.Stderr, err)
		return 1
	}
	if asJSON {
		writeJSON(e.Stdout, map[string]any{"ok": true, "result": json.RawMessage(raw)})
	} else {
		render(e.Stdout, cmd, raw)
	}
	return 0
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func run(ctx context.Context, e *Env, args []string) (any, *Command, error) {
	if len(args) > 0 && args[0] == "--version" {
		return "alcove " + e.Version, nil, nil
	}
	if len(args) > 0 && args[0] == "help" {
		args = append(slices.Clone(args[1:]), "--help")
	}
	cmd, rest := find(args)
	if cmd == nil {
		words := leading(args)
		if helpAsked(args) || len(words) == 0 {
			return help(words)
		}
		if text, _, err := help(words); err == nil && len(words) == 1 {
			return nil, nil, usageError("要写明做什么。\n\n%v", text)
		}
		return nil, nil, usageError("没有命令「%s」。用 alcove --help 查看全部命令", strings.Join(words, " "))
	}
	if helpAsked(rest) {
		return cmd.Help(), cmd, nil
	}
	call, err := parse(e, cmd, rest)
	if err != nil {
		return nil, cmd, err
	}
	if cmd.local != nil {
		out, err := cmd.local(ctx, e, call)
		return out, cmd, err
	}
	out, err := send(ctx, e, cmd, call)
	return out, cmd, err
}

func helpAsked(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

// leading are the words before the first flag.
func leading(args []string) []string {
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			return args[:i]
		}
	}
	return args
}

// find is the command args start with, and what follows its path.
func find(args []string) (*Command, []string) {
	for i := range Commands {
		c := &Commands[i]
		for _, path := range append([][]string{c.Path}, c.Aliases...) {
			if len(args) >= len(path) && slices.Equal(args[:len(path)], path) {
				return c, args[len(path):]
			}
		}
	}
	return nil, args
}

func parse(e *Env, cmd *Command, args []string) (Call, error) {
	call := Call{Command: strings.Join(cmd.Path, " "), Flags: map[string]string{},
		Caller: Caller{Cwd: e.Cwd, Session: e.Getenv(EnvSession), Agent: e.Getenv(EnvCommand) != ""}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			call.Args = append(call.Args, args[i+1:]...)
			break
		}
		name, isFlag := strings.CutPrefix(a, "--")
		if !isFlag {
			call.Args = append(call.Args, a)
			continue
		}
		name, value, inline := strings.Cut(name, "=")
		if name == "json" {
			continue
		}
		f, fromFile := cmd.flag(name)
		if f == nil {
			return call, usageError("%s 没有选项 --%s。\n\n%s", "alcove "+call.Command, name, cmd.Usage())
		}
		if f.Value == "" {
			if inline && value != "true" && value != "false" {
				return call, usageError("--%s 不带值", name)
			}
			if !inline || value == "true" {
				call.Flags[f.Name] = "true"
			}
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return call, usageError("--%s 后面缺少值", name)
			}
			i++
			value = args[i]
			// The next flag is no value; text that looks like one goes
			// in --name=text.
			if next, ok := strings.CutPrefix(value, "--"); ok {
				if known, _ := cmd.flag(next); known != nil || next == "json" {
					return call, usageError("--%s 后面缺少值", name)
				}
			}
		}
		if fromFile {
			b, err := readText(e, value)
			if err != nil {
				return call, usageError("读不了 %s：%v", value, err)
			}
			value = b
		} else if f.File && value == "-" {
			b, err := readText(e, "-")
			if err != nil {
				return call, err
			}
			value = b
		}
		if _, twice := call.Flags[f.Name]; twice {
			return call, usageError("--%s 写了两次", f.Name)
		}
		call.Flags[f.Name] = value
	}
	for _, f := range cmd.Flags {
		if f.Required && strings.TrimSpace(call.Flags[f.Name]) == "" {
			return call, usageError("缺少 --%s。\n\n%s", f.Name, cmd.Usage())
		}
	}
	if len(call.Args) > 0 && cmd.Arg == "" {
		return call, usageError("多余的参数「%s」。\n\n%s", call.Args[0], cmd.Usage())
	}
	if len(call.Args) > 1 {
		return call, usageError("只能有一个 <%s>，带空格时用引号括起来", cmd.Arg)
	}
	if cmd.ArgRequired && len(call.Args) == 0 {
		return call, usageError("缺少 <%s>。\n\n%s", cmd.Arg, cmd.Usage())
	}
	call.Request = call.Flags["retry-request"]
	if call.Request == "" {
		b := make([]byte, 8)
		rand.Read(b)
		call.Request = "req_" + hex.EncodeToString(b)
	}
	return call, nil
}

func readText(e *Env, path string) (string, error) {
	if path == "-" {
		b, err := io.ReadAll(e.Stdin)
		return string(b), err
	}
	b, err := os.ReadFile(abs(e, path))
	return string(bytes.TrimPrefix(b, []byte("\ufeff"))), err
}
