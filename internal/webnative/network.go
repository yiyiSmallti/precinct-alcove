package webnative

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// maxRequests is how many requests a recording keeps; maxHeader and maxBody
// what is kept of a header's value and of a body.
const (
	maxRequests = 300
	maxHeader   = 8 << 10
	MaxBody     = 256 << 10
)

// ErrNoBody: nothing of the response was kept.
var ErrNoBody = errors.New("the response is not kept")

// A Header is one header of a request or a response, as it was sent.
type Header struct{ Name, Value string }

// A Request is one the page made, as the web engine saw it.
type Request struct {
	ID       string
	URL      string
	Method   string
	Status   int
	MIME     string
	Start    time.Time
	Took     time.Duration // 0 until it is over
	Size     int64
	Failed   string
	Sent     []Header // the request's headers
	Received []Header
}

// Kind is what the page wanted it for: document, script, style, image, font,
// fetch and the like, "" when nothing tells.
func (r Request) Kind() string {
	for _, h := range r.Sent {
		if strings.EqualFold(h.Name, "Sec-Fetch-Dest") {
			if h.Value == "empty" {
				return "fetch"
			}
			return h.Value
		}
	}
	kind, sub, _ := strings.Cut(r.MIME, "/")
	switch {
	case kind == "image", kind == "font", kind == "audio", kind == "video":
		return kind
	case strings.Contains(sub, "javascript"):
		return "script"
	case sub == "css":
		return "style"
	case sub == "html":
		return "document"
	}
	return ""
}

// isText reports whether a MIME type is one to read.
func isText(mime string) bool {
	mime = strings.ToLower(mime)
	if mime == "" || strings.HasPrefix(mime, "text/") {
		return true
	}
	for _, part := range []string{"json", "xml", "javascript", "ecmascript", "x-www-form-urlencoded", "graphql"} {
		if strings.Contains(mime, part) {
			return true
		}
	}
	return false
}

// Body is the body of a response, or the start of one.
type Body struct {
	Text      string
	Binary    bool // Text is empty: it is not text
	Truncated bool
}

// requestLog is a recording, safe to read from any goroutine.
type requestLog struct {
	mu   sync.Mutex
	list []*Request
	byID map[string]*Request
}

func (l *requestLog) add(r *Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byID == nil {
		l.byID = map[string]*Request{}
	}
	if len(l.list) >= maxRequests {
		delete(l.byID, l.list[0].ID)
		l.list = l.list[1:]
	}
	l.list = append(l.list, r)
	l.byID[r.ID] = r
}

func (l *requestLog) change(id string, fn func(*Request)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.byID[id]; r != nil {
		fn(r)
	}
}

func (l *requestLog) copy() []Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Request, 0, len(l.list))
	for i := len(l.list) - 1; i >= 0; i-- {
		out = append(out, *l.list[i])
	}
	return out
}

func (l *requestLog) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list, l.byID = nil, nil
}

func sortHeaders(list []Header) {
	slices.SortFunc(list, func(a, b Header) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

func clipHeader(v string) string {
	if len(v) > maxHeader {
		return v[:maxHeader]
	}
	return v
}

// RecordNetwork begins to keep the page's requests with their headers, or
// goes on when it did already. Nothing is kept before it is called.
func RecordNetwork(v *mygo.WebView) error { return recordNetwork(v) }

// StopNetwork ends the recording and drops what it kept.
func StopNetwork(v *mygo.WebView) { stopNetwork(v) }

// Requests are those recorded, the newest first.
func Requests(v *mygo.WebView) []Request {
	if l := logOf(v); l != nil {
		return l.copy()
	}
	return nil
}

// ClearRequests forgets those recorded so far.
func ClearRequests(v *mygo.WebView) {
	if l := logOf(v); l != nil {
		l.clear()
	}
}

// ResponseBody is what a recorded request got. It sends nothing to the site.
func ResponseBody(ctx context.Context, v *mygo.WebView, r Request) (Body, error) {
	return responseBody(ctx, v, r)
}
