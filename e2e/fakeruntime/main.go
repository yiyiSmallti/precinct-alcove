// Command fakeruntime is a minimal runtime-protocol process for the e2e
// suite: it answers initialize, idles, exits on shutdown, and records its
// environment. FAKE_RUNTIME_ENV_DUMP names the file the environment (one
// KEY=VALUE per line) is written to at start.
//
// Sessions are minimal but real: session/prompt answers at once, notes
// "prompt <session> <unix-nano>" in FAKE_RUNTIME_LOG, and the session is
// busy for FAKE_RUNTIME_BUSY_MS; session/wait answers when it goes idle.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

type handler struct {
	mu   sync.Mutex
	busy map[string]time.Time // session -> idle at
}

func (h *handler) Request(_ context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "initialize":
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
		if f := os.Getenv("FAKE_RUNTIME_LOG"); f != "" {
			text := ""
			if len(req.Blocks) > 0 {
				text = req.Blocks[0].Text
			}
			line := fmt.Sprintf("prompt %s %d %s\n", req.SessionID, now.UnixNano(), text)
			if fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				fh.WriteString(line)
				fh.Close()
			}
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
		return map[string]any{}, nil
	case "session/working-directory/set":
		var req struct {
			Path string `json:"path"`
		}
		json.Unmarshal(params, &req)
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
			if strings.HasPrefix(k, "ALCOVE_") || strings.HasPrefix(k, "PRECINCT_") || strings.HasPrefix(k, "DSH_") || strings.HasPrefix(k, "ORIEL_") {
				b.WriteString(kv + "\n")
			}
		}
		os.WriteFile(f, []byte(b.String()), 0o600)
	}
	conn := jsonrpc.New(os.Stdin, os.Stdout, &handler{})
	if err := conn.Serve(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
