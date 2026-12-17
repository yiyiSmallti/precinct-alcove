package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// New tasks choose their workspace in the composer. The header keeps
// the actions for the selected project.

// panelState is the state of the file tree.
type panelState struct {
	dirs map[string]*dirListing // by absolute path
	open map[string]bool        // folders opened in the file tree
}

type dirListing struct {
	entries []os.DirEntry
	err     string
	loading bool // read for the first time: nothing to show yet
	reading bool // being read, the first time or again
	stale   bool // to be read again; the old entries show meanwhile
}

// homeView is the workspace's home.
func (s *Shell) homeView(c *ui.Context, pal *palette, v *wsView) {
	s.ensureLayerInfo(v)
	as, qs := v.pending(nil)
	h := head{title: tx("新任务"), actions: func() {
		s.projectOverview(c, pal, v)
		s.sideToggleButton(c, pal, v)
		s.homeMenu(c, pal, v)
	}}
	pageHeader(c, pal, h)
	s.sideColumn(c, pal, v, nil, func() {
		body := func() { s.homeBody(c, pal, v, s.wsName(v.ws), as, qs) }
		if !s.projectOverviewDocked(c, v) {
			ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(body)
			return
		}
		s.paneDock(c, pal, "project-overview", &v.homeSide.width, paneOwn(v.homeSide.width), body, func() {
			s.projectOverviewPane(c, pal, v)
		})
	})
}

// homeBody is the home page's question, box and ways to start, centered in
// the room the page's pane leaves.
func (s *Shell) homeBody(c *ui.Context, pal *palette, v *wsView, name string, as []*approval, qs []*question) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		// The question and the box are one group, in the page's upper
		// third, with the ways to start under them: the box used to sit
		// at the foot of the page with the question at its head and a
		// blank page between the two. The room the group leaves goes a
		// quarter above it and the rest below, so it stands at the page's
		// optical middle and the box's panels open under it, clear of the
		// question.
		sc := ui.Scroll(c).Grow(1)
		// The frame before's height: a scroll's child can only place
		// itself in a height it is given.
		center := sc.LayoutBounds().H
		sc.Children(func() {
			ui.Column(c).MinHeight(center).Padding(24, 32, 32).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(12).Children(func() {
					ui.Column(c).Gap(8).AlignItems(ui.Center).Padding(0, 0, 4).Children(func() {
						serifTitle(c, tx("要做什么？"), titleHero)
						description := fmt.Sprintf(tx("描述一个任务，Alcove 会在「%s」里完成；要动文件夹外的东西会先问你。"), name)
						if ct, ok := s.draftBot(v); ok {
							description = fmt.Sprintf(tx("描述一个任务，「%s」会在「%s」里完成；要动文件夹外的东西会先问你。"), ct.Name, name)
						}
						openingBody(c, description).MaxWidth(600).TextAlign(ui.Center)
						s.waitingHere(c, pal, v)
					})
					s.homeLayerCompactCard(c, pal, v)
					if len(s.creds) == 0 && v.ws.OwnerName() == workspace.Personal && !strings.HasPrefix(v.draftRuntime, draftTerminal) && !s.nativeModel(v, nil) {
						s.credentialHint(c, pal)
					}
					if v.err != "" {
						s.errorCard(c, pal, "err:new:"+v.ws.ID, failureOf(v.err), nil)
					}
					for _, a := range as {
						s.approvalCard(c, pal, v, a, nil)
					}
					for _, q := range qs {
						s.questionCard(c, pal, v, q, nil)
					}
					s.layerFirstOpenHint(c, v)
					s.sessionNotice(c, v)
					s.worktreeHint(c, pal, v)
					s.composer(c, pal, v, nil, &v.draft, "new:"+v.ws.ID, tx("例如：把 data/ 下的报表汇总成季度报告"), 3, v.handing, func(text string) {
						if ct, ok := s.draftBot(v); ok {
							s.handToBot(v, ct, text)
							return
						}
						s.sendComposer(v, nil, text)
					}, nil)
					s.homeStarts(c, pal, v)
					s.homeRecent(c, pal, v)
				})
				ui.Box(c).Grow(3)
			})
		})
	})
}

// homeRecentN is how many of the project's tasks its home lists.
const homeRecentN = 4

// homeRecent is the project's latest tasks under the box, the last touched
// first, each with how it stands and when: the way back into the work from
// the page one lands on, in the room the box leaves. A project with no
// tasks shows nothing.
func (s *Shell) homeRecent(c *ui.Context, pal *palette, v *wsView) {
	if !s.scope.includes(v.ws) {
		return
	}
	// What the sidebar folds away (a status group put away) stays away
	// here too.
	var list []*taskView
	for _, tk := range ordered(v) {
		if s.settings.SidebarGTD && s.statusCollapsed(s.sidebarSession(v, tk).group()) {
			continue
		}
		list = append(list, tk)
	}
	if len(list) == 0 {
		return
	}
	touched := func(tk *taskView) time.Time {
		if tk.meta.UpdatedAt.After(tk.meta.CreatedAt) {
			return tk.meta.UpdatedAt
		}
		return tk.meta.CreatedAt
	}
	sort.SliceStable(list, func(i, j int) bool { return touched(list[i]).After(touched(list[j])) })
	list = list[:min(len(list), homeRecentN)]
	t := c.Theme()
	ui.Column(c).Key("recent").Gap(4).Padding(12, 0, 0).Children(func() {
		ui.Text(c, tx("最近的任务")).FontSize(11.5).FontWeight(500).TextColor(t.TextMuted).Padding(0, 4)
		var times whenColumn
		for _, tk := range list {
			row := s.sidebarSession(v, tk)
			title := taskTitle(tk)
			r := ui.Row(c).Key("recent:"+tk.meta.ID).Height(32).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(radL).
				Cursor(ui.CursorPointer).Focusable().Label(tx("打开「") + title + "」").Transition(fade)
			if r.Hovered() {
				r.Background(pal.hover)
			}
			r.Children(func() {
				stateMarkTip(c, pal, row.status.mark, tx(row.status.word))
				ui.Text(c, title).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Text(c, times.next(touched(tk))).FontSize(12).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
			})
			if r.Clicked() {
				s.openTask(v, tk.meta.ID)
			}
		}
	})
}

// whenColumn is a list's column of times, each said once: a row whose time
// reads as the row's above leaves it blank, so a column of 刚刚 says it at
// its head and not on every row.
type whenColumn string

func (w *whenColumn) next(at time.Time) string {
	word := when(at)
	if word == string(*w) {
		return ""
	}
	*w = whenColumn(word)
	return word
}

func (s *Shell) homeStarts(c *ui.Context, pal *palette, v *wsView) {
	starts := s.suggestStarts(v.ws, s.nowT())
	if len(starts) == 0 {
		return
	}
	t := c.Theme()
	ui.Column(c).Key("starts").Gap(8).Padding(4, 0, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx("你可能想做")).FontSize(11.5).FontWeight(500).TextColor(t.TextMuted)
		ui.Row(c).Gap(8).Wrap().Justify(ui.Center).Children(func() {
			for _, item := range starts {
				b := chipButton(c, pal, "start:"+item.ws+":"+item.label, item.label, false).Height(btnM.h).Padding(0, 12)
				b.Children(func() {
					ui.Text(c, item.label).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MaxWidth(300).Tooltip(item.reason + "\n" + item.prompt)
				})
				if b.Clicked() {
					dst := v
					if item.ws != v.ws.ID {
						dst = s.view(item.ws)
						if dst == nil {
							continue
						}
						s.newTask(item.ws)
					}
					text := item.prompt
					if strings.TrimSpace(dst.draft) != "" {
						text = strings.TrimRight(dst.draft, "\n") + "\n\n" + text
					}
					setDraft(&dst.draft, text)
				}
			}
		})
	})
}

// draftBot is the bot the new task goes to, if one is picked and is
// still a contact.
func (s *Shell) draftBot(v *wsView) (app.Contact, bool) {
	if v.draftBot == "" {
		return app.Contact{}, false
	}
	for _, ct := range s.otherContacts() {
		if ct.Home+"/"+ct.ID == v.draftBot {
			return ct, true
		}
	}
	return app.Contact{}, false
}

// handToBot gives the new task to a bot: a card bound to this workspace,
// the first line its title and the words its body; the bot's page then
// shows its conversation and the card in its hands.
func (s *Shell) handToBot(v *wsView, ct app.Contact, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if v.handing {
		if v.draft == "" {
			setDraft(&v.draft, text) // the box cleared it; keep it for after
		}
		return
	}
	title, _, _ := strings.Cut(text, "\n")
	title = clipRunes(strings.TrimSpace(title), 60)
	v.handing, v.err = true, ""
	wsID := v.ws.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := s.App.CreateCard(ctx, app.CardInput{Title: title, Body: text, Assignee: ct.ID, Home: ct.Home, WorkspaceID: wsID})
		s.post(func() {
			v.handing = false
			if err != nil {
				v.err = tx("没交给「") + ct.Name + "」：" + err.Error()
				if v.draft == "" {
					setDraft(&v.draft, text)
				}
				return
			}
			s.openBot(ct)
		})
	}()
}

// waitingHere is, on the new-task page, what of the workspace waits on the
// user, as one line that opens the most pressing: what is here to pick up
// before starting anew. It counts as 看板's badge counts (waitSum), only
// this workspace's part of it, in its one colour: a task that waits on the
// user's answer is named with its word; anything else, a failed run among
// it, is 待处理's count, and the row it opens says how bad it is.
func (s *Shell) waitingHere(c *ui.Context, pal *palette, v *wsView) {
	sum := s.waitingSummary(v.ws.ID)
	first := sum.first.session
	if sum.n == 0 || first == nil {
		return
	}
	label := fmt.Sprintf(tx("待处理 %d 件，先看「%s」"), sum.n, clipRunes(taskTitle(first), 18))
	if st, ok := s.statusOf(v, first); ok && sum.n == 1 && st.mark == markWait {
		label = "「" + clipRunes(taskTitle(first), 24) + "」" + tx(st.word)
	}
	fill, edge := pal.waitFill, pal.waitEdge
	b := chipButton(c, pal, "waiting-here", label, false).Margin(4, 0, 0).Background(fill).Border(1, edge)
	b.Gap(8)
	b.Children(func() {
		stateMark(c, pal, markWait)
		ui.Text(c, label).FontSize(12.5).SingleLine().Shrink(1).MinWidth(0)
		ui.Icon(c, icForward).Size(12, 12).TextColor(c.Theme().TextMuted)
	})
	if b.Clicked() {
		if sum.first.open != nil {
			sum.first.open()
		} else {
			s.openTask(v, first.meta.ID)
		}
	}
}

// homeMenu is the title bar's 更多: an organization workspace's pages from
// its owner plugin, session-layer cleanup, and removing the workspace,
// which goes at once with 撤销 for a few seconds. The default folder is
// moved in settings, not removed.
func (s *Shell) homeMenu(c *ui.Context, pal *palette, v *wsView) {
	owner := v.ws.OwnerName()
	var pages []sidecar.Contribution
	if owner != workspace.Personal {
		pages = s.contributions(owner, "settings_page")
	}
	hasLayers := v.layer.checked && v.layer.info.Eligible && v.layer.info.Initialized
	removable := v.ws.ID != s.scratchID
	hasDir := !s.isRemote() && v.ws.Dir != ""
	if len(pages) == 0 && !hasLayers && !removable && !hasDir {
		return
	}
	iconButton(c, pal, icMore, tx("更多"), false).PopoverMenuButton(func(m *ui.Menu) {
		if hasDir && m.Item(tx("Git 历史")).Chosen() {
			s.openGitHistory(v, nil)
		}
		for _, ct := range pages {
			var pg struct {
				Title string `json:"title"`
			}
			if json.Unmarshal(ct.Raw, &pg) != nil || pg.Title == "" {
				pg.Title = tx("设置")
			}
			if m.Item(s.packageTitle(owner) + " · " + pg.Title).Chosen() {
				s.page = pageView + owner + "#" + ct.ID
			}
		}
		if hasLayers {
			label := tx("清理会话层…")
			if v.layer.spaceLoaded {
				label = tx("清理会话层（占用 ") + formatBytes(v.layer.space) + "）…"
			}
			if m.Item(label).Disabled(v.layer.compacting).Chosen() {
				v.layer.confirm = true
				v.layer.compactErr = ""
				v.layer.compactNote = ""
			}
		}
		s.gitMenu(m, v, nil)
		if removable && m.Item(tx("移除工作区")).Chosen() {
			s.removeWorkspaceUndoable(v)
		}
	})
}

// credentialHint asks for a model credential before the first task.
func (s *Shell) credentialHint(c *ui.Context, pal *palette) {
	t := c.Theme()
	cardBox(c, pal, cardPlain).Gap(12).Padding(12, 12).AlignItems(ui.Center).Background(t.Accent.Alpha(0.07).Over(pal.content)).Border(1, t.Accent.Alpha(0.2)).Children(func() {
		ui.Icon(c, icAlert).Size(16, 16).TextColor(t.Accent)
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, tx("还没有模型凭据")).FontSize(13).FontWeight(600)
			ui.Text(c, tx("添加一个模型 API 密钥后才能执行任务。")).FontSize(12.5).TextColor(t.TextMuted)
		})
		if button(c, btnSecondary, tx("去添加")).Clicked() {
			s.page, s.prefs.tab = PageSettings, tabModel
		}
	})
}

func (s *Shell) dirRows(c *ui.Context, pal *palette, ws, dir string, depth int) {
	t := c.Theme()
	l := s.listing(dir)
	indent := float32(8 + depth*16)
	switch {
	case l.loading:
		ui.Row(c).Padding(4, indent).Children(func() { ui.Spinner(c).Size(12, 12) })
		return
	case l.err != "":
		ui.Text(c, l.err).FontSize(12).TextColor(t.Danger).Padding(4, indent)
		return
	case len(l.entries) == 0 && depth == 0:
		ui.Text(c, tx("文件夹是空的。")).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 8)
		return
	}
	for _, e := range l.entries {
		path := filepath.Join(dir, e.Name())
		isDir := e.IsDir()
		open := s.panels.open[path]
		r := ui.Row(c).Key(path).Height(28).Gap(8).Padding(0, 8, 0, indent).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(e.Name()).Transition(fade)
		switch {
		case s.selectedFile(ws) == path:
			r.Background(pal.selected)
		case r.Hovered():
			r.Background(pal.hover)
		}
		r.Children(func() {
			ui.Row(c).Width(10).Shrink(0).Justify(ui.Center).Children(func() {
				if isDir {
					arrow := ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle)
					target := float32(-90)
					if open {
						target = 0
					}
					arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
				}
			})
			if isDir {
				ui.Icon(c, icFolder).Size(14, 14).TextColor(t.Accent.Alpha(0.8))
			} else {
				fileTypeIcon(c, pal, path, 14)
			}
			ui.Text(c, e.Name()).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
		})
		if r.Clicked() {
			if isDir {
				if s.panels.open == nil {
					s.panels.open = map[string]bool{}
				}
				s.panels.open[path] = !open
			} else {
				mv := s.views[ws]
				if mv != nil && mv.desk.openTreeFile(mv, path) {
					return
				}
				if mv != nil && s.askUnsaved(mv, path) {
					return
				}
				if mv != nil && s.switchToFile(mv, path) {
					return
				}
				s.openPath(ws, path)
			}
		}
		if isDir && open && depth < 8 {
			s.dirRows(c, pal, ws, path, depth+1)
		}
	}
}

// listing returns a folder's entries, reading them in the background the
// first time and again once staleFiles marked them: folders first, hidden
// files and .git left out.
func (s *Shell) listing(dir string) *dirListing {
	if s.panels.dirs == nil {
		s.panels.dirs = map[string]*dirListing{}
	}
	l := s.panels.dirs[dir]
	switch {
	case l == nil:
		l = &dirListing{loading: true}
		s.panels.dirs[dir] = l
	case l.stale && !l.reading:
		l.stale = false
	default:
		return l
	}
	l.reading = true
	go func() {
		all, err := os.ReadDir(dir)
		var keep []os.DirEntry
		for _, e := range all {
			if !strings.HasPrefix(e.Name(), ".") {
				keep = append(keep, e)
			}
		}
		sort.SliceStable(keep, func(i, j int) bool {
			if keep[i].IsDir() != keep[j].IsDir() {
				return keep[i].IsDir()
			}
			return strings.ToLower(keep[i].Name()) < strings.ToLower(keep[j].Name())
		})
		if len(keep) > 500 {
			keep = keep[:500]
		}
		s.post(func() {
			l.loading, l.reading, l.entries, l.err = false, false, keep, ""
			if err != nil {
				l.err = tx("读不了这个文件夹：") + describe(err)
			}
		})
	}()
	return l
}

// staleFiles marks the folders read under dir, dir itself included, to be
// read again the next time the file tree shows them. A folder being read
// is read once more after, since the read may have missed the change.
func (s *Shell) staleFiles(dir string) {
	if dir == "" {
		return
	}
	dir = filepath.Clean(dir)
	for p, l := range s.panels.dirs {
		if p = filepath.Clean(p); p == dir || strings.HasPrefix(p, dir+string(filepath.Separator)) {
			l.stale = true
		}
	}
}

// changedFiles lists the files a task's tool calls wrote or edited, in the
// order first touched.
func changedFiles(sess *events.Session) (paths []string, created map[string]bool) {
	return filesIn(sess.Entries)
}

// filesIn lists the files the tool calls among entries wrote or edited, in
// the order first touched, and the ones they made.
func filesIn(entries []*events.Entry) (paths []string, created map[string]bool) {
	ch := changesIn(entries)
	created = map[string]bool{}
	for _, f := range ch.files {
		paths = append(paths, f.path)
		if f.created {
			created[f.path] = true
		}
	}
	return paths, created
}

func argPath(args string) string {
	for _, k := range []string{"file_path", "path"} {
		if v := jsonString(args, k); v != "" {
			return v
		}
	}
	return ""
}

func relTo(dir, p string) string {
	if filepath.IsAbs(p) {
		// macOS reaches /tmp and /var through /private; a CLI that reports
		// real paths names the same file under the other spelling.
		for _, d := range []string{dir, "/private" + dir, strings.TrimPrefix(dir, "/private")} {
			if r, err := filepath.Rel(d, p); err == nil && !strings.HasPrefix(r, "..") {
				return r
			}
		}
	}
	return p
}

// absIn is a path a tool call names, made absolute in the workspace.
func absIn(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return filepath.Join(dir, p)
}

// openPath opens a file of workspace ws, wherever in the window it was
// clicked (the files card, a task's changed files, a call's path): in the
// pane through a plugin when one previews its kind (openPreview), else in
// the built-in right-hand file preview pane (openFilePreview).
func (s *Shell) openPath(ws, path string) { s.openPinned(ws, path, nil) }

// openPinned is openPath for a file that must stay where pin found it; a nil
// pin follows the path.
func (s *Shell) openPinned(ws, path string, pin *filePin) {
	go func() {
		if ws == "" {
			// A bot's step names a file of no workspace.
			s.openDefault(path)
			return
		}
		if s.previews(ws, path) {
			s.openPluginFile(ws, path, pin)
			return
		}
		s.openFilePreview(ws, path, pin)
	}()
}

// previews reports whether a plugin previews a workspace file.
func (s *Shell) previews(ws, path string) bool {
	if s.Previews != nil {
		return s.Previews(ws, path)
	}
	return s.App != nil && s.App.Previews(ws, path)
}

// openDefault opens a file with its default application.
func (s *Shell) openDefault(path string) {
	if s.OpenPath == nil {
		return
	}
	if err := s.OpenPath(path); err != nil {
		s.post(func() { s.notice = tx("打不开 ") + path + "：" + describe(err) })
	}
}

// The new-session composer groups all workspaces regardless of the sidebar filter.
func (s *Shell) workspaceChoices(m *ui.Menu, current string) {
	names := map[string]int{}
	for _, w := range s.workspaces {
		names[s.wsName(w)]++
	}
	shown := false
	for _, group := range []struct {
		scope sidebarScope
		label string
	}{{scopePersonal, tx("个人")}, {scopeOrg, tx("组织")}} {
		first := true
		showGroup := func() {
			if !first {
				return
			}
			if shown {
				m.Separator()
			}
			m.Item(group.label).Disabled(true)
			first = false
			shown = true
		}
		for _, w := range s.workspaces {
			if !group.scope.includes(w) {
				continue
			}
			showGroup()
			name := s.wsName(w)
			if names[name] > 1 {
				name += " · " + shortDir(w.Dir)
			}
			if m.Item(name).Radio(w.ID == current).Chosen() {
				if s.scope != scopeAll {
					s.scope = group.scope
				}
				s.newTask(w.ID)
			}
		}
		if s.isRemote() && s.remote.activeRole == mesh.RoleReadOnly {
			continue
		}
		if group.scope == scopePersonal && (s.PickFolder != nil || s.isRemote()) {
			showGroup()
			if m.Item(tx("添加") + tx(wsKinds[wsFolder].noun) + "…").Chosen() {
				s.createWorkspace()
			}
		}
		if group.scope == scopeOrg && s.PickFolder != nil && (!s.isRemote() || s.showsHost()) {
			showGroup()
			if m.Item(tx(addOrgFolder)).Chosen() {
				s.pickTeamFolder()
			}
		}
	}
}
