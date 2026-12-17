package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

const (
	startTime = 60 * time.Second // to answer initialize
	syncTime  = 10 * time.Second // to take the texts sent to it
	stopTime  = time.Second      // to shut down, and then to exit
)

// Doc is a file open in an editor, whose text is the one that counts rather
// than the disk's.
type Doc struct {
	Path string
	// ID and Version tell one text of the file from another.
	ID      any
	Version uint64
	Text    func() string // called off the UI thread
}

type openDoc struct {
	id      any
	version uint64
	n       int // the version the server was told
	text    string
}

// session is one running server.
type session struct {
	target Target
	idle   *time.Timer // guarded by the Manager's mu, as the next two are
	used   time.Time
	busy   int

	cmd    *exec.Cmd
	stdin  io.Closer
	stderr tail
	conn   *jsonrpc.Conn
	caps   map[string]json.RawMessage

	ctx    context.Context // ends when a session still starting is given up
	cancel context.CancelFunc
	ready  chan struct{} // closed once it started, or did not (failed)
	failed error
	gone   chan struct{} // closed once the process has ended
	kill   func()

	syncing chan struct{} // held while texts are sent, so they stay in order
	docs    map[string]*openDoc
	scanned time.Time
	stamps  map[string]fileStamp

	mu       sync.Mutex
	progress map[string]bool
	changed  func()
}

// tail keeps the end of what a server writes to its standard error.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - 8<<10; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
	return editorx.Clip(strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:]), 200)
}

// run starts the process and goes through the handshake.
func (s *session) run(env []string) error {
	t := s.target
	s.stamps, s.scanned = t.Server.scan(s.ctx, t.Root), time.Now()
	cmd := exec.Command(t.Bin, t.Args...)
	cmd.Dir, cmd.Env, cmd.Stderr, cmd.WaitDelay = t.Root, env, &s.stderr, time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		close(s.gone)
		return err
	}
	// Not StdoutPipe: a child that outlives the server may hold the write
	// end, and its end must still be noticed.
	out, w, err := os.Pipe()
	if err != nil {
		stdin.Close()
		close(s.gone)
		return err
	}
	cmd.Stdout = w
	proctree.OwnProcessGroup(cmd)
	proctree.NoWindow(cmd)
	err = proctree.StartContained(cmd)
	w.Close()
	if err != nil {
		stdin.Close()
		out.Close()
		close(s.gone)
		return err
	}
	s.cmd, s.stdin = cmd, stdin
	s.kill = sync.OnceFunc(func() { proctree.EndContained(cmd) })
	s.conn = jsonrpc.New(newFrameReader(out), frameWriter{stdin}, s)
	go func() {
		_ = s.conn.Serve(context.Background())
		// Nothing can talk to it any more.
		select {
		case <-s.gone:
		case <-time.After(stopTime):
			s.kill()
		}
	}()
	go func() {
		_ = cmd.Wait()
		s.kill()
		out.Close()
		close(s.gone)
	}()

	ctx, cancel := context.WithTimeout(s.ctx, startTime)
	defer cancel()
	uri := pathURI(t.Root)
	params := map[string]any{
		"processId": os.Getpid(), "clientInfo": map[string]any{"name": "Alcove"},
		"rootPath": t.Root, "rootUri": uri,
		"workspaceFolders": s.folders(), "capabilities": capabilities,
	}
	if t.Server.options != nil {
		params["initializationOptions"] = t.Server.options
	}
	var r struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if err := s.conn.Call(ctx, "initialize", params, &r); err != nil {
		s.kill()
		<-s.gone
		if why := s.stderr.last(); why != "" {
			return errors.New(why)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("启动超时")
		}
		if errors.Is(err, jsonrpc.ErrClosed) {
			return errors.New("启动后就退出了")
		}
		return err
	}
	s.caps = r.Capabilities
	return s.conn.Notify(ctx, "initialized", struct{}{})
}

var capabilities = map[string]any{
	"general": map[string]any{"positionEncodings": []string{"utf-16"}},
	"window":  map[string]any{"workDoneProgress": true},
	"workspace": map[string]any{
		"workspaceFolders": true, "configuration": true,
		"didChangeWatchedFiles": map[string]any{"dynamicRegistration": true},
	},
	"textDocument": map[string]any{
		"synchronization": map[string]any{"dynamicRegistration": false},
		"definition":      map[string]any{"linkSupport": true},
		"references":      map[string]any{},
		"hover":           map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
		"documentSymbol":  map[string]any{"hierarchicalDocumentSymbolSupport": true},
	},
}

func (s *session) folders() []any {
	return []any{map[string]any{"uri": pathURI(s.target.Root), "name": filepath.Base(s.target.Root)}}
}

// Request answers what the server asks of an editor.
func (s *session) Request(_ context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "workspace/configuration":
		var p struct {
			Items []struct {
				Section string `json:"section"`
			} `json:"items"`
		}
		_ = json.Unmarshal(params, &p)
		out := make([]any, len(p.Items))
		for i, item := range p.Items {
			if item.Section == s.target.Server.Name {
				out[i] = s.target.Server.options
			}
		}
		return out, nil
	case "workspace/workspaceFolders":
		return s.folders(), nil
	case "workspace/applyEdit":
		return map[string]any{"applied": false}, nil
	case "client/registerCapability", "client/unregisterCapability", "window/workDoneProgress/create", "window/showMessageRequest":
		return nil, nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "method not found: " + method}
}

// Notify keeps count of the server's long work, as indexing.
func (s *session) Notify(method string, params json.RawMessage) {
	if method != "$/progress" {
		return
	}
	var p struct {
		Token json.RawMessage `json:"token"`
		Value struct {
			Kind string `json:"kind"`
		} `json:"value"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	was := len(s.progress) > 0
	switch p.Value.Kind {
	case "begin":
		s.progress[string(p.Token)] = true
	case "end":
		delete(s.progress, string(p.Token))
	}
	is := len(s.progress) > 0
	s.mu.Unlock()
	if was != is {
		s.changed()
	}
}

func (s *session) indexing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.progress) > 0
}

func (s *session) provides(capability string) bool {
	v := bytes.TrimSpace(s.caps[capability])
	return len(v) > 0 && !bytes.Equal(v, []byte("null")) && !bytes.Equal(v, []byte("false"))
}

// sync brings what the server knows in line with the editors' texts and the
// files on disk, and returns the texts by path. ctx bounds only the wait for
// another sync: one under way is finished, as half of it would leave the
// server with the wrong texts.
func (s *session) sync(ctx context.Context, docs []Doc) (map[string]string, error) {
	select {
	case s.syncing <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.syncing }()
	ctx, cancel := context.WithTimeout(context.Background(), syncTime)
	defer cancel()
	texts, err := s.send(ctx, docs)
	if err != nil {
		s.kill()
	}
	return texts, err
}

func (s *session) send(ctx context.Context, docs []Doc) (map[string]string, error) {
	if time.Since(s.scanned) >= scanEvery {
		now := s.target.Server.scan(ctx, s.target.Root)
		if ev := changes(s.stamps, now); len(ev) > 0 {
			if err := s.conn.Notify(ctx, "workspace/didChangeWatchedFiles", map[string]any{"changes": ev}); err != nil {
				return nil, err
			}
		}
		if now != nil {
			s.stamps = now
		}
		s.scanned = time.Now()
	}
	texts := map[string]string{}
	for _, d := range docs {
		path := filepath.Clean(d.Path)
		lang := s.target.Server.languageID(path)
		if _, twice := texts[path]; twice || lang == "" {
			continue
		}
		o := s.docs[path]
		if o != nil && o.id == d.ID && o.version == d.Version {
			texts[path] = o.text
			continue
		}
		text := d.Text()
		texts[path] = text
		doc := map[string]any{"uri": pathURI(path)}
		var err error
		if o == nil {
			o = &openDoc{n: 1}
			s.docs[path] = o
			doc["languageId"], doc["version"], doc["text"] = lang, o.n, text
			err = s.conn.Notify(ctx, "textDocument/didOpen", map[string]any{"textDocument": doc})
		} else if o.text != text {
			o.n++
			doc["version"] = o.n
			err = s.conn.Notify(ctx, "textDocument/didChange", map[string]any{
				"textDocument": doc, "contentChanges": []any{map[string]any{"text": text}},
			})
		}
		if err != nil {
			return nil, err
		}
		o.id, o.version, o.text = d.ID, d.Version, text
	}
	for path := range s.docs {
		if _, open := texts[path]; open {
			continue
		}
		delete(s.docs, path)
		if err := s.conn.Notify(ctx, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": pathURI(path)}}); err != nil {
			return nil, err
		}
	}
	return texts, nil
}

// stop ends the server: asked first, then not.
func (s *session) stop() {
	select {
	case <-s.ready:
	default:
		s.cancel()
		<-s.ready
	}
	if s.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopTime)
	if s.failed == nil && s.conn.Call(ctx, "shutdown", nil, nil) == nil {
		_ = s.conn.Notify(ctx, "exit", nil)
		select {
		case <-s.gone:
		case <-ctx.Done():
		}
	}
	cancel()
	s.kill()
	s.stdin.Close()
	<-s.gone
}
