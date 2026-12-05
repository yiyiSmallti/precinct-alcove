//go:build !windows

package hostipc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// recHandler records attach and detach callbacks in order, and for each
// request whether its context ended after the peer left.
type recHandler struct {
	mu     sync.Mutex
	events []string
	seq    map[*Attachment][]string
	ended  chan bool
}

func (h *recHandler) note(a *Attachment, what string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, fmt.Sprintf("%s %s %p", what, a.Target, a))
	h.seq[a] = append(h.seq[a], what)
}

func (h *recHandler) OnAttach(a *Attachment)                      { h.note(a, "attach") }
func (h *recHandler) OnDetach(a *Attachment)                      { h.note(a, "detach") }
func (h *recHandler) Notify(*Attachment, string, json.RawMessage) {}
func (h *recHandler) Request(ctx context.Context, _ *Attachment, _ string, _ json.RawMessage) (any, error) {
	select {
	case <-ctx.Done():
		h.ended <- true
	case <-time.After(1500 * time.Millisecond):
		h.ended <- false
	}
	return nil, nil
}

// TestProp_NoAttachmentOutlivesItsConnection: clients that say host.hello
// and leave at any moment (before the answer, after it, after a request),
// several at once, one-time or reusable server: once every connection is
// gone the server holds no attachment for any of them, each attachment the
// handler saw was attached once and then detached once, and every request
// still running when its peer left sees its context end. Covers cda4871 (a
// hello still in flight when the connection was torn down attached a dead
// connection, never detached) and 2a6e686 (request contexts outlived the
// connection).
func TestProp_NoAttachmentOutlivesItsConnection(t *testing.T) { checkAttachments(t, false) }

// TestProp_DetachNeverPrecedesAttach: the handler sees OnAttach before
// OnDetach for every attachment. It does not on main: hello registers the
// attachment, releases the locks and only then calls OnAttach, while the
// connection's teardown can run OnDetach in between. Both handlers in the
// tree have empty OnAttach methods today, so nothing visible breaks yet.
func TestProp_DetachNeverPrecedesAttach(t *testing.T) {
	t.Skip(`NEW BUG: hostipc hello calls Handler.OnAttach after releasing s.mu/h.mu, so serveConn's teardown can call OnDetach for the same attachment first; counterexample: one client sends host.hello and closes at once (seen about 2 times in 3000 runs with -race -rapid.checks=300), callbacks "detach rt2 0xc0003a4000" then "attach rt2 0xc0003a4000"`)
	checkAttachments(t, true)
}

func checkAttachments(t *testing.T, order bool) {
	dir, err := os.MkdirTemp("", "hipc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	n := 0
	rapid.Check(t, func(t *rapid.T) {
		h := &recHandler{seq: map[*Attachment][]string{}, ended: make(chan bool, 16)}
		s := &Server{Protocol: "p", Majors: []string{"1"}, Handler: h, Reusable: rapid.Bool().Draw(t, "reusable")}
		n++
		if err := s.Listen(filepath.Join(dir, fmt.Sprintf("%d.sock", n))); err != nil {
			t.Fatal(err)
		}
		go s.Serve(context.Background())
		defer s.Close()

		type client struct {
			target, how string
			delay       time.Duration
		}
		var clients []client
		targets := map[string]bool{}
		for i, k := 0, rapid.IntRange(1, 4).Draw(t, "clients"); i < k; i++ {
			c := client{
				target: rapid.SampledFrom([]string{"rt1", "rt2"}).Draw(t, "target"),
				how:    rapid.SampledFrom([]string{"hello-close", "hello-answer-close", "hello-request-close"}).Draw(t, "how"),
				delay:  time.Duration(rapid.IntRange(0, 2000).Draw(t, "delayUS")) * time.Microsecond,
			}
			clients = append(clients, c)
			targets[c.target] = true
		}
		toks := make([]string, len(clients))
		for i, c := range clients {
			toks[i] = s.Issue(c.target)
		}
		requests := 0
		var wg sync.WaitGroup
		for i, c := range clients {
			if c.how == "hello-request-close" {
				requests++
			}
			wg.Add(1)
			go func(c client, tok string) {
				defer wg.Done()
				conn, err := net.Dial("unix", s.Endpoint())
				if err != nil {
					return
				}
				defer conn.Close()
				fmt.Fprintf(conn, `{"jsonrpc":"2.0","id":1,"method":"host.hello","params":{"protocol":"p/1","token":%q}}`+"\n", tok)
				time.Sleep(c.delay)
				if c.how == "hello-close" {
					return
				}
				conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				line, _ := bufio.NewReader(conn).ReadBytes('\n')
				if c.how == "hello-request-close" {
					var resp struct{ Error *json.RawMessage }
					if json.Unmarshal(line, &resp) != nil || resp.Error != nil {
						h.ended <- true // not attached: no request runs
						return
					}
					fmt.Fprint(conn, `{"jsonrpc":"2.0","id":2,"method":"approval.ask","params":{}}`+"\n")
				}
			}(c, toks[i])
		}
		wg.Wait()

		for i := 0; i < requests; i++ {
			select {
			case ok := <-h.ended:
				if !ok {
					t.Fatalf("a request kept a live context after its peer left")
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("request %d never ran", i)
			}
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			var stale []string
			for tg := range targets {
				if a := s.Attachment(tg); a != nil {
					stale = append(stale, "attached "+tg)
				}
				if len(s.Shared(tg)) > 0 {
					stale = append(stale, "shared "+tg)
				}
			}
			h.mu.Lock()
			for a, seq := range h.seq {
				if len(seq) != 2 || order && (seq[0] != "attach" || seq[1] != "detach") {
					stale = append(stale, fmt.Sprintf("%s %p callbacks %v", a.Target, a, seq))
				}
			}
			events := append([]string(nil), h.events...)
			h.mu.Unlock()
			if len(stale) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("after every client left: %v (callbacks %v)", stale, events)
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
}
