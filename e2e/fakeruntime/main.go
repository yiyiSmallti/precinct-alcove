// Command fakeruntime is a minimal runtime-protocol process for the e2e
// suite: it answers initialize, idles, exits on shutdown, and records its
// environment. FAKE_RUNTIME_ENV_DUMP names the file the environment (one
// KEY=VALUE per line) is written to at start.
//
// Sessions are minimal but real: session/prompt answers at once, notes
// "prompt <session> <unix-nano>" in FAKE_RUNTIME_LOG, and the session is
// busy for FAKE_RUNTIME_BUSY_MS; session/wait answers when it goes idle.
// FAKE_RUNTIME_STATUS reports session.status running and idle as dsh does.
// FAKE_RUNTIME_BRIDGE connects to Alcove's bridge as the executors' bundle
// does, which is how a session.cancel gets here.
// FAKE_RUNTIME_PROMPT_HANG makes session/prompt never answer (an executor
// that stopped responding).
// With FAKE_RUNTIME_WRITE set, each prompt also writes out-<session>.txt
// (the prompt text) into the session's working directory. A prompt that
// starts with "#script" is a list of file operations done in the working
// directory before the turn (runScript): the scripted executor of the
// session-layer e2e (ADR 0015).
//
// As a native executor (ADR 0011 handover, ADR 0014 phase 2) it keeps an
// agent session per session: session/resume with agentSessionId adopts
// one and answers it back (without, it answers the one it has),
// session/release lets it go; both are noted in FAKE_RUNTIME_LOG. A
// prompt to a session with an agent session runs FAKE_RUNTIME_AGENT
// -p --resume <agent session> <text> in the working directory, as the
// claude-code adapter runs claude. With FAKE_RUNTIME_FORK set it answers
// session/fork too, noting "fork <old> <new> <keep> <drop>"; without, the
// method is not found, as for an executor that cannot fork.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type handler struct {
	conn  *jsonrpc.Conn
	mu    sync.Mutex
	busy  map[string]time.Time // session -> idle at
	cwd   string
	agent map[string]string // session -> agent session
	turns map[string]int    // session -> turns answered with a scripted reply
}

func (h *handler) log(line string) {
	if f := os.Getenv("FAKE_RUNTIME_LOG"); f != "" {
		if fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fh.WriteString(line + "\n")
			fh.Close()
		}
	}
}

func (h *handler) Request(_ context.Context, method string, params json.RawMessage) (any, error) {
	if os.Getenv("FAKE_RUNTIME_TRACE") != "" {
		h.log(fmt.Sprintf("request %s %.120s", method, params))
	}
	switch method {
	case "initialize":
		var init struct {
			Cwd string `json:"cwd"`
		}
		json.Unmarshal(params, &init)
		h.mu.Lock()
		h.cwd = init.Cwd
		h.mu.Unlock()
		return map[string]any{"serverInfo": map[string]string{"name": "fakeruntime", "version": "1.0.0"}, "capabilities": map[string]any{}}, nil
	case "shutdown":
		go func() { os.Exit(0) }()
		return map[string]any{}, nil
	case "session/prompt":
		if os.Getenv("FAKE_RUNTIME_PROMPT_HANG") != "" {
			// An executor that took the session but never accepts a prompt.
			select {}
		}
		var req struct {
			SessionID string `json:"sessionId"`
			Blocks    []struct {
				Text string `json:"text"`
			} `json:"contentBlocks"`
		}
		json.Unmarshal(params, &req)
		now := time.Now()
		busy, _ := strconv.Atoi(os.Getenv("FAKE_RUNTIME_BUSY_MS"))
		// FAKE_RUNTIME_BUSY_FILE, when it holds a number, is the busy time
		// of the prompts from now on: a test slows one turn down.
		if f := os.Getenv("FAKE_RUNTIME_BUSY_FILE"); f != "" {
			if raw, err := os.ReadFile(f); err == nil {
				if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
					busy = n
				}
			}
		}
		h.mu.Lock()
		if h.busy == nil {
			h.busy = map[string]time.Time{}
		}
		h.busy[req.SessionID] = now.Add(time.Duration(busy) * time.Millisecond)
		h.mu.Unlock()
		text := ""
		if len(req.Blocks) > 0 {
			text = req.Blocks[0].Text
		}
		if os.Getenv("FAKE_RUNTIME_WRITE") != "" {
			h.mu.Lock()
			dir := h.cwd
			h.mu.Unlock()
			if dir == "" {
				dir, _ = os.Getwd()
			}
			os.WriteFile(filepath.Join(dir, "out-"+req.SessionID+".txt"), []byte(text), 0o644)
		}
		h.mu.Lock()
		agentSession, dir := h.agent[req.SessionID], h.cwd
		h.mu.Unlock()
		if bin := os.Getenv("FAKE_RUNTIME_AGENT"); bin != "" && agentSession != "" {
			cmd := exec.Command(bin, "-p", "--resume", agentSession, text)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				h.log(fmt.Sprintf("agent-error %s %v %s", req.SessionID, err, out))
			}
		}
		if strings.HasPrefix(text, "#script\n") {
			h.mu.Lock()
			dir := h.cwd
			h.mu.Unlock()
			runScript(dir, text)
		}
		if f := os.Getenv("FAKE_RUNTIME_LOG"); f != "" {
			h.mu.Lock()
			cwd := h.cwd
			h.mu.Unlock()
			line := fmt.Sprintf("prompt %s %d %s\ncwd %s %s\n", req.SessionID, now.UnixNano(), strings.ReplaceAll(text, "\n", "\\n"), req.SessionID, cwd)
			if fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				fh.WriteString(line)
				fh.Close()
			}
		}
		if reply := scriptedReply(text); reply != "" {
			h.mu.Lock()
			if h.turns == nil {
				h.turns = map[string]int{}
			}
			h.turns[req.SessionID]++
			turn := h.turns[req.SessionID]
			h.mu.Unlock()
			h.conn.Notify(context.Background(), "session.event", map[string]any{"sessionId": req.SessionID, "event": map[string]any{
				"type": "assistant/message", "seq": turn,
				"data": map[string]any{"turn": turn, "step": 0, "usage": map[string]int{"outputTokens": envInt("FAKE_RUNTIME_TOKENS")}, "message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": reply}}}},
			}})
		}
		if os.Getenv("FAKE_RUNTIME_STATUS") != "" {
			// Reported as dsh does, so Alcove sees the process busy.
			h.conn.Notify(context.Background(), "session.status", map[string]string{"sessionId": req.SessionID, "status": "running"})
			go func() {
				time.Sleep(time.Duration(busy) * time.Millisecond)
				h.conn.Notify(context.Background(), "session.status", map[string]string{"sessionId": req.SessionID, "status": "idle"})
			}()
		}
		return map[string]any{"messageId": fmt.Sprintf("msg-%d", now.UnixNano())}, nil
	case "session/wait":
		var req struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(params, &req)
		for {
			h.mu.Lock()
			until := h.busy[req.SessionID]
			h.mu.Unlock()
			if !time.Now().Before(until) {
				return map[string]any{}, nil
			}
			time.Sleep(20 * time.Millisecond)
		}
	case "session/resume":
		var req struct {
			SessionID      string `json:"sessionId"`
			AgentSessionID string `json:"agentSessionId"`
		}
		json.Unmarshal(params, &req)
		h.mu.Lock()
		if h.agent == nil {
			h.agent = map[string]string{}
		}
		if req.AgentSessionID != "" {
			h.agent[req.SessionID] = req.AgentSessionID
		}
		got := h.agent[req.SessionID]
		h.mu.Unlock()
		h.log(fmt.Sprintf("resume %s %s %d", req.SessionID, got, time.Now().UnixNano()))
		if got == "" {
			return map[string]any{"sessionId": req.SessionID}, nil
		}
		return map[string]any{"sessionId": req.SessionID, "agentSessionId": got}, nil
	case "session/fork":
		// Only with FAKE_RUNTIME_FORK: an executor whose agent can fork a
		// session at a turn (Claude's forkSession, Codex's thread/fork).
		if os.Getenv("FAKE_RUNTIME_FORK") == "" {
			break
		}
		var req struct {
			SessionID    string `json:"sessionId"`
			NewSessionID string `json:"newSessionId"`
			KeepTurns    int    `json:"keepTurns"`
			DropTurns    int    `json:"dropTurns"`
		}
		json.Unmarshal(params, &req)
		agent := "agent-" + req.NewSessionID
		h.mu.Lock()
		if h.agent == nil {
			h.agent = map[string]string{}
		}
		h.agent[req.NewSessionID] = agent
		h.mu.Unlock()
		h.log(fmt.Sprintf("fork %s %s %d %d", req.SessionID, req.NewSessionID, req.KeepTurns, req.DropTurns))
		return map[string]any{"sessionId": req.NewSessionID, "agentSessionId": agent}, nil
	case "session/release":
		var req struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(params, &req)
		h.mu.Lock()
		got := h.agent[req.SessionID]
		h.mu.Unlock()
		h.log(fmt.Sprintf("release %s %s %d", req.SessionID, got, time.Now().UnixNano()))
		return map[string]any{}, nil
	case "session/cancel", "session.cancel": // the second over the bridge
		// A cancelled turn ends now, as a real runtime's does.
		var req struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(params, &req)
		h.mu.Lock()
		was := time.Now().Before(h.busy[req.SessionID])
		delete(h.busy, req.SessionID)
		h.mu.Unlock()
		if os.Getenv("FAKE_RUNTIME_STATUS") != "" {
			h.conn.Notify(context.Background(), "session.status", map[string]string{"sessionId": req.SessionID, "status": "idle"})
		}
		return map[string]any{"cancelled": was}, nil
	case "session/working-directory/set":
		var req struct {
			Path string `json:"path"`
		}
		json.Unmarshal(params, &req)
		h.mu.Lock()
		h.cwd = req.Path
		h.mu.Unlock()
		return map[string]any{"cwd": req.Path}, nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
}

func envInt(name string) int {
	n, _ := strconv.Atoi(os.Getenv(name))
	return n
}

func (*handler) Notify(string, json.RawMessage) {}

// attach connects to the bridge Alcove gave this process.
func (h *handler) attach(ctx context.Context) error {
	nc, err := hostipc.Dial(ctx, os.Getenv("ALCOVE_BRIDGE_HOST"))
	if err != nil {
		return err
	}
	bridge := jsonrpc.New(nc, nc, h)
	go bridge.Serve(ctx)
	return bridge.Call(ctx, "host.hello", hostipc.Hello{Protocol: runtime.BridgeProtocol + "/1", Token: os.Getenv("ALCOVE_BRIDGE_HOST_TOKEN"), PID: os.Getpid()}, nil)
}

// scriptedReply is the answer FAKE_RUNTIME_REPLIES (a JSON array of
// [substring, reply] pairs) gives a prompt: the first pair whose substring
// the prompt holds. "" when none.
func scriptedReply(prompt string) string {
	var pairs [][2]string
	if json.Unmarshal([]byte(os.Getenv("FAKE_RUNTIME_REPLIES")), &pairs) != nil {
		return ""
	}
	for _, p := range pairs {
		if strings.Contains(prompt, p[0]) {
			return p[1]
		}
	}
	return ""
}

func main() {
	// FAKE_RUNTIME_PID_FILE gets "<pid> <cwd>" appended at start, so a test
	// can tell this process has exited.
	if f := os.Getenv("FAKE_RUNTIME_PID_FILE"); f != "" {
		if fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			wd, _ := os.Getwd()
			fmt.Fprintf(fh, "%d %s\n", os.Getpid(), wd)
			fh.Close()
		}
	}
	if f := os.Getenv("FAKE_RUNTIME_ENV_DUMP"); f != "" {
		var b strings.Builder
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if strings.HasPrefix(k, "ALCOVE_") || strings.HasPrefix(k, "PRECINCT_") || strings.HasPrefix(k, "DSH_") || strings.HasPrefix(k, "ORIEL_") || netproxy.IsVariable(k) {
				b.WriteString(netproxy.Redact(kv) + "\n")
			}
		}
		os.WriteFile(f, []byte(b.String()), 0o600)
	}
	h := &handler{}
	conn := jsonrpc.New(os.Stdin, os.Stdout, h)
	h.conn = conn
	if os.Getenv("FAKE_RUNTIME_BRIDGE") != "" {
		if err := h.attach(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, "bridge:", err)
			os.Exit(1)
		}
	}
	if err := conn.Serve(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// runScript carries out a "#script" prompt, one operation a line:
//
//	write <rel> <go-quoted text>     replace a file
//	append <rel> <go-quoted text>    add to a file
//	rm <rel>                         remove a file
//	copy <abs source> <rel>          copy a file in (a binary one)
//	abswrite <abs> <go-quoted text>  write outside the working directory
//
// A failed operation is noted on stderr and in <dir>/.script-errors.
func runScript(dir, text string) {
	var errs []string
	for _, line := range strings.Split(text, "\n")[1:] {
		op, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		path, arg, _ := strings.Cut(rest, " ")
		var err error
		target := filepath.Join(dir, filepath.FromSlash(path))
		switch op {
		case "":
			continue
		case "write", "append", "abswrite":
			var body string
			if body, err = strconv.Unquote(arg); err != nil {
				break
			}
			if op == "abswrite" {
				target = path
			}
			os.MkdirAll(filepath.Dir(target), 0o755)
			flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
			if op == "append" {
				flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
			}
			var f *os.File
			if f, err = os.OpenFile(target, flag, 0o644); err == nil {
				_, err = f.WriteString(body)
				f.Close()
			}
		case "rm":
			err = os.Remove(target)
		case "copy":
			var raw []byte
			if raw, err = os.ReadFile(path); err == nil {
				target = filepath.Join(dir, filepath.FromSlash(arg))
				os.MkdirAll(filepath.Dir(target), 0o755)
				err = os.WriteFile(target, raw, 0o644)
			}
		default:
			err = fmt.Errorf("unknown operation %q", op)
		}
		if err != nil {
			errs = append(errs, line+": "+err.Error())
			fmt.Fprintln(os.Stderr, "script:", line, err)
		}
	}
	if len(errs) > 0 {
		os.WriteFile(filepath.Join(dir, ".script-errors"), []byte(strings.Join(errs, "\n")+"\n"), 0o644)
	}
}
