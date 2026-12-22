package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

// A download the Agent set off is the user's to allow, whichever command did
// it and however late it starts. WebKit and WebView2 take the Agent's scripts
// for the user's own hand, so the two are told apart here: the Agent's by when
// its last command acted on the page, the user's by the pointer and keys the
// page really got since (browser_records.js). A download that is not plainly
// the user's is kept in a temporary folder until they answer.

// userTouchLately is how soon after the user's hand on the page a download
// starts to be taken for theirs.
const userTouchLately = 10 * time.Second

// downloadGuard is a page's downloads while the Agent works in it. Its lock
// is its own: downloads start on the UI thread, which may not wait for s.mu.
type downloadGuard struct {
	mu sync.Mutex
	// from and to are when the Agent's last command that acts on the page
	// began and ended: from is zero with the page in the user's hands, to
	// while the command runs.
	from, to time.Time
	claim    func(*mygo.DownloadEvent) bool // browser_download's, which was allowed
	held     map[string]*heldDownload       // by the path they are written to
	said     []string                       // for the Agent's next result
	waits    map[string]chan error          // by path: who waits for one to end
	hands    []handSpan                     // when the Agent's real input reached the page

	ask     sync.Mutex // one question at a time
	refused time.Time  // the last no: for all that had started by then
}

// heldDownload is a download waiting for the user's answer.
type heldDownload struct {
	dir, part string
	url, to   string // where it goes once allowed
	from      time.Time
	start     time.Time
	done      chan error // buffered: hears how it ended, once
	dropped   bool
}

// acts says that a command of the Agent's acts on the page until the
// function returned is called.
func (g *downloadGuard) acts() (ended func()) {
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.from, g.to = now, time.Time{}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.from.Equal(now) {
			g.to = time.Now()
		}
	}
}

// release gives the page to the user: what it downloads from here is theirs.
func (g *downloadGuard) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.from, g.to = time.Time{}, time.Time{}
}

// agents is when the Agent last began to act on the page, and whether a
// download starting at now may be its doing.
func (g *downloadGuard) agents(now time.Time) (time.Time, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.from, !g.from.IsZero() && (g.to.IsZero() || now.Sub(g.to) < agentLately)
}

// claimed gives the download to the browser_download waiting for one.
func (g *downloadGuard) claimed(e *mygo.DownloadEvent) bool {
	g.mu.Lock()
	claim := g.claim
	g.mu.Unlock()
	return claim != nil && claim(e)
}

func (g *downloadGuard) expect(claim func(*mygo.DownloadEvent) bool) {
	g.mu.Lock()
	g.claim = claim
	g.mu.Unlock()
}

// finish hears that the download written to path ended, and reports whether
// it was a held one.
func (g *downloadGuard) finish(path string, err error) bool {
	g.mu.Lock()
	if wait := g.waits[path]; wait != nil {
		select {
		case wait <- err:
		default: // it heard from the page itself
		}
	}
	h := g.held[path]
	delete(g.held, path)
	dropped := h != nil && h.dropped
	g.mu.Unlock()
	if h == nil {
		return false
	}
	h.done <- err
	if dropped {
		os.RemoveAll(h.dir) // Windows keeps a file that was still being written
	}
	return true
}

// drop deletes what there is of a download refused.
func (g *downloadGuard) drop(h *heldDownload) {
	g.mu.Lock()
	h.dropped = true
	g.mu.Unlock()
	os.RemoveAll(h.dir)
}

// close ends the held downloads of a page that goes.
func (g *downloadGuard) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range g.held {
		h.done <- errors.New("页面已关闭，下载中断")
	}
	g.held = nil
}

// inherit takes over from the page this one stands in for.
func (g *downloadGuard) inherit(old *downloadGuard) {
	old.close()
	old.mu.Lock()
	from, to, said := old.from, old.to, old.said
	old.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.from, g.to, g.said = from, to, said
}

// listen has done hear how the download written to path ended, until the
// function returned is called. done is buffered.
func (g *downloadGuard) listen(path string, done chan error) (stop func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.waits == nil {
		g.waits = map[string]chan error{}
	}
	g.waits[path] = done
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.waits, path)
	}
}

// say has the Agent hear of a download with its next result.
func (g *downloadGuard) say(note string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.said = append(g.said, note)
	g.said = g.said[max(0, len(g.said)-20):]
}

// report adds to a result what became of downloads since the last one.
func (g *downloadGuard) report(value any) any {
	out, ok := value.(map[string]any)
	if !ok {
		return value
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.said) > 0 {
		out["downloads"], g.said = g.said, nil
	}
	return out
}

// actsOnPage reports whether a command may set off a download: it changes
// the page, opens one, or runs a script of the Agent's.
func actsOnPage(c browserctl.Command) bool {
	return browserctl.Guarded(c.Op) || c.Op == "tab_create" || c.Op == "dialog" || c.Op == "wait" && c.Fn != ""
}

// startDownload is a download starting in tab, on the UI thread.
func (s *Shell) startDownload(tab *browserTab, e *mygo.DownloadEvent) {
	status := "正在下载"
	var held *heldDownload
	if !tab.downloads.claimed(e) {
		s.placeDownload(e)
		if e.Path == "" {
			status = "无法保存"
		} else if from, agents := tab.downloads.agents(time.Now()); agents {
			status = tx("等待确认")
			var err error
			if held, err = s.holdDownload(tab, e, from); err != nil {
				e.PreventDefault()
				status = "无法保存"
			}
			if err == nil {
				s.saving.Delete(held.to) // it finds its place once it is allowed
			}
		}
	}
	item := webDownload{path: e.Path, name: filepath.Base(e.SuggestedName), status: status}
	if e.Path != "" && status != "无法保存" && tab.view != nil {
		item.transfer = webnative.Starting(tab.view, e.Path)
	}
	s.post(func() {
		p := tab.profile
		p.downloads = append([]webDownload{item}, p.downloads[:min(99, len(p.downloads))]...)
		s.notice = fmt.Sprintf(tx("下载：%s · %s"), item.name, tx(item.status))
	})
	if held != nil {
		go s.settleHeld(tab, held)
	}
}

// holdDownload sends a download to a temporary folder until it is settled.
func (s *Shell) holdDownload(tab *browserTab, e *mygo.DownloadEvent, from time.Time) (*heldDownload, error) {
	dir, err := s.browserTemp("download-")
	if err != nil {
		return nil, err
	}
	h := &heldDownload{dir: dir, part: filepath.Join(dir, "file"), url: e.URL, to: e.Path, from: from, start: time.Now(), done: make(chan error, 1)}
	e.Path = h.part
	g := &tab.downloads
	g.mu.Lock()
	if g.held == nil {
		g.held = map[string]*heldDownload{}
	}
	g.held[h.part] = h
	g.mu.Unlock()
	return h, nil
}

// settleHeld finds out whose download h is, asks about the Agent's, and
// keeps or deletes it.
func (s *Shell) settleHeld(tab *browserTab, h *heldDownload) {
	g := &tab.downloads
	name := filepath.Base(h.to)
	list := func(path, status string, done bool) {
		s.post(func() {
			if item := tab.listed(h.part); item != nil {
				item.path, item.status, item.done = path, status, done
				if path != h.part {
					item.over()
				}
				s.notice = fmt.Sprintf(tx("%s · %s"), item.name, tx(status))
			}
		})
	}
	mine := usersDownload(s.touchedAt(tab), h.from, h.start)
	if !mine {
		g.say(fmt.Sprintf("网页要下载「%s」，正在等用户确认，还没有保存", name))
		if !g.allowed(h, s.askDownload) {
			g.drop(h)
			g.say(fmt.Sprintf("用户没有允许下载「%s」，文件没有保存", name))
			list("", tx("已拦下"), false)
			return
		}
	}
	list(h.part, "正在下载", false)
	err := <-h.done
	path := ""
	if err == nil {
		path, err = saveHeld(h.part, h.to)
	}
	os.RemoveAll(h.dir)
	if err != nil {
		list("", downloadFailed(err), false)
	} else {
		list(path, "已完成", true)
	}
	if !mine && err != nil {
		g.say(fmt.Sprintf("「%s」下载失败", name))
	} else if !mine {
		g.say(fmt.Sprintf("用户允许了下载，「%s」已存到 %s", name, path))
	}
}

// allowed asks about h. A no also answers for the downloads that had started
// by then: a page can start any number.
func (g *downloadGuard) allowed(h *heldDownload, ask func(*heldDownload) bool) bool {
	g.ask.Lock()
	defer g.ask.Unlock()
	if !h.start.After(g.refused) {
		return false
	}
	if ask(h) {
		return true
	}
	g.refused = time.Now()
	return false
}

func (s *Shell) askDownload(h *heldDownload) bool {
	opts := mygo.MessageOptions{Type: mygo.MessageWarning, Title: tx("Agent 操作浏览器"),
		Message: tx("Agent 操作之后，网页要下载一个文件。允许保存吗？"),
		Detail:  h.to + "\n" + clip(h.url, 500),
		Buttons: []string{tx("允许一次"), tx("取消")}, DefaultButton: 1, CancelButton: 1}
	if s.askUser != nil {
		return s.askUser(opts)
	}
	r, err := mygo.Dialog.Message(opts)
	return err == nil && r.Button == 0
}

// usersDownload reports whether a download that began at start is the
// user's, who last touched the page at touched, and not of the Agent's
// command that began at from.
func usersDownload(touched, from, start time.Time) bool {
	return touched.After(from) && !touched.After(start) && start.Sub(touched) < userTouchLately
}

// touchedAt is when the page's document last got the user's own pointer or
// keys, zero when it did not or cannot tell.
func (s *Shell) touchedAt(tab *browserTab) time.Time {
	if s.touched != nil {
		return s.touched(tab)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	v, err := tab.view.Page().EvalContext(ctx, "window.__alcoveTouched")
	if ms, _ := v.(float64); err == nil && ms > 0 {
		if at := time.UnixMilli(int64(ms)); !tab.downloads.agentsHand(at) {
			return at
		}
	}
	return time.Time{}
}

// saveHeld moves a held download to its place, numbered if a file came there
// meanwhile.
func saveHeld(part, to string) (string, error) {
	ext := filepath.Ext(to)
	path, base := to, strings.TrimSuffix(to, ext)
	for i := 2; ; i++ {
		if _, err := os.Lstat(path); err != nil {
			break
		}
		path = base + " (" + strconv.Itoa(i) + ")" + ext
	}
	if os.Rename(part, path) == nil {
		return path, nil
	}
	// Another volume.
	src, err := os.Open(part)
	if err != nil {
		return "", err
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(dst, src)
	if err = errors.Join(err, dst.Close()); err != nil {
		os.Remove(path)
		return "", err
	}
	if runtime.GOOS == "windows" {
		// That it came from the web, which Windows warns by.
		const zone = ":Zone.Identifier"
		if mark, err := os.ReadFile(part + zone); err == nil {
			_ = os.WriteFile(path+zone, mark, 0o644)
		}
	}
	return path, nil
}

// browserTempName names the folder of the browser's temporary files: pages
// saved as PDF and downloads not settled yet.
const browserTempName = "alcove-browser-"

// browserTempAge is when such a folder is one a crash left.
const browserTempAge = 7 * 24 * time.Hour

// browserTempDir is this run's folder, deleted as Alcove quits.
type browserTempDir struct {
	mu   sync.Mutex
	path string
}

// browserTemp makes a folder for one of the browser's temporary files.
func (s *Shell) browserTemp(prefix string) (string, error) {
	t := &s.temp
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.path == "" {
		dir, err := os.MkdirTemp("", browserTempName)
		if err != nil {
			return "", err
		}
		t.path = dir
	} else if err := os.MkdirAll(t.path, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(t.path, prefix)
}

func (s *Shell) dropBrowserTemp() {
	t := &s.temp
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.path != "" {
		os.RemoveAll(t.path)
		t.path = ""
	}
}

// sweepBrowserTemp deletes what runs that crashed left in dir.
func sweepBrowserTemp(dir string) {
	old, _ := filepath.Glob(filepath.Join(dir, browserTempName+"*"))
	for _, p := range old {
		if info, err := os.Lstat(p); err == nil && info.IsDir() && time.Since(info.ModTime()) > browserTempAge {
			os.RemoveAll(p)
		}
	}
}

// listed is the entry of the download written to path, nil when none.
func (t *browserTab) listed(path string) *webDownload {
	i := slices.IndexFunc(t.profile.downloads, func(d webDownload) bool { return d.path == path })
	if i < 0 {
		return nil
	}
	return &t.profile.downloads[i]
}
