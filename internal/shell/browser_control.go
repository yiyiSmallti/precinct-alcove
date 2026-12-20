package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

var _ browserctl.Controller = (*Shell)(nil)

// Commands for a workspace share the same user-visible tabs. The channel
// serializes commands without blocking the UI mutex during WebView calls.
type browserQueue struct {
	slot       chan struct{}
	generation uint64
	stop       context.CancelFunc
	current    string
	next       int
}

func (s *Shell) browserHeld(ws string) bool {
	if tab := s.browsers[ws]; tab != nil && tab.held {
		return true
	}
	for key, tab := range s.extraWeb {
		if strings.HasPrefix(key, ws+"|") && tab.held {
			return true
		}
	}
	return false
}

// A command addressed to a background tab must still leave a takeover
// button on the tab the user can actually see.
func (s *Shell) browserActiveRecently(ws string) bool {
	if t := s.browsers[ws]; t != nil && (t.recording || time.Since(t.agentAt) < agentLately) {
		return true
	}
	for key, t := range s.extraWeb {
		if strings.HasPrefix(key, ws+"|") && (t.recording || time.Since(t.agentAt) < agentLately) {
			return true
		}
	}
	return false
}

// dropBrowserQueue ends the commands of a workspace that is gone; its pages
// are retired apart (browser_lifetime.go). Called under s.mu.
func (s *Shell) dropBrowserQueue(ws string) {
	q := s.browserQueues[ws]
	if q == nil {
		return
	}
	q.generation++
	if q.stop != nil {
		q.stop()
	}
	delete(s.browserQueues, ws)
}

// inherit carries the Agent's standing with a page over to the one that
// takes its place in another window: moving it must not end a takeover.
// Called under s.mu.
func (s *Shell) inherit(ws string, t, from *browserTab) {
	t.held, t.agentAt, t.recording = from.held, from.agentAt, from.recording
	t.downloads.inherit(&from.downloads)
	t.label = from.label
	if t.recording && t.view != nil {
		go s.resumeBrowserLog(ws, t)
	}
}

// A takeover is workspace-wide, even when a different tab is brought up.
// Invalidate queued commands too, including across a quick hand-back.
func (s *Shell) holdBrowser(ws string, tab *browserTab, held bool) {
	if q := s.browserQueues[ws]; q != nil {
		q.generation++
		if q.stop != nil {
			q.stop()
		}
	}
	for _, id := range s.browserIDs(ws) {
		t := s.webTabOf(ws, id)
		t.held = held // each of them, so that closing one does not hand back
		t.agentAt = time.Time{}
		t.downloads.release()
		if held && t.view != nil {
			t.recording = false
			go resetBrowserLog(t)
		}
		if t.view != nil {
			go webnative.EndInput(t.view)
		}
	}
	tab.held = held
}

func (s *Shell) browserIDs(ws string) []string {
	var ids []string
	if s.browsers[ws] != nil {
		ids = append(ids, "web")
	}
	for key := range s.extraWeb {
		if id, ok := strings.CutPrefix(key, ws+"|"); ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// agentBrowserIDs are the tabs the Agent works in. Pages of a profile of
// their own are the user's: their sign-ins stay out of the Agent's reach.
func (s *Shell) agentBrowserIDs(ws string) []string {
	return slices.DeleteFunc(s.browserIDs(ws), func(id string) bool { return browserScope(ws, id) != "" })
}

// freeBrowserID is the id of a new tab of the Agent's. Called under s.mu.
func (s *Shell) freeBrowserID(v *wsView, ws string, q *browserQueue) string {
	for {
		q.next++
		id := tabIDBrowser(fmt.Sprintf("agent-%08d", q.next))
		if s.webIDFree(v, ws, id) {
			return id
		}
	}
}

func (s *Shell) ControlBrowser(parent context.Context, ws string, c browserctl.Command) (any, error) {
	if s.browserOpts().AgentOff {
		return nil, errAgentOff
	}
	s.mu.Lock()
	if s.browserHeld(ws) {
		s.mu.Unlock()
		return nil, errHeld
	}
	if s.isRemote() || s.find(ws) == nil {
		s.mu.Unlock()
		return nil, errNoBrowser
	}
	if s.browserQueues == nil {
		s.browserQueues = map[string]*browserQueue{}
	}
	q := s.browserQueues[ws]
	if q == nil {
		q = &browserQueue{slot: make(chan struct{}, 1)}
		s.browserQueues[ws] = q
	}
	generation := q.generation
	s.mu.Unlock()
	select {
	case q.slot <- struct{}{}:
	case <-parent.Done():
		return nil, parent.Err()
	}
	defer func() { <-q.slot }()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s.mu.Lock()
	if generation != q.generation || s.browserHeld(ws) {
		s.mu.Unlock()
		return nil, errHeld
	}
	q.stop = cancel
	s.mu.Unlock()
	result, err := s.runBrowser(ctx, ws, q, c)
	s.mu.Lock()
	q.stop = nil
	held := generation != q.generation || s.browserHeld(ws)
	s.mu.Unlock()
	if held {
		return nil, errHeld
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return result, err
}

type controlledTab struct {
	Page    string `json:"page"`
	Index   int    `json:"index"`
	Current bool   `json:"current"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Label   string `json:"label,omitempty"`
}

func (s *Shell) browserList(ws string, q *browserQueue) []controlledTab {
	ids := s.agentBrowserIDs(ws)
	if v := s.views[ws]; v != nil {
		if t := v.desk.selected(); t != nil && t.Kind == tabs.Browser && slices.Contains(ids, t.Resource) {
			q.current = t.Resource
		} else if front := s.sideOf(v).front(); front != nil && front.kind == tabBrowser && slices.Contains(ids, front.id) {
			q.current = front.id
		}
	}
	if !slices.Contains(ids, q.current) {
		q.current = ""
		if len(ids) != 0 {
			q.current = ids[0]
		}
	}
	out := make([]controlledTab, 0, len(ids))
	for i, id := range ids {
		t := s.webTabOf(ws, id)
		out = append(out, controlledTab{id, i, id == q.current, t.title, t.url, t.label})
	}
	return out
}

func (s *Shell) runBrowser(ctx context.Context, ws string, q *browserQueue, c browserctl.Command) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasPrefix(c.Op, "clipboard_") {
		return s.clipboard(ctx, c)
	}
	s.mu.Lock()
	list := s.browserList(ws, q)
	id := q.current
	if c.Page != "" {
		if s.webTabOf(ws, c.Page) == nil {
			if page := labeled(list, c.Page); page != "" {
				c.Page = page
			}
		}
		id = c.Page
	}
	if c.Index != nil {
		if *c.Index < 0 || *c.Index >= len(list) {
			s.mu.Unlock()
			return nil, errors.New("标签页索引超出范围")
		}
		id = list[*c.Index].Page
	}
	if c.Op == "tab_create" || id == "" && c.Op == "goto" {
		id = "web"
		if s.browsers[ws] != nil || s.asleep[webKey(ws, id)] != nil {
			// A tab beyond the workspace's own lives while a column shows
			// it: give it its place before making the page.
			v := s.view(ws)
			if v == nil {
				s.mu.Unlock()
				return nil, errNoBrowser
			}
			id = s.freeBrowserID(v, ws, q)
			st := s.agentSide(v, c.Task)
			item := sideTab{kind: tabBrowser, id: id}
			st.open(item)
			defer func() {
				s.now(func() {
					if s.webTabOf(ws, id) == nil {
						st.closeTab(id)
					}
				})
			}()
		}
	} else if c.Op != "tab_list" && (id == "" || s.webTabOf(ws, id) == nil || browserScope(ws, id) != "") {
		s.mu.Unlock()
		return nil, errors.New("标签页不存在，请先打开网页或列出标签页")
	}
	s.mu.Unlock()
	if c.Op == "tab_list" {
		return list, nil
	}
	if c.Op == "tab_show" || c.Op == "tab_current" {
		for _, item := range list {
			if item.Page == id {
				return item, nil
			}
		}
		return nil, errNoBrowser
	}
	if c.Op == "tab_label" {
		return s.labelTab(ws, id, c.Label)
	}
	if c.URL != "" && c.Op != "wait" && !browserctl.WebURL(c.URL) {
		return nil, errors.New("不支持的网址")
	}
	tab, err := s.webTab(ws, id, c.Op == "goto" || c.Op == "tab_create")
	if err != nil {
		return nil, err
	}
	if tab == nil {
		return nil, errNoBrowser
	}
	s.now(func() {
		if ctx.Err() != nil || s.browserHeld(ws) || s.webTabOf(ws, id) != tab || s.isRemote() {
			err = errHeld
			return
		}
		lately := s.browserActiveRecently(ws)
		tab.agentAt = time.Now()
		v := s.view(ws)
		if v == nil {
			err = errNoBrowser
			return
		}
		v.cancelPendingPreview()
		if c.URL != "" && (c.Op == "goto" || c.Op == "tab_create") {
			tab.preview = false
			tab.address, tab.failed = shownURL(c.URL), ""
		}
		if v.desk.usesWeb(id) {
			// It stands in a main tab or a window of its own: a column
			// showing it too would fight over the one page.
			if c.Page == "" || c.Op == "tab_switch" {
				q.current = id
			}
			if c.Op == "tab_switch" {
				v.desk.showWeb(id)
			}
			return
		}
		q.place(s.agentSide(v, c.Task), c, id, len(list) > 0, lately)
	})
	if err != nil {
		return nil, err
	}
	s.paneChanged(ws)
	time.AfterFunc(agentShown+50*time.Millisecond, func() { s.post(func() {}) })
	time.AfterFunc(agentLately+50*time.Millisecond, func() { s.post(func() {}) })
	page := tab.view.Page()
	if c.Focus && ctx.Err() == nil {
		tab.view.Focus()
	}
	if c.ExpectURL != "" && !browserctl.SameURL(page.URL(), c.ExpectURL) {
		return nil, fmt.Errorf("页面网址与 expectUrl 不符，没有执行。当前网址：%s", page.URL())
	}
	if c.Op == "download" {
		if _, err := downloadDest(c.Root, c.Path); err != nil {
			return nil, err
		}
	}
	approved, err := confirmBrowser(ctx, c, page)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	switch c.Op {
	case "tab_close":
		return s.closeControlledTab(ctx, ws, id, tab)
	case "tab_switch":
		return map[string]string{"page": id}, nil
	case "dialog":
		if c.Action != "status" {
			defer tab.downloads.acts()()
		}
		return tab.answerDialog(ctx, c)
	}
	return tab.heeding(ctx, func(ctx context.Context) (any, error) { return s.runOnPage(ctx, ws, id, tab, c, approved) })
}

// runOnPage runs a command in the page it is for.
func (s *Shell) runOnPage(ctx context.Context, ws, id string, tab *browserTab, c browserctl.Command, approved string) (any, error) {
	page := tab.view.Page()
	if actsOnPage(c) {
		defer tab.downloads.acts()()
	}
	switch c.Op {
	case "tab_create", "goto", "back", "forward", "reload":
		switch c.Op {
		case "back":
			page.GoBack()
		case "forward":
			page.GoForward()
		case "reload":
			page.Reload()
		default:
			if c.URL != "" {
				if err := page.LoadURL(c.URL); err != nil {
					return nil, err
				}
			}
		}
		waitLoaded(ctx, page)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out := map[string]any{"page": id, "state": s.browserState(tab)}
		if c.Op == "tab_create" && c.Label != "" {
			if _, err := s.labelTab(ws, id, c.Label); err != nil {
				out["note"] = err.Error()
			}
		}
		return tab.downloads.report(out), nil
	case "screenshot":
		return captureBrowser(ctx, tab, c)
	case "full_screenshot":
		if !browserctl.WebURL(page.URL()) {
			return nil, errors.New("仅支持网页操作")
		}
		return captureFullPage(ctx, page, tab.view.CapturePage, c.Format)
	case "pdf":
		return s.savePDF(page.PrintToPDF)
	case "viewport":
		return s.sizePage(ctx, tab, c)
	case "cookie_set", "cookie_get", "cookie_delete":
		return browserCookies(ctx, approved, c)
	}
	if !browserctl.WebURL(page.URL()) {
		return nil, errors.New("仅支持网页操作")
	}
	if c.Op == "download" {
		return s.downloadFrom(ctx, tab, c, approved, func(part, path string, err error) {
			s.post(func() { tab.settleDownload(part, path, err) })
		})
	}
	before := page.URL()
	run := func() (any, error) { return browserctl.Run(ctx, page, c, approved) }
	if browserctl.ByHand(c) {
		run = func() (any, error) { return byHand(ctx, tab, c, approved) }
	}
	value, err := run()
	if err == nil && browserctl.Guarded(c.Op) {
		value = browserEffects(ctx, page, before, value, func() string {
			s.mu.Lock()
			defer s.mu.Unlock()
			return tab.title
		})
	}
	if c.Op == "capture_start" || c.Op == "capture_stop" {
		s.mu.Lock()
		tab.recording = ctx.Err() == nil && err == nil && c.Op == "capture_start"
		reset := !tab.recording && c.Op == "capture_start"
		s.mu.Unlock()
		if reset {
			resetBrowserLog(tab)
		}
	}
	if err == nil {
		value = tab.downloads.report(value)
	}
	return value, err
}

// place puts the page a command works in among st's tabs. It comes to the
// front as the Agent begins and when it asks for it; with the Agent at work
// there lately, the user stays where they went since.
func (q *browserQueue) place(st *sideState, c browserctl.Command, id string, others, lately bool) {
	item := sideTab{kind: tabBrowser, id: id}
	if c.Op == "tab_create" && !c.Focus && others || c.Page != "" && c.Op != "tab_switch" && id != q.current {
		st.open(item)
		return
	}
	q.current = id
	if lately && c.Op != "tab_create" && c.Op != "tab_switch" {
		st.open(item)
		return
	}
	st.tab(item)
}

// agentSide is the column the Agent's pages open in: its task's, else that
// of what the workspace shows.
func (s *Shell) agentSide(v *wsView, task string) *sideState {
	if tk := v.tasks[task]; tk != nil {
		return &tk.side
	}
	return s.sideOf(v)
}

// showWeb brings a page's main tab, or its window, to the front.
func (d *workspaceDesk) showWeb(id string) {
	key := tabs.Tab{Kind: tabs.Browser, Resource: id}.Key()
	if w := d.windows[key]; w != nil {
		w.focus()
		return
	}
	if g, _ := d.layout.Find(key); g != nil {
		d.layout.Select(g, key)
		d.dirty = true
	}
}

// closeDeskWeb takes a page out of the main tabs and out of the window it
// was moved to. Called under s.mu.
func (s *Shell) closeDeskWeb(v *wsView, id string) {
	d := &v.desk
	if d.layout == nil {
		return
	}
	key := tabs.Tab{Kind: tabs.Browser, Resource: id}.Key()
	if w := d.windows[key]; w != nil {
		delete(d.windows, key)
		s.closeDeskFrame(w)
		d.release(key)
		if w.browser == nil && w.win != nil {
			go w.win.Destroy() // a page's own window goes with the page
		}
	}
	s.closeDeskTab(v, key)
	d.dirty = true
	d.flush(s, v)
}

func (s *Shell) closeControlledTab(ctx context.Context, ws, id string, tab *browserTab) (any, error) {
	closed := false
	var retired *browserTab
	s.now(func() {
		if ctx.Err() != nil || s.browserHeld(ws) || s.webTabOf(ws, id) != tab {
			return
		}
		closed = true
		if v := s.views[ws]; v != nil {
			v.homeSide.closeTab(id)
			for _, tk := range v.tasks {
				tk.side.closeTab(id)
			}
			s.closeDeskWeb(v, id)
		}
		if s.webTabOf(ws, id) != tab {
			return // its main tab took the page with it
		}
		if id == "web" {
			delete(s.browsers, ws)
		} else {
			delete(s.extraWeb, ws+"|"+id)
		}
		tab.resetTools()
		retired = tab
	})
	if !closed {
		return nil, errHeld
	}
	if retired != nil {
		retired.destroy()
	}
	s.paneChanged(ws)
	return map[string]string{"closed": id}, nil
}

func resetBrowserLog(t *browserTab) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = t.view.Page().EvalContext(ctx, browserctl.LogScript("reset", 0))
}

func (s *Shell) resumeBrowserLog(ws string, tab *browserTab) {
	s.mu.Lock()
	active := tab.recording && !s.browserHeld(ws)
	s.mu.Unlock()
	if active {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = tab.view.Page().EvalContext(ctx, browserctl.LogScript("resume", 0))
		s.mu.Lock()
		stopped := !tab.recording || s.browserHeld(ws)
		s.mu.Unlock()
		if stopped {
			resetBrowserLog(tab)
		}
	}
}

// browserQuestion is what the user is asked before a command runs, "" when it
// runs without.
func browserQuestion(c browserctl.Command) (message, detail string) {
	switch c.Op {
	case "tab_close":
		message = tx("关闭这个标签页？未保存的内容可能会丢失。")
	case "upload":
		message = tx("允许 Agent 将以下文件交给此网页？")
		detail = c.Root + "\n" + strings.Join(c.Files, "\n")
	case "eval":
		message = tx("允许 Agent 在此网页执行以下脚本？")
		detail = c.Expression
	case "download":
		message = tx("允许 Agent 从此网页下载文件到工作目录？")
		detail = filepath.Join(c.Root, c.Path)
		if filepath.IsAbs(filepath.FromSlash(c.Path)) {
			detail = c.Path
		}
	case "cookie_get":
		message = tx("允许 Agent 读取此站点的 Cookie？其中可能包含登录凭证。")
		detail = c.Name
	case "cookie_set":
		message = tx("允许 Agent 修改此站点的 Cookie？")
		detail = c.Name + " " + c.Domain + " " + c.Path
	case "cookie_delete":
		message = tx("允许 Agent 删除此站点的 Cookie？")
		detail = c.Name + " " + c.Domain + " " + c.Path
	case "storage_local_get":
		message = tx("允许 Agent 读取此站点的本地存储？其中可能包含登录凭证。")
		detail = c.Key
	case "storage_session_get":
		message = tx("允许 Agent 读取此页面的会话存储？其中可能包含登录凭证。")
		detail = c.Key
	case "storage_local_clear":
		message = tx("允许 Agent 清空此站点的本地存储？")
	case "storage_session_clear":
		message = tx("允许 Agent 清空此页面的会话存储？")
	case "wait":
		if c.Fn != "" {
			message = tx("允许 Agent 在此网页反复执行以下脚本来判断条件？")
			detail = c.Fn
		}
	}
	return message, detail
}

func confirmBrowser(ctx context.Context, c browserctl.Command, page *mygo.Page) (string, error) {
	message, detail := browserQuestion(c)
	if message == "" {
		return "", nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	addr := page.URL()
	if addr == "" || !browserctl.WebURL(addr) {
		return "", errors.New("当前网址不可用")
	}
	r, err := mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageWarning, Title: tx("Agent 操作浏览器"), Message: message, Detail: addr + "\n" + detail, Buttons: []string{tx("允许一次"), tx("取消")}, DefaultButton: 1, CancelButton: 1})
	if err != nil || r.Button != 0 || ctx.Err() != nil {
		return "", errors.New("操作已取消")
	}
	if page.URL() != addr {
		return "", errors.New("页面已变化，请重试")
	}
	return addr, nil
}
