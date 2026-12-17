package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"
)

// Repo is the GitHub repository of the built-in feed (updates.github in
// mygo.json).
const Repo = "yiyiSmallti/precinct-alcove"

// DelayUpdater is an Updater that can hold releases back by itself: it
// offers the newest release that is old enough, not merely the newest one.
// With a release every few days the newest is never old enough, and a delay
// that only looked at it would stop updates for good.
type DelayUpdater interface {
	// CheckDelayed returns the newest release published at least days ago
	// (ready; Install installs it), and the newest one still held back.
	CheckDelayed(ctx context.Context, days int) (ready, held *Release, err error)
}

// Aged is the built-in feed without the releases younger than MinAge.
type Aged struct {
	MinAge time.Duration
	API    string       // default https://api.github.com
	Web    string       // default https://github.com
	Target string       // default the running platform
	Client *http.Client // default one through the system's proxy, as the built-in feed
	Now    func() time.Time

	// Held is the newest release Manifest passed over.
	Held *Release
}

// errNoneAged: every release is still too young.
var errNoneAged = errors.New("no release is old enough yet")

type githubRelease struct {
	Tag         string    `json:"tag_name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Body        string    `json:"body"`
}

// agedPages bounds how far back releases are read, 100 to a page.
const agedPages = 5

// Manifest is mygo.UpdateSource's: the manifest of the highest version
// published MinAge ago or longer.
func (a *Aged) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	now := time.Now()
	if a.Now != nil {
		now = a.Now()
	}
	cutoff := now.Add(-a.MinAge)
	var best, held *semver.Version
	var tag string
	a.Held = nil
	for page := 1; page <= agedPages && best == nil; page++ {
		body, err := a.get(ctx, fmt.Sprintf("%s/repos/%s/releases?per_page=100&page=%d", orElse(a.API, "https://api.github.com"), Repo, page))
		if err != nil {
			return nil, err
		}
		var list []githubRelease
		err = json.NewDecoder(io.LimitReader(body, 16<<20)).Decode(&list)
		body.Close()
		if err != nil {
			return nil, err
		}
		for _, r := range list {
			name, ok := strings.CutPrefix(r.Tag, "v")
			v, err := semver.StrictNewVersion(name)
			if r.Draft || r.Prerelease && !prereleases || !ok || err != nil {
				continue
			}
			// No date: not known to be old enough.
			if r.PublishedAt.IsZero() || r.PublishedAt.After(cutoff) {
				if held == nil || v.GreaterThan(held) {
					held = v
					a.Held = &Release{Version: name, Notes: r.Body, Date: r.PublishedAt}
				}
				continue
			}
			if best == nil || v.GreaterThan(best) {
				best, tag = v, r.Tag
			}
		}
		if len(list) < 100 {
			break
		}
	}
	if best == nil {
		return nil, errNoneAged
	}
	return a.get(ctx, fmt.Sprintf("%s/%s/releases/download/%s/update-%s.json", orElse(a.Web, "https://github.com"), Repo,
		url.PathEscape(tag), orElse(a.Target, runtime.GOOS+"-"+runtime.GOARCH)))
}

// Open is mygo.UpdateSource's: what the manifest names is on the web.
func (a *Aged) Open(ctx context.Context, fileURL string) (io.ReadCloser, error) {
	return a.get(ctx, fileURL)
}

func (a *Aged) get(ctx context.Context, u string) (io.ReadCloser, error) {
	return (&Mirror{Client: a.client()}).get(ctx, u)
}

// client reaches GitHub the way mygo does without a delay: an app started
// from the Dock has no proxy variables, only the system's settings.
func (a *Aged) client() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	return &http.Client{Transport: netproxy.Transport()}
}

func orElse(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// CheckDelayed is DelayUpdater's.
func (m *MyGo) CheckDelayed(ctx context.Context, days int) (ready, held *Release, err error) {
	m.checking.Lock()
	defer m.checking.Unlock()
	days = NormalizeDelayDays(days)
	m.mu.Lock()
	mirror := m.mirror
	m.mu.Unlock()
	if days == 0 || mirror {
		// A mirror serves the one release its organization put there.
		rel, err := m.check(ctx)
		if err != nil || rel == nil {
			return nil, nil, err
		}
		if ok, _ := ReleaseDelayStatus(rel, days, time.Now()); !ok {
			return nil, rel, nil
		}
		return rel, nil, nil
	}
	aged := &Aged{MinAge: time.Duration(days) * 24 * time.Hour}
	mygo.Updater.SetSource(aged)
	defer mygo.Updater.SetSource(nil)
	ready, err = m.check(ctx)
	if errors.Is(err, errNoneAged) {
		err = nil
	}
	if h := aged.Held; h != nil && Newer(h.Version, mygo.App.Version()) && (ready == nil || Newer(h.Version, ready.Version)) {
		held = h
	}
	return ready, held, err
}

// Newer reports whether version a is later than b; false when either is not a
// version.
func Newer(a, b string) bool {
	va, err := semver.NewVersion(a)
	if err != nil {
		return false
	}
	vb, err := semver.NewVersion(b)
	return err == nil && va.GreaterThan(vb)
}
