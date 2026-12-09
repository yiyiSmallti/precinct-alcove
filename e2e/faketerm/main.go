//go:build !windows

// Command faketerm stands in for claude and codex (by the name it runs
// as) in the terminal-session e2e (ADR 0014「验收」). It runs in a
// pseudo-terminal like the real TUIs: raw input, bracketed paste, Esc to
// interrupt. It writes the transcript each program writes, at the place
// the program writes it, calls the hooks it was given (claude's
// --settings, codex's -c hooks.*), and rings OSC 9 when it waits on the
// user. What it is sent goes to $FAKE_TERM_DIR/<name>.input, its pid to
// <name>.pid, so a test can see what reached the program and that the
// same process kept running.
//
// A message's words pick what the turn does:
//
//   - 权限: asks the PermissionRequest hook to run a command; with no
//     answer from the hook it asks in the terminal (y/n);
//   - 等待: rings OSC 9 and waits for a key in the terminal;
//   - 提问: asks a choice in the terminal, between the PreToolUse and
//     PostToolUse hooks of AskUserQuestion, as claude does;
//   - 慢: works for a while before answering, so Esc can stop it;
//   - 长命令: works as 慢 does inside a command: the call is written
//     before the work and its output after, so Esc stops the turn
//     between them;
//   - 改文件: edits README.md in its working directory ("hello" becomes
//     "hello from <name>");
//   - 命令: runs a command (a tool step with its output);
//   - 退出: exits with code 3;
//   - 压缩转录: writes a long snapshot line, and a moment later rewrites
//     its transcript without it (shorter: read as truncated), then
//     answers;
//   - 慢退出: lets go of its terminal (its output ends) and exits with
//     code 3 a moment later, longer than its terminal's end waits for it.
//
// With FAKE_TERM_HUP_LAST set, a hang-up (SIGHUP) writes, a second later,
// a transcript line longer than one read of it and then a reply of that
// text before exiting.
//
// "/clear" starts a new session as claude's does: a new session id, a new
// transcript file, SessionStart with source "clear", and no turn.
//
// A question (提问) answered by the hook (PreToolUse's updatedInput with
// answers, ADR 0014 phase 2) is not asked in the terminal; the answers go
// to <name>.input as "ANSWER {...}". Image paths pasted before a message
// (as a drop puts them) become image blocks of the user's message.
//
// With -p (claude -p --resume <id> <prompt>, as a native executor runs it)
// it answers the one prompt into the same transcript and exits. Every run
// notes "start|end <session> <pid> <unix-nano>" in <name>.holders, so a
// test can tell that no two processes held a session at once.
//
// What arrives while a turn works waits for the next turn, as in the real
// TUIs. With FAKE_TERM_FORMAT=garbage the transcript is in a format no
// reader knows.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

var (
	name  string
	dir   = os.Getenv("FAKE_TERM_DIR")
	hooks = map[string]string{}
	trans string // transcript path
	sid   string // the agent's session id
	cwd   string
	outMu sync.Mutex
)

func main() {
	name = filepath.Base(os.Args[0])
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		// As the real programs do (the agent page asks): no session.
		fmt.Println("1.0.0 (fake " + name + ")")
		return
	}
	cwd, _ = os.Getwd()
	appendFile(name+".pid", fmt.Sprintf("%d\n", os.Getpid()))
	args := os.Args[1:]
	resume, print := false, false
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-p":
			print = true
		case a == "--session-id" && i+1 < len(args):
			sid = args[i+1]
			i++
		case a == "--resume" && i+1 < len(args):
			sid, resume = args[i+1], true
			i++
		case a == "--settings" && i+1 < len(args):
			readSettings(args[i+1])
			i++
		case a == "-c" && i+1 < len(args):
			readCodexOverride(args[i+1])
			i++
		case a == "resume" && i+1 < len(args):
			sid, resume = args[i+1], true
			i++
		case !strings.HasPrefix(a, "-"):
			rest = append(rest, a)
		}
	}
	appendFile(name+".args", strings.Join(os.Args, " ")+"\n")
	if sid == "" {
		sid = uuid()
	}
	openTranscript(resume)
	holder("start")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		if <-sig == syscall.SIGHUP && os.Getenv("FAKE_TERM_HUP_LAST") != "" {
			// Hung up: a second later the transcript takes a line longer
			// than one read of it (9 MiB) and then a last reply, as an
			// agent saving its session on its way out.
			time.Sleep(time.Second)
			writeLine(map[string]any{"type": "file-history-snapshot", "messageId": uuid(), "snapshot": strings.Repeat("x", 9<<20)})
			writeAssistant(os.Getenv("FAKE_TERM_HUP_LAST"))
			appendFile(name+".input", "HUP-LAST\n")
		}
		close(hupDone)
		exit(0)
	}()
	if print {
		// One prompt, answered into the session's transcript.
		text := strings.Join(rest, " ")
		appendFile(name+".input", "PRINT "+text+"\n")
		writeUser(text)
		writeAssistant("收到：" + text)
		fmt.Println("收到：" + text)
		exit(0)
	}

	old, err := unix.IoctlGetTermios(0, getTermios)
	if err == nil {
		raw := *old
		raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
		raw.Iflag &^= unix.ICRNL | unix.IXON
		raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
		unix.IoctlSetTermios(0, setTermios, &raw)
		defer unix.IoctlSetTermios(0, setTermios, old)
	}
	out("\x1b[?2004h") // bracketed paste
	if name == "codex" {
		// Codex (0.174) runs no SessionStart for its session at startup,
		// but its memory agent, in a folder of its own, runs the hooks.
		agent := filepath.Join(os.TempDir(), "faketerm-memories")
		os.MkdirAll(agent, 0o755)
		hookIn(agent, "SessionStart", map[string]any{"session_id": "memory-agent", "transcript_path": nil, "source": "startup"})
		out("fake codex (session %s)\r\n  ? for shortcuts\r\n> ", sid)
	} else {
		out("fake %s ready (session %s)\r\n> ", name, sid)
		hook("SessionStart", map[string]any{"source": map[bool]string{false: "startup", true: "resume"}[resume]})
	}

	in := make(chan byte, 4096)
	go func() {
		b := make([]byte, 1024)
		for {
			n, err := os.Stdin.Read(b)
			if detaching.Load() {
				close(parked) // out of the read: its terminal can close
				select {}
			}
			for _, c := range b[:n] {
				in <- c
			}
			if err != nil {
				close(in)
				return
			}
		}
	}()
	var line []byte
	for {
		c, ok := next(in)
		if !ok {
			exit(0)
		}
		switch c {
		case 0x1b:
			seq := readEsc(in)
			if seq == "[200~" {
				var p []byte
				for {
					c, ok := next(in)
					if !ok {
						return
					}
					p = append(p, c)
					if bytes.HasSuffix(p, []byte("\x1b[201~")) {
						p = p[:len(p)-6]
						break
					}
				}
				appendFile(name+".input", "PASTE "+string(p)+"\n")
				line = append(line, p...)
				out("%s", strings.ReplaceAll(string(p), "\n", "\r\n"))
			} else if seq == "" {
				appendFile(name+".input", "ESC\n")
			}
		case '\r', '\n':
			text := string(line)
			line = nil
			appendFile(name+".input", "SUBMIT "+text+"\n")
			out("\r\n")
			if strings.TrimSpace(text) == "/clear" && name != "codex" {
				tmu.Lock()
				tfile.Close()
				sid, last, trans = uuid(), "", ""
				tmu.Unlock()
				openTranscript(false)
				hook("SessionStart", map[string]any{"source": "clear"})
				out("> ")
				continue
			}
			if strings.TrimSpace(text) != "" {
				if code, quit := turn(text, in); quit {
					out("\x1b[?2004l")
					exit(code)
				}
			}
			out("> ")
		case 3: // Ctrl+C
			appendFile(name+".input", "CTRL-C\n")
			exit(0)
		default:
			appendFile(name+".input", "KEY "+string(c)+"\n")
			line = append(line, c)
			out("%c", c)
		}
	}
}

// queued is what arrived while a turn worked, read before new input.
var queued []byte

func next(in chan byte) (byte, bool) {
	if len(queued) > 0 {
		c := queued[0]
		queued = queued[1:]
		return c, true
	}
	c, ok := <-in
	return c, ok
}

// readEsc reads what follows an Esc: "" when it is a lone Esc.
func readEsc(in chan byte) string {
	if len(queued) > 0 {
		c, _ := next(in)
		s := string(c)
		if c != '[' && c != 'O' {
			return s
		}
		for {
			c, _ := next(in)
			s += string(c)
			if c >= 0x40 && c <= 0x7e {
				return s
			}
		}
	}
	return readEscIn(in)
}

// readEscIn is readEsc on what arrives, not what waits in queued.
func readEscIn(in chan byte) string {
	select {
	case c := <-in:
		s := string(c)
		if c != '[' && c != 'O' {
			return s
		}
		for {
			c := <-in
			s += string(c)
			if c >= 0x40 && c <= 0x7e {
				return s
			}
		}
	case <-time.After(50 * time.Millisecond):
		return ""
	}
}

// turn answers one message; quit reports that the program exits.
func turn(text string, in chan byte) (code int, quit bool) {
	hook("UserPromptSubmit", map[string]any{"prompt": text})
	images, text := pastedImages(text)
	writeUserImages(text, images)
	if strings.Contains(text, "慢退出") {
		// The terminal's end comes first; the exit, with its code, only
		// after Alcove stopped waiting for it there (1 s), before it would
		// kill the program it hung up (2 s).
		writeAssistant("再见")
		appendFile(name+".input", "SLOW-EXIT\n")
		signal.Ignore(syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
		// Closing a terminal waits for a read of it in progress (macOS):
		// the reader is woken with a byte of its own input and stops. Then
		// the terminal is let go, as controlling terminal (which holds it
		// open on macOS) and as stdin/stdout/stderr.
		detaching.Store(true)
		c := byte(' ')
		unix.Syscall(unix.SYS_IOCTL, 0, unix.TIOCSTI, uintptr(unsafe.Pointer(&c)))
		select {
		case <-parked:
		case <-time.After(5 * time.Second):
		}
		unix.Syscall(unix.SYS_IOCTL, 0, unix.TIOCNOTTY, 0)
		for fd := 0; fd <= 2; fd++ {
			syscall.Close(fd)
		}
		time.Sleep(1500 * time.Millisecond)
		exit(3)
	}
	if strings.Contains(text, "退出") {
		writeAssistant("再见")
		return 3, true
	}
	if strings.Contains(text, "压缩转录") && name != "codex" {
		writeLine(map[string]any{"type": "file-history-snapshot", "messageId": uuid(), "snapshot": strings.Repeat("x", 4096)})
		time.Sleep(1500 * time.Millisecond) // read before it goes
		compactTranscript()
	}
	long := strings.Contains(text, "长命令") // the command (命令) runs during the slow work
	if strings.Contains(text, "慢") || long {
		// A long command's call is written before the work, so Esc stops
		// the turn between the call and its output.
		var call string
		input := map[string]any{"command": "sleep 6"}
		if long {
			call = writeCall("Bash", input)
		}
		out("working")
		for i := 0; i < 40; i++ {
			select {
			case c := <-in:
				if c != 0x1b {
					queued = append(queued, c)
					continue
				}
				seq := readEscIn(in)
				if seq != "" {
					queued = append(append(queued, 0x1b), seq...)
					continue
				}
				appendFile(name+".input", "ESC\n")
				out("\r\nInterrupted by user\r\n")
				writeAborted()
				hook("Stop", nil)
				return 0, false
			case <-time.After(150 * time.Millisecond):
				out(".")
			}
		}
		out("\r\n")
		if call != "" {
			writeResult(call, "Bash", true, "slept")
		}
	}
	if strings.Contains(text, "权限") {
		input := map[string]any{"command": "rm -rf build"}
		call := writeCall("Bash", input)
		req := map[string]any{"tool_name": "Bash", "tool_input": input, "tool_use_id": call, "permission_suggestions": []any{}}
		if strings.Contains(text, "无ID") {
			delete(req, "tool_use_id") // as some agents send it
		}
		reply := hook("PermissionRequest", req)
		var r struct {
			Out struct {
				Decision struct {
					Behavior string `json:"behavior"`
					Message  string `json:"message"`
				} `json:"decision"`
			} `json:"hookSpecificOutput"`
		}
		json.Unmarshal(reply, &r)
		behavior := r.Out.Decision.Behavior
		appendFile(name+".decisions", "hook="+behavior+"\n")
		if behavior == "" {
			out("\x1b]9;%s needs your permission to use Bash\x07", name)
			out("Allow Bash: rm -rf build ? (y/n) ")
			for behavior == "" {
				c, ok := <-in
				if !ok {
					return 0, true
				}
				switch c {
				case 'y':
					behavior = "allow"
				case 'n':
					behavior = "deny"
				}
			}
			appendFile(name+".decisions", "terminal="+behavior+"\n")
			out("%s\r\n", behavior)
		}
		if behavior == "allow" || name == "codex" {
			writeResult(call, "Bash", behavior == "allow", map[bool]string{true: "removed build/", false: "The user doesn't want to proceed with this tool use. The tool use was rejected."}[behavior == "allow"])
		} else {
			claudeLineWith("user", []any{map[string]any{"type": "tool_result", "tool_use_id": call, "content": "The user doesn't want to proceed with this tool use. The tool use was rejected.", "is_error": true}},
				map[string]any{"toolDenialKind": "user-rejected"})
		}
	}
	if strings.Contains(text, "提问") {
		input := map[string]any{"questions": []any{map[string]any{"question": "红色还是蓝色？", "header": "颜色", "multiSelect": false,
			"options": []any{map[string]any{"label": "红色", "description": "暖色"}, map[string]any{"label": "蓝色", "description": "冷色"}}}}}
		reply := hook("PreToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_input": input})
		var r struct {
			Out struct {
				Decision string         `json:"permissionDecision"`
				Updated  map[string]any `json:"updatedInput"`
			} `json:"hookSpecificOutput"`
		}
		json.Unmarshal(reply, &r)
		if answers, ok := r.Out.Updated["answers"]; ok && r.Out.Decision == "allow" {
			b, _ := json.Marshal(answers)
			appendFile(name+".input", "ANSWER "+string(b)+"\n")
			hook("PostToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_input": r.Out.Updated})
			writeTool("AskUserQuestion", r.Out.Updated, true, "User has answered your questions: "+string(b))
			reply := "收到：" + text
			out("%s\r\n", reply)
			writeAssistant(reply)
			hook("Stop", map[string]any{"stop_hook_active": false})
			return 0, false
		}
		out("红色还是蓝色？ 1. 红色 2. 蓝色 ")
		c, ok := <-in
		if !ok {
			return 0, true
		}
		appendFile(name+".input", "CHOICE "+string(c)+"\n")
		hook("PostToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_input": input})
		out("\r\n")
	}
	if strings.Contains(text, "命令") && !long {
		writeTool("Bash", map[string]any{"command": "echo hi from " + name}, true, "hi from "+name)
	}
	if strings.Contains(text, "等待") {
		hook("Notification", map[string]any{"notification_type": "elicitation_dialog", "message": name + " is waiting for your input"})
		out("\x1b]9;%s is waiting for your input\x07", name)
		out("Press any key to continue… ")
		<-in
		out("\r\n")
	}
	if strings.Contains(text, "改文件") {
		p := filepath.Join(cwd, "README.md")
		b, _ := os.ReadFile(p)
		os.WriteFile(p, bytes.Replace(b, []byte("hello"), []byte("hello from "+name), 1), 0o644)
		writeTool("Edit", map[string]any{"file_path": p, "old_string": "hello", "new_string": "hello from " + name}, true, "The file "+p+" has been updated.")
	}
	reply := "收到：" + text
	out("%s\r\n", reply)
	writeAssistant(reply)
	hook("Stop", map[string]any{"stop_hook_active": false})
	return 0, false
}

// Transcripts.

var (
	tmu   sync.Mutex
	tfile *os.File
	last  string // claude: the last line's uuid
)

func openTranscript(resume bool) {
	switch name {
	case "codex":
		home := os.Getenv("CODEX_HOME")
		if resume {
			filepath.Walk(filepath.Join(home, "sessions"), func(p string, fi os.FileInfo, err error) error {
				if err == nil && strings.HasSuffix(p, sid+".jsonl") {
					trans = p
				}
				return nil
			})
		}
		if trans == "" {
			now := time.Now()
			d := filepath.Join(home, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
			os.MkdirAll(d, 0o755)
			trans = filepath.Join(d, "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+sid+".jsonl")
		}
	default:
		real, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			real = cwd
		}
		enc := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(real, "-")
		d := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", enc)
		os.MkdirAll(d, 0o755)
		trans = filepath.Join(d, sid+".jsonl")
	}
	_, statErr := os.Stat(trans)
	f, err := os.OpenFile(trans, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fail(err)
	}
	tfile = f
	if name == "codex" && os.IsNotExist(statErr) {
		codexLine("session_meta", map[string]any{"id": sid, "cwd": cwd, "timestamp": time.Now().UTC().Format(time.RFC3339)})
	}
}

func writeLine(v any) {
	tmu.Lock()
	defer tmu.Unlock()
	if os.Getenv("FAKE_TERM_FORMAT") == "garbage" {
		v = map[string]any{"kind": "unknown-record", "body": v}
	}
	b, _ := json.Marshal(v)
	tfile.Write(append(b, '\n'))
}

func claudeLine(typ string, content any) {
	claudeLineWith(typ, content, nil)
}

// claudeLineWith writes a line carrying extra top-level fields, as
// Claude Code marks a refused tool result with toolDenialKind.
func claudeLineWith(typ string, content any, extra map[string]any) {
	id := uuid()
	v := map[string]any{"type": typ, "uuid": id, "parentUuid": last, "sessionId": sid, "cwd": cwd, "isSidechain": false,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": typ, "content": content}}
	for k, x := range extra {
		v[k] = x
	}
	writeLine(v)
	last = id
}

func codexLine(typ string, payload map[string]any) {
	writeLine(map[string]any{"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "type": typ, "payload": payload})
}

// pastedImages takes the image files pasted ahead of a message (paths,
// spaces escaped with a backslash, as a drop writes them) off its text.
func pastedImages(text string) (images [][]byte, rest string) {
	for {
		text = strings.TrimLeft(text, " ")
		var path strings.Builder
		i := 0
		for i < len(text) && text[i] != ' ' {
			if text[i] == '\\' && i+1 < len(text) {
				i++
			}
			path.WriteByte(text[i])
			i++
		}
		p := path.String()
		ext := strings.ToLower(filepath.Ext(p))
		if !filepath.IsAbs(p) || ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".gif" && ext != ".webp" {
			return images, text
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return images, text
		}
		appendFile(name+".input", "IMAGE "+p+"\n")
		images = append(images, b)
		text = text[i:]
	}
}

func writeUserImages(text string, images [][]byte) {
	if len(images) == 0 {
		writeUser(text)
		return
	}
	if name == "codex" {
		content := []any{}
		for _, b := range images {
			content = append(content, map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(b)})
		}
		content = append(content, map[string]any{"type": "input_text", "text": text})
		codexLine("event_msg", map[string]any{"type": "task_started"})
		codexLine("response_item", map[string]any{"type": "message", "role": "user", "content": content})
		codexLine("event_msg", map[string]any{"type": "user_message", "message": text})
		return
	}
	content := []any{}
	for _, b := range images {
		content = append(content, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString(b)}})
	}
	content = append(content, map[string]any{"type": "text", "text": text})
	claudeLine("user", content)
}

func writeUser(text string) {
	if name == "codex" {
		codexLine("event_msg", map[string]any{"type": "task_started"})
		codexLine("response_item", map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": text}}})
		codexLine("event_msg", map[string]any{"type": "user_message", "message": text})
		return
	}
	claudeLine("user", text)
}

func writeAssistant(text string) {
	if name == "codex" {
		codexLine("response_item", map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}})
		codexLine("event_msg", map[string]any{"type": "task_complete"})
		return
	}
	claudeLine("assistant", []any{map[string]any{"type": "text", "text": text}})
}

func writeAborted() {
	if name == "codex" {
		codexLine("event_msg", map[string]any{"type": "turn_aborted", "reason": "interrupted"})
		return
	}
	claudeLine("user", []any{map[string]any{"type": "text", "text": "[Request interrupted by user]"}})
}

func writeTool(tool string, input map[string]any, ok bool, result string) {
	writeResult(writeCall(tool, input), tool, ok, result)
}

// writeCall writes a tool call and returns its id.
func writeCall(tool string, input map[string]any) string {
	id := "toolu_" + uuid()[:8]
	if name == "codex" {
		if tool == "Edit" {
			patch := fmt.Sprintf("*** Begin Patch\n*** Update File: %s\n@@\n-%s\n+%s\n*** End Patch", input["file_path"], input["old_string"], input["new_string"])
			codexLine("response_item", map[string]any{"type": "custom_tool_call", "name": "apply_patch", "input": patch, "call_id": id})
			return id
		}
		args := map[string]any{"command": []string{"bash", "-lc", fmt.Sprint(input["command"])}}
		b, _ := json.Marshal(args)
		codexLine("response_item", map[string]any{"type": "function_call", "name": "shell", "arguments": string(b), "call_id": id})
		return id
	}
	claudeLine("assistant", []any{map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input}})
	return id
}

// writeResult writes the output of call id.
func writeResult(id, tool string, ok bool, result string) {
	if name == "codex" {
		if tool == "Edit" {
			codexLine("response_item", map[string]any{"type": "custom_tool_call_output", "call_id": id, "output": "Success. Updated the following files:\nM README.md"})
			return
		}
		code := 0
		if !ok {
			code = 1
		}
		o, _ := json.Marshal(map[string]any{"output": result, "metadata": map[string]any{"exit_code": code}})
		codexLine("response_item", map[string]any{"type": "function_call_output", "call_id": id, "output": string(o)})
		return
	}
	claudeLine("user", []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": result, "is_error": !ok}})
}

// Hooks.

func readSettings(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		fail(err)
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		fail(err)
	}
	for ev, ms := range s.Hooks {
		for _, m := range ms {
			for _, h := range m.Hooks {
				hooks[ev] = h.Command
			}
		}
	}
}

var codexHook = regexp.MustCompile(`^hooks\.(\w+)=\[\{hooks=\[\{type="command",command=("(?:[^"\\]|\\.)*"),timeout=\d+\}\]\}\]$`)

func readCodexOverride(kv string) {
	m := codexHook.FindStringSubmatch(kv)
	if m == nil {
		return
	}
	var cmd string
	if json.Unmarshal([]byte(m[2]), &cmd) == nil {
		hooks[m[1]] = cmd
	}
}

// hook runs event's hook with the payload both programs give, and returns
// its output.
func hook(event string, extra map[string]any) []byte { return hookIn(cwd, event, extra) }

// hookIn runs event's hook as an agent working in dir does.
func hookIn(dir, event string, extra map[string]any) []byte {
	cmd := hooks[event]
	if cmd == "" {
		return nil
	}
	p := map[string]any{"session_id": sid, "transcript_path": trans, "cwd": dir, "hook_event_name": event}
	for k, v := range extra {
		p[k] = v
	}
	b, _ := json.Marshal(p)
	c := exec.Command("/bin/sh", "-c", cmd)
	c.Stdin = bytes.NewReader(b)
	c.Dir = dir
	o, err := c.Output()
	appendFile(name+".hooks", fmt.Sprintf("%s err=%v out=%s\n", event, err, bytes.TrimSpace(o)))
	return o
}

// Helpers.

// holder notes that this process starts or stops holding its session.
func holder(what string) {
	appendFile(name+".holders", fmt.Sprintf("%s %s %d %d\n", what, sid, os.Getpid(), time.Now().UnixNano()))
}

var exitOnce sync.Once

// detaching stops the input's reader (慢退出); parked is closed once it
// stopped.
var (
	detaching atomic.Bool
	parked    = make(chan struct{})
)

// exit notes the end of the hold, then exits.
// hupDone is closed once the signal handler is through with what it
// writes.
var hupDone = make(chan struct{})

func exit(code int) {
	if os.Getenv("FAKE_TERM_HUP_LAST") != "" {
		// The input ending (the terminal closed) comes with the hang-up:
		// what the handler writes goes first (bounded).
		select {
		case <-hupDone:
		case <-time.After(5 * time.Second):
		}
	}
	exitOnce.Do(func() { holder("end") })
	os.Exit(code)
}

func out(format string, a ...any) {
	outMu.Lock()
	defer outMu.Unlock()
	fmt.Fprintf(os.Stdout, format, a...)
}

func appendFile(file, s string) {
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, file), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(s)
}

func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, name+":", err)
	exit(1)
}

// compactTranscript rewrites the transcript without its snapshot lines, in
// place: shorter, so a reader sees it truncated and reads it again.
func compactTranscript() {
	tmu.Lock()
	defer tmu.Unlock()
	b, err := os.ReadFile(trans)
	if err != nil {
		return
	}
	var kept []byte
	for _, l := range bytes.SplitAfter(b, []byte("\n")) {
		if !bytes.Contains(l, []byte(`"type":"file-history-snapshot"`)) {
			kept = append(kept, l...)
		}
	}
	os.WriteFile(trans, kept, 0o644)
	appendFile(name+".input", "COMPACTED\n")
}
