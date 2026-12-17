package termsess

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// Hook is one call of the agent's hooks, as the hook script hands it over
// the session's socket: the event (claude's names: SessionStart,
// UserPromptSubmit, PermissionRequest, Notification, Stop) and the payload
// the agent gave the hook. A PermissionRequest waits for Answer or Abstain;
// the others are answered at once.
type Hook struct {
	Event   string          `json:"event"`
	Session string          `json:"session"`
	Payload json.RawMessage `json:"payload"`

	conn net.Conn
	once sync.Once
}

// Answer gives the agent the hook's output (written to the hook's stdout)
// and ends the call.
func (h *Hook) Answer(out []byte) {
	h.once.Do(func() {
		if h.conn != nil {
			h.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			h.conn.Write(out)
			h.conn.Close()
		}
	})
}

// Abstain ends the call without a decision: the TUI asks as it would
// without the hook.
func (h *Hook) Abstain() { h.Answer(nil) }

// Field is a string field of the payload, or "".
func (h *Hook) Field(key string) string {
	var m map[string]any
	json.Unmarshal(h.Payload, &m)
	s, _ := m[key].(string)
	return s
}

// Server is a session's hook socket.
type Server struct {
	// Addr is the socket's path (a named pipe on Windows), for
	// ALCOVE_TERMINAL_SOCKET.
	Addr string
	ln   net.Listener
}

// SocketPath is where dir's session listens: in dir when the path fits a
// Unix socket's limit, else under the system's temporary directory, named
// after dir; a named pipe on Windows.
func SocketPath(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	short := hex.EncodeToString(sum[:8])
	if runtime.GOOS == "windows" {
		return `\\.\pipe\alcove-term-` + short
	}
	p := filepath.Join(dir, "hook.sock")
	if len(p) < 100 {
		return p
	}
	return filepath.Join(os.TempDir(), "alcove-term-"+short+".sock")
}

// Listen opens dir's session socket; each hook call goes to handle on a
// goroutine of its own.
func Listen(dir string, handle func(*Hook)) (*Server, error) {
	addr := SocketPath(dir)
	ln, err := listen(addr)
	if err != nil {
		return nil, err
	}
	s := &Server{Addr: addr, ln: ln}
	go s.serve(handle)
	return s, nil
}

func (s *Server) serve(handle func(*Hook)) {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			line, err := bufio.NewReader(conn).ReadBytes('\n')
			conn.SetReadDeadline(time.Time{})
			h := &Hook{conn: conn}
			if err != nil || json.Unmarshal(line, h) != nil || h.Event == "" {
				conn.Close()
				return
			}
			handle(h)
		}()
	}
}

// Close stops listening; calls still waiting stay open until answered.
func (s *Server) Close() error {
	err := s.ln.Close()
	if runtime.GOOS != "windows" {
		os.Remove(s.Addr)
	}
	return err
}

// HookScript is the hook the agent runs, with the bundled Node: it hands
// the event and its payload to Alcove over ALCOVE_TERMINAL_SOCKET and, for
// a permission request, prints Alcove's answer. Without Alcove (no socket,
// no answer) it prints nothing, and the TUI goes on as without the hook.
const HookScript = `'use strict';
// Alcove terminal session hook (ADR 0014). Written by Alcove; do not edit.
const net = require('net');
const event = process.argv[2] || '';
const sock = process.env.ALCOVE_TERMINAL_SOCKET;
const statusOnly = event.startsWith('status-');
if (statusOnly) {
  // It only watches: no decision, and never in the agent's way for long.
  if (event === 'status-beforeSubmitPrompt') process.stdout.write('{"continue":true}\n');
  else if (process.argv[3] !== 'quiet') process.stdout.write('{}\n');
  setTimeout(() => process.exit(0), 3000);
}
// What a status hook passes on: what kind of wait it is, never the work.
function brief(p) {
  const s = (...v) => { const x = v.find((y) => typeof y === 'string'); return x ? x.slice(0, 300) : ''; };
  const i = (p && (p.tool_input || p.toolInput)) || {};
  if (!p || typeof p !== 'object') return {};
  return {
    notification_type: s(p.notification_type, p.notificationType),
    message: s(p.message), tool_name: s(p.tool_name, p.toolName),
    riskLevel: s(p.riskLevel, i.riskLevel),
    recoverable: p.recoverable === true, subagentType: s(p.subagentType, p.subagent_type),
  };
}
let input = '';
process.stdin.setEncoding('utf8');
process.stdin.on('data', (d) => { input += d; });
process.stdin.on('end', () => {
  if (!sock) process.exit(0);
  let payload = null;
  try { payload = JSON.parse(input); } catch (e) { payload = { raw: input }; }
  if (statusOnly) payload = brief(payload);
  const c = net.connect(sock);
  let out = '';
  c.on('connect', () => {
    c.write(JSON.stringify({ event, session: process.env.ALCOVE_TERMINAL_SESSION || '', payload }) + '\n');
  });
  c.setEncoding('utf8');
  c.on('data', (d) => { out += d; });
  c.on('end', () => { if (out.trim()) process.stdout.write(out.trim() + '\n'); process.exit(0); });
  c.on('error', () => process.exit(0));
});
`
