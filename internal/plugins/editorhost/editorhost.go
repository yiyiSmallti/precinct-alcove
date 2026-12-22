// Package editorhost runs a plugin's own editor page (customEditors.entry):
// it serves the package's files to one web view on a loopback address of
// its own and keeps the document. The page gets the document, never its
// path; Alcove keeps the unsaved state, saves and settles conflicts.
//
// A plugin's page in the window (contributes.pages) is served the same way,
// with Config.Action set: its document is the read-only JSON its sidecar
// gives it, and what it asks for goes to the sidecar.
package editorhost

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MaxDocument bounds a document and an edit, text or bytes.
const MaxDocument = 64 << 20

// maxAction bounds what a page sends its sidecar with one action.
const maxAction = 1 << 20

// maxFile bounds one file of the package the page loads.
const maxFile = 32 << 20

//go:embed bridge.js
var bridge []byte

// The page may load its own package and nothing else: no network, frames,
// forms or plugins of the browser's.
const policy = "default-src 'none'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' data: blob:; connect-src 'self'; worker-src 'self' blob:; " +
	"frame-src 'none'; object-src 'none'; form-action 'none'; base-uri 'self'; frame-ancestors 'none'"

// Config is one editor for one file.
type Config struct {
	Root     string // the installed package's directory
	Entry    string // the page, relative to Root
	Text     bool   // the document is UTF-8 text
	FileType string // the suffix or name that matched
	ReadOnly bool
	Dark     bool
	Document []byte
	Changed  func()       // the page changed the document
	Save     func()       // the page's ⌘S / Ctrl+S
	Log      func(string) // the page's errors
	// Action makes it a page of the window, not an editor: it takes what the
	// page asks of its plugin's sidecar, answering once that has.
	Action func(name string, payload json.RawMessage) error
}

type event struct {
	Seq  uint64 `json:"seq"`
	Type string `json:"type"` // document, theme or flush
	Dark bool   `json:"dark"`
	ID   uint64 `json:"id,omitempty"`
}

// Session is a running editor.
type Session struct {
	cfg   Config
	token string
	root  *os.Root
	srv   *http.Server
	host  string

	mu      sync.Mutex
	doc     []byte
	version uint64 // documents Alcove sent; a page's own edits do not count
	rev     uint64 // edits taken
	saved   uint64 // rev on disk
	dark    bool
	seq     uint64
	events  []event
	wake    chan struct{}
	polling int
	polled  time.Time
	flushes map[uint64]chan error
	closed  bool
}

// New starts an editor; Close ends it.
func New(cfg Config) (*Session, error) {
	if len(cfg.Document) > MaxDocument {
		return nil, errors.New("文件超过 64 MiB，网页编辑器打不开")
	}
	if cfg.Text && !utf8.Valid(cfg.Document) {
		return nil, errors.New("文件不是 UTF-8 文本")
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(cfg.Root)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		root.Close()
		return nil, err
	}
	s := &Session{cfg: cfg, token: hex.EncodeToString(raw), root: root, host: ln.Addr().String(),
		doc: cfg.Document, version: 1, dark: cfg.Dark, wake: make(chan struct{}), flushes: map[uint64]chan error{}}
	s.srv = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go s.srv.Serve(ln)
	return s, nil
}

// Close stops serving and lets a waiting Flush go.
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.wake)
	for id, ch := range s.flushes {
		ch <- errors.New("编辑器已关闭")
		delete(s.flushes, id)
	}
	s.mu.Unlock()
	s.srv.Close()
	s.root.Close()
}

// Base is the address every page of this editor is under.
func (s *Session) Base() string { return "http://" + s.host + "/" + s.token + "/" }

// URL is the editor's page.
func (s *Session) URL() string { return s.Base() + "files/" + s.cfg.Entry }

// Dirty reports edits not marked saved.
func (s *Session) Dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev != s.saved
}

// Content is the document now, and the edit it is as of, for MarkSaved.
func (s *Session) Content() ([]byte, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doc, s.rev
}

// MarkSaved says the document as of rev is on disk; false when the page
// changed it since, so that it is still unsaved.
func (s *Session) MarkSaved(rev uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rev != rev {
		return false
	}
	s.saved = rev
	return true
}

// Replace gives the page the file as it is on disk now.
func (s *Session) Replace(doc []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.doc = doc
	s.version++
	s.rev++
	s.saved = s.rev
	s.push(event{Type: "document"})
}

// SetDark tells the page the window's appearance.
func (s *Session) SetDark(dark bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dark != dark {
		s.dark = dark
		s.push(event{Type: "theme", Dark: dark})
	}
}

// push queues ev for the page. The caller holds s.mu.
func (s *Session) push(ev event) {
	if s.closed {
		return
	}
	s.seq++
	ev.Seq = s.seq
	s.events = append(s.events, ev)
	if len(s.events) > 64 {
		s.events = s.events[1:]
	}
	close(s.wake)
	s.wake = make(chan struct{})
}

// Flush has the page send an edit it still holds. A page that is not
// running (its web view shows another file) holds none.
func (s *Session) Flush(ctx context.Context) error {
	s.mu.Lock()
	if s.closed || s.polling == 0 && time.Since(s.polled) > 2*time.Second {
		s.mu.Unlock()
		return nil
	}
	ch := make(chan error, 1)
	id := s.seq + 1
	s.flushes[id] = ch
	s.push(event{Type: "flush", ID: id})
	s.mu.Unlock()
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.flushes, id)
		s.mu.Unlock()
		return errors.New("编辑器没有及时交出最后的修改")
	}
}

func (s *Session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	token, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// A name that resolves here, or a page of another origin, is not ours.
	if r.Host != s.host || subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+s.host {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	get := r.Method == http.MethodGet
	if name, ok := strings.CutPrefix(rest, "files/"); ok && get {
		s.file(w, r, name)
		return
	}
	if !get && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	switch r.Method + " " + rest {
	case "GET bridge.js":
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(bridge)
	case "GET document":
		s.mu.Lock()
		doc, version, dark := s.doc, s.version, s.dark
		seq := s.seq
		s.polled = time.Now() // it asks for events next: Flush waits for it
		s.mu.Unlock()
		kind := "bytes"
		if s.cfg.Text {
			kind = "text"
		}
		info, _ := json.Marshal(map[string]any{"version": version, "readOnly": s.cfg.ReadOnly, "kind": kind, "fileType": s.cfg.FileType, "dark": dark, "seq": seq, "page": s.cfg.Action != nil})
		h.Set("X-Document", string(info))
		h.Set("Content-Type", "application/octet-stream")
		w.Write(doc)
	case "GET events":
		s.poll(w, r)
	case "POST edit":
		s.edit(w, r)
	case "POST flushed":
		id, _ := strconv.ParseUint(r.URL.Query().Get("id"), 10, 64)
		why, _ := io.ReadAll(io.LimitReader(r.Body, 500))
		s.mu.Lock()
		ch := s.flushes[id]
		delete(s.flushes, id)
		s.mu.Unlock()
		if ch != nil {
			var err error
			if len(why) > 0 {
				err = errors.New("编辑器报告：" + strings.ToValidUTF8(string(why), ""))
			}
			ch <- err
		}
	case "POST action":
		s.action(w, r)
	case "POST save":
		if s.cfg.Save != nil && !s.cfg.ReadOnly {
			go s.cfg.Save()
		}
	case "POST log":
		line, _ := io.ReadAll(io.LimitReader(r.Body, 500))
		if s.cfg.Log != nil {
			s.cfg.Log(strings.ToValidUTF8(string(line), ""))
		}
	default:
		http.NotFound(w, r)
	}
}

// poll answers with the events after ?after=, waiting for one.
func (s *Session) poll(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()
	s.mu.Lock()
	s.polling++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.polling--
		s.polled = time.Now()
		s.mu.Unlock()
	}()
	for {
		s.mu.Lock()
		out := []event{}
		for _, ev := range s.events {
			if ev.Seq > after {
				out = append(out, ev)
			}
		}
		wake, closed := s.wake, s.closed
		s.mu.Unlock()
		if len(out) > 0 || closed {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(out)
			return
		}
		select {
		case <-wake:
		case <-timer.C:
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte("[]"))
			return
		case <-r.Context().Done():
			return
		}
	}
}

var actionName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func (s *Session) action(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if s.cfg.Action == nil || !actionName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxAction+1))
	switch {
	case err != nil:
		http.Error(w, "unavailable", http.StatusBadRequest)
		return
	case len(data) > maxAction:
		http.Error(w, "too_large", http.StatusRequestEntityTooLarge)
		return
	case !json.Valid(data):
		http.Error(w, "invalid_json", http.StatusBadRequest)
		return
	}
	if err := s.cfg.Action(name, data); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func (s *Session) edit(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ReadOnly {
		http.Error(w, "not_permitted", http.StatusForbidden)
		return
	}
	base, _ := strconv.ParseUint(r.URL.Query().Get("base"), 10, 64)
	data, err := io.ReadAll(io.LimitReader(r.Body, MaxDocument+1))
	switch {
	case err != nil:
		http.Error(w, "unavailable", http.StatusBadRequest)
		return
	case len(data) > MaxDocument:
		http.Error(w, "too_large", http.StatusRequestEntityTooLarge)
		return
	case s.cfg.Text && !utf8.Valid(data):
		http.Error(w, "invalid_text", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if base != s.version {
		s.mu.Unlock()
		http.Error(w, "conflict", http.StatusConflict)
		return
	}
	changed := !bytes.Equal(data, s.doc)
	if changed {
		s.doc = data
		s.rev++
	}
	s.mu.Unlock()
	if changed && s.cfg.Changed != nil {
		s.cfg.Changed()
	}
}

func (s *Session) file(w http.ResponseWriter, r *http.Request, name string) {
	if name == "" || strings.Contains(name, `\`) || path.Clean(name) != name {
		http.NotFound(w, r)
		return
	}
	f, err := s.root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxFile {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(path.Ext(name))
	w.Header().Set("Content-Type", contentType(ext))
	if ext != ".html" {
		http.ServeContent(w, r, "", time.Time{}, f)
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Write(withBridge(data, "/"+s.token+"/bridge.js"))
}

// withBridge loads the document API before any script of the page's.
func withBridge(page []byte, src string) []byte {
	tag := []byte(`<script src="` + src + `"></script>`)
	low := bytes.ToLower(page)
	for _, open := range []string{"<head", "<html", "<!doctype"} {
		i := bytes.Index(low, []byte(open))
		if i >= 0 && i+len(open) < len(low) && strings.IndexByte("> \t\r\n", low[i+len(open)]) >= 0 {
			if end := bytes.IndexByte(page[i:], '>'); end >= 0 {
				at := i + end + 1
				return append(append(append([]byte{}, page[:at]...), tag...), page[at:]...)
			}
		}
	}
	return append(tag, page...)
}

// contentType does not ask the system: Windows' registry may name
// scripts as text, which a page then refuses to run.
func contentType(ext string) string {
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json", ".map":
		return "application/json"
	case ".wasm":
		return "application/wasm"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}
