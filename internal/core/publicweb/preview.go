package publicweb

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
)

// Preview is what a page says of itself.
type Preview struct {
	Host        string
	Title       string
	Description string
	Site        string
}

const (
	previewTimeout = 5 * time.Second
	previewBytes   = 1 << 20
	previewKept    = 10 * time.Minute
	failureKept    = time.Minute
	maxPreviews    = 300
	maxTitle       = 200
	maxDescription = 300
)

// Previews reads and remembers pages' previews.
type Previews struct {
	Fetcher Fetcher

	mu    sync.Mutex
	known map[string]*entry
}

type entry struct {
	done chan struct{}
	at   time.Time // when it was read, zero while it is
	p    Preview
	err  error
}

// Previewable is raw without its fragment when a preview of it may be read:
// a public https page whose address does not carry a key or a sign-in, which
// asking for the page could use up.
func (s *Previews) Previewable(raw string) (string, bool) {
	u, err := s.Fetcher.Check(raw)
	if err != nil {
		return "", false
	}
	for name := range u.Query() {
		name = strings.ToLower(name)
		for _, w := range []string{"token", "secret", "sig", "passw", "auth", "key", "code", "ticket", "credential", "session", "otp", "invite", "unsubscribe", "confirm"} {
			if strings.Contains(name, w) {
				return "", false
			}
		}
	}
	return u.String(), true
}

// HostOf is the host of an address, "" for none.
func HostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// Get reads the preview of a page, or gives the one read lately.
func (s *Previews) Get(ctx context.Context, raw string) (Preview, error) {
	key, ok := s.Previewable(raw)
	if !ok {
		return Preview{}, ErrNotPublic
	}
	now := time.Now()
	s.mu.Lock()
	e := s.known[key]
	if e != nil && !e.at.IsZero() {
		kept := previewKept
		if e.err != nil {
			kept = failureKept
		}
		if now.Sub(e.at) > kept {
			e = nil
		}
	}
	if e == nil {
		if s.known == nil {
			s.known = map[string]*entry{}
		}
		for len(s.known) >= maxPreviews {
			oldest := ""
			for k, v := range s.known {
				if oldest == "" || v.at.Before(s.known[oldest].at) {
					oldest = k
				}
			}
			delete(s.known, oldest)
		}
		e = &entry{done: make(chan struct{})}
		s.known[key] = e
		go func() {
			// Its own time: one who asked may have moved on, and the next
			// finds it here.
			ctx, cancel := context.WithTimeout(context.Background(), previewTimeout)
			defer cancel()
			p, err := s.read(ctx, key)
			s.mu.Lock()
			e.p, e.err, e.at = p, err, time.Now()
			s.mu.Unlock()
			close(e.done)
		}()
	}
	s.mu.Unlock()
	select {
	case <-e.done:
		return e.p, e.err
	case <-ctx.Done():
		return Preview{}, ctx.Err()
	}
}

func (s *Previews) read(ctx context.Context, raw string) (Preview, error) {
	page, err := s.Fetcher.Get(ctx, Ask{
		URL: raw, Accept: "text/html,application/xhtml+xml", Max: previewBytes, Cut: true,
		Type: func(m string) bool { return m == "text/html" || m == "application/xhtml+xml" },
		Stop: func(read []byte) bool { return bytes.Contains(bytes.ToLower(read), []byte("</head")) },
	})
	if err != nil {
		return Preview{}, err
	}
	return readPreview(page.Body, page.ContentType, page.URL), nil
}

func readPreview(body []byte, contentType string, u *url.URL) Preview {
	p := Preview{Host: strings.TrimPrefix(u.Hostname(), "www.")}
	var r io.Reader = bytes.NewReader(body)
	if d, err := charset.NewReader(r, contentType); err == nil {
		r = d
	} else {
		r = bytes.NewReader(body)
	}
	meta := map[string]string{}
	title := ""
	z := html.NewTokenizer(r)
	z.SetMaxBuf(previewBytes)
read:
	for {
		switch z.Next() {
		case html.ErrorToken:
			break read
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			switch t.DataAtom {
			case atom.Body:
				break read
			case atom.Title:
				if title == "" && z.Next() == html.TextToken {
					title = z.Token().Data
				}
			case atom.Meta:
				var names []string
				content := ""
				for _, a := range t.Attr {
					switch a.Key {
					case "property", "name":
						names = append(names, strings.ToLower(a.Val))
					case "content":
						content = oneLine(a.Val)
					}
				}
				for _, n := range names {
					if meta[n] == "" {
						meta[n] = content
					}
				}
			}
		}
	}
	first := func(names ...string) string {
		for _, n := range names {
			if meta[n] != "" {
				return meta[n]
			}
		}
		return ""
	}
	p.Title = first("og:title", "twitter:title")
	if p.Title == "" {
		p.Title = oneLine(title)
	}
	p.Title = cut(p.Title, maxTitle)
	p.Description = cut(first("og:description", "twitter:description", "description"), maxDescription)
	p.Site = cut(first("og:site_name"), 60)
	return p
}

// oneLine is s on one line, without characters that would turn the text
// around it.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func cut(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return strings.TrimSpace(string(rs[:n-1])) + "…"
}
