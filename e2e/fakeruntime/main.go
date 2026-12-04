// Command fakeruntime is a minimal runtime-protocol process for the e2e
// suite: it answers initialize, idles, exits on shutdown, and records its
// environment. FAKE_RUNTIME_ENV_DUMP names the file the environment (one
// KEY=VALUE per line) is written to at start.
//
// Sessions are minimal but real: session/prompt answers at once, notes
// "prompt <session> <unix-nano>" in FAKE_RUNTIME_LOG, and the session is
// busy for FAKE_RUNTIME_BUSY_MS; session/wait answers when it goes idle.
// FAKE_RUNTIME_STATUS reports session.status running and idle as dsh does.
// With FAKE_RUNTIME_WRITE set, each prompt also writes out-<session>.txt
// (the prompt text) into the session's working directory.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

type handler struct {
	conn *jsonrpc.Conn
	mu   sync.Mutex
	busy map[string]time.Time // session -> idle at
	cwd  string
}

func (h *handler) Request(_ context.Context, method string, params json.RawMessage) (any, error) {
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
		var req struct {
			SessionID string `json:"sessionId"`
			Blocks    []struct {
				Text string `json:"text"`
			} `json:"contentBlocks"`
		}
		json.Unmarshal(params, &req)
		now := time.Now()
		busy, _ := strconv.Atoi(os.Getenv("FAKE_RUNTIME_BUSY_MS"))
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
		if f := os.Getenv("FAKE_RUNTIME_LOG"); f != "" {
			line := fmt.Sprintf("prompt %s %d %s\n", req.SessionID, now.UnixNano(), text)
			if fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				fh.WriteString(line)
				fh.Close()
			}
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
		return map[string]any{}, nil
	case "session/cancel":
		// A cancelled turn ends now, as a real runtime's does.
		var req struct {
			SessionID string `json:"sessionId"`
		}
		json.Unmarshal(params, &req)
		h.mu.Lock()
		delete(h.busy, req.SessionID)
		h.mu.Unlock()
		return map[string]any{}, nil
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

func (*handler) Notify(string, json.RawMessage) {}

func main() {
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
	if err := conn.Serve(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
