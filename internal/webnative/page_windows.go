package webnative

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/egoist/mygo"
)

// pageHooks are what was asked for one page.
type pageHooks struct {
	mu      sync.Mutex
	dialog  func(*Dialog) bool
	closed  func()
	dialogs bool // the events are listened to
	ended   func(path string, err error)
	watched bool
	ops     []uintptr // the page's downloads, which hold a reference
	moves   []*transfer
	log     *requestLog
	listens bool
	// The input of one page is sent by one goroutine at a time.
	buttons int
	focused bool
}

var (
	pagesMu sync.Mutex
	pages   = map[*mygo.WebView]*pageHooks{}
)

func pageOf(v *mygo.WebView) *pageHooks {
	if v == nil || v.IsDestroyed() {
		return nil
	}
	pagesMu.Lock()
	defer pagesMu.Unlock()
	h := pages[v]
	if h == nil {
		h = &pageHooks{}
		pages[v] = h
	}
	return h
}

func forget(v *mygo.WebView) {
	pagesMu.Lock()
	h := pages[v]
	delete(pages, v)
	pagesMu.Unlock()
	if h != nil {
		mygo.RunOnMain(func() {
			for _, op := range h.ops {
				release(op)
			}
			h.ops = nil
		})
	}
}

// --- dialogs

// WebView2 shows the dialog itself, and the DevTools protocol can answer it:
// whoever is first, the person or the caller, ends it.
func onDialog(v *mygo.WebView, fn func(*Dialog) bool, closed func()) error {
	h := pageOf(v)
	if h == nil {
		return ErrUnsupported
	}
	h.mu.Lock()
	h.dialog, h.closed = fn, closed
	listen := fn != nil && !h.dialogs
	h.mu.Unlock()
	if !listen {
		return nil
	}
	err := ErrUnsupported
	mygo.RunOnMain(func() {
		view := handle(v)
		if view == 0 {
			return
		}
		if err = onDevTools(view, "Page.javascriptDialogOpening", func(raw json.RawMessage) {
			var p struct{ Type, Message, DefaultPrompt string }
			if json.Unmarshal(raw, &p) != nil {
				return
			}
			h.mu.Lock()
			fn := h.dialog
			h.mu.Unlock()
			if fn == nil {
				return
			}
			var once sync.Once
			fn(&Dialog{Kind: p.Type, Message: p.Message, Default: p.DefaultPrompt, Answer: func(accept bool, text string) {
				once.Do(func() {
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_, _ = devTools(ctx, v, "Page.handleJavaScriptDialog", map[string]any{"accept": accept, "promptText": text})
					}()
				})
			}})
		}); err != nil {
			return
		}
		err = onDevTools(view, "Page.javascriptDialogClosed", func(json.RawMessage) {
			h.mu.Lock()
			closed := h.closed
			h.mu.Unlock()
			if closed != nil {
				closed()
			}
		})
	})
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.dialogs = true
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = devTools(ctx, v, "Page.enable", nil)
	return err
}

// --- downloads

type transfer struct {
	page  *pageHooks
	path  string
	ended func(string, error)

	mu           sync.Mutex
	paused, over bool
}

func watchDownloads(v *mygo.WebView, ended func(string, error)) error {
	h := pageOf(v)
	if h == nil {
		return ErrUnsupported
	}
	h.mu.Lock()
	h.ended = ended
	listen := !h.watched
	h.watched = true
	h.mu.Unlock()
	if !listen {
		return nil
	}
	err := ErrUnsupported
	mygo.RunOnMain(func() {
		view := handle(v)
		if view == 0 {
			return
		}
		var view4 uintptr
		if hr, _, _ := syscall.SyscallN(method(view, 0), view, uintptr(unsafe.Pointer(&iidView4)), uintptr(unsafe.Pointer(&view4))); failed(hr) || view4 == 0 {
			return
		}
		defer release(view4)
		var token int64
		if hr := withHandler(func(_, args uintptr) {
			if op := getPointer(args, downloadGetOperation); op != 0 {
				h.ops = append(h.ops, op)
			}
		}, func(p uintptr) uintptr {
			r, _, _ := syscall.SyscallN(method(view4, view4AddDownload), view4, p, uintptr(unsafe.Pointer(&token)))
			return r
		}); !failed(hr) {
			err = nil
		}
	})
	return err
}

func starting(v *mygo.WebView, path string) Transfer {
	h := pageOf(v)
	if h == nil || path == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.watched || h.ended == nil {
		return nil
	}
	t := &transfer{page: h, path: path, ended: h.ended}
	h.moves = append(h.moves, t)
	return t
}

// operation is the download that is written to t.path. Main thread.
func (t *transfer) operation() uintptr {
	for i := len(t.page.ops) - 1; i >= 0; i-- {
		if strings.EqualFold(filepath.Clean(getString(t.page.ops[i], operationGetPath)), filepath.Clean(t.path)) {
			return t.page.ops[i]
		}
	}
	return 0
}

func (t *transfer) call(i int) error {
	err := errors.New("the download is over")
	mygo.RunOnMain(func() {
		if op := t.operation(); op != 0 {
			if hr, _, _ := syscall.SyscallN(method(op, i), op); !failed(hr) {
				err = nil
			}
		}
	})
	return err
}

func (t *transfer) set(paused bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paused = paused
}

func (t *transfer) Pause() error {
	t.set(true) // first: the engine says so before the call returns
	err := t.call(operationPause)
	if err != nil {
		t.set(false)
	}
	return err
}

func (t *transfer) Resume() error {
	err := t.call(operationResume)
	if err == nil {
		t.set(false)
	}
	return err
}

func (t *transfer) Cancel() error {
	t.mu.Lock()
	was := t.over
	t.over = true
	t.mu.Unlock()
	if was {
		return errors.New("the download is over")
	}
	err := t.call(operationCancel)
	t.ended(t.path, ErrCanceled)
	os.Remove(t.path)
	return err
}

func (t *transfer) Progress() (done, total int64) {
	mygo.RunOnMain(func() {
		if op := t.operation(); op != 0 {
			done, total = getInt64(op, operationGetReceived), getInt64(op, operationGetTotal)
		}
	})
	return max(done, 0), max(total, 0)
}

// onlyPaused: WebView2 calls a paused download interrupted, and MyGo one that
// is interrupted ended.
func onlyPaused(v *mygo.WebView, path string, err error) bool {
	h := pageOf(v)
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.moves) - 1; i >= 0; i-- {
		t := h.moves[i]
		if t.path != path {
			continue
		}
		t.mu.Lock()
		skip := t.over || t.paused && err != nil
		t.mu.Unlock()
		if !skip {
			h.moves = append(h.moves[:i:i], h.moves[i+1:]...)
		}
		return skip
	}
	return false
}

// --- network

const engineKeepsBodies = true

type cdpHeaders map[string]any

func (m cdpHeaders) list() []Header {
	var out []Header
	for k, v := range m {
		s, _ := v.(string)
		out = append(out, Header{k, clipHeader(s)})
	}
	sortHeaders(out)
	return out
}

type cdpResponse struct {
	Status            int
	MimeType          string
	Headers           cdpHeaders
	EncodedDataLength float64
}

func (p *cdpResponse) into(r *Request, raw bool) {
	r.Status, r.MIME = p.Status, p.MimeType
	if !raw {
		r.Received = p.Headers.list()
	}
}

func recordNetwork(v *mygo.WebView) error {
	h := pageOf(v)
	if h == nil {
		return ErrUnsupported
	}
	h.mu.Lock()
	if h.log != nil {
		h.mu.Unlock()
		return nil
	}
	h.log = &requestLog{}
	listen := !h.listens
	h.mu.Unlock()
	if listen {
		if err := h.listenNetwork(v); err != nil {
			h.mu.Lock()
			h.log = nil
			h.mu.Unlock()
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := devTools(ctx, v, "Network.enable", map[string]any{"maxTotalBufferSize": 16 << 20, "maxResourceBufferSize": 4 << 20})
	return err
}

func (h *pageHooks) listenNetwork(v *mygo.WebView) error {
	log := func() *requestLog {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.log
	}
	// The headers as they went out come in events of their own, before or
	// after the ones that describe the request. Main thread.
	early := map[string][]Header{}
	sentRaw, gotRaw := map[string]bool{}, map[string]bool{}
	on := func(view uintptr, event string, fn func(l *requestLog, raw json.RawMessage)) error {
		return onDevTools(view, "Network."+event, func(raw json.RawMessage) {
			if l := log(); l != nil {
				fn(l, raw)
			}
		})
	}
	err := ErrUnsupported
	mygo.RunOnMain(func() {
		view := handle(v)
		if view == 0 {
			return
		}
		err = errors.Join(
			on(view, "requestWillBeSent", func(l *requestLog, raw json.RawMessage) {
				var p struct {
					RequestID string `json:"requestId"`
					Request   struct {
						URL, Method string
						Headers     cdpHeaders
					}
					RedirectResponse *cdpResponse
				}
				if json.Unmarshal(raw, &p) != nil {
					return
				}
				if p.RedirectResponse != nil {
					l.change(p.RequestID, func(r *Request) {
						p.RedirectResponse.into(r, gotRaw[p.RequestID])
						r.Took = max(time.Since(r.Start), time.Millisecond)
						r.ID += "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
					})
					delete(gotRaw, p.RequestID)
					delete(sentRaw, p.RequestID)
				}
				r := &Request{ID: p.RequestID, URL: p.Request.URL[:min(len(p.Request.URL), maxHeader)], Method: p.Request.Method, Start: time.Now(), Sent: p.Request.Headers.list()}
				if raw := early[p.RequestID]; raw != nil {
					r.Sent = raw
					delete(early, p.RequestID)
				}
				if len(sentRaw) > 4*maxRequests {
					clear(sentRaw)
					clear(gotRaw)
					clear(early)
				}
				l.add(r)
			}),
			on(view, "requestWillBeSentExtraInfo", func(l *requestLog, raw json.RawMessage) {
				var p struct {
					RequestID string `json:"requestId"`
					Headers   cdpHeaders
				}
				if json.Unmarshal(raw, &p) != nil {
					return
				}
				found := false
				l.change(p.RequestID, func(r *Request) {
					if r.Status == 0 && !sentRaw[p.RequestID] {
						r.Sent, found = p.Headers.list(), true
					}
				})
				if sentRaw[p.RequestID] = found; !found {
					early[p.RequestID] = p.Headers.list()
				}
			}),
			on(view, "responseReceived", func(l *requestLog, raw json.RawMessage) {
				var p struct {
					RequestID string `json:"requestId"`
					Response  cdpResponse
				}
				if json.Unmarshal(raw, &p) == nil {
					l.change(p.RequestID, func(r *Request) { p.Response.into(r, gotRaw[p.RequestID]) })
				}
			}),
			on(view, "responseReceivedExtraInfo", func(l *requestLog, raw json.RawMessage) {
				var p struct {
					RequestID string `json:"requestId"`
					Headers   cdpHeaders
				}
				if json.Unmarshal(raw, &p) == nil {
					gotRaw[p.RequestID] = true
					l.change(p.RequestID, func(r *Request) { r.Received = p.Headers.list() })
				}
			}),
			on(view, "loadingFinished", func(l *requestLog, raw json.RawMessage) {
				var p struct {
					RequestID         string `json:"requestId"`
					EncodedDataLength float64
				}
				if json.Unmarshal(raw, &p) == nil {
					l.change(p.RequestID, func(r *Request) {
						r.Took, r.Size = max(time.Since(r.Start), time.Millisecond), int64(p.EncodedDataLength)
					})
				}
			}),
			on(view, "loadingFailed", func(l *requestLog, raw json.RawMessage) {
				var p struct {
					RequestID string `json:"requestId"`
					ErrorText string
				}
				if json.Unmarshal(raw, &p) == nil {
					l.change(p.RequestID, func(r *Request) {
						r.Took, r.Failed = max(time.Since(r.Start), time.Millisecond), p.ErrorText
					})
				}
			}),
		)
	})
	if err == nil {
		h.mu.Lock()
		h.listens = true
		h.mu.Unlock()
	}
	return err
}

func stopNetwork(v *mygo.WebView) {
	h := pageOf(v)
	if h == nil {
		return
	}
	h.mu.Lock()
	was := h.log != nil
	h.log = nil
	h.mu.Unlock()
	if was {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = devTools(ctx, v, "Network.disable", nil)
	}
}

func logOf(v *mygo.WebView) *requestLog {
	h := pageOf(v)
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.log
}

func responseBody(ctx context.Context, v *mygo.WebView, r Request) (Body, error) {
	id, _, _ := strings.Cut(r.ID, "-")
	if id != r.ID {
		return Body{}, ErrNoBody // a redirect
	}
	raw, err := devTools(ctx, v, "Network.getResponseBody", map[string]any{"requestId": r.ID})
	if err != nil {
		if ctx.Err() != nil {
			return Body{}, ctx.Err()
		}
		return Body{}, ErrNoBody
	}
	var p struct {
		Body          string
		Base64Encoded bool
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return Body{}, err
	}
	if p.Base64Encoded {
		data, err := base64.StdEncoding.DecodeString(p.Body)
		if err != nil || !isText(r.MIME) || !utf8.Valid(data) {
			return Body{Binary: true}, nil
		}
		p.Body = string(data)
	}
	return clipBody(p.Body, false, false), nil
}
