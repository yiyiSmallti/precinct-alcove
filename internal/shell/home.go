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
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A workspace's home is where a new task starts: the question, and the
// composer at the foot, where a task's composer is, so that sending the
// first message changes the page over it and not the composer. Its tasks
// are in the sidebar, not repeated here; the workspace's files are in a
// panel on the right that folds away. Where the workspace is, whose it is and the
// model show in the title bar and the composer; the title bar's 更多 opens
// an organization workspace's pages from its owner plugin (sync, cloud
// runs) and removes the workspace.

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
	t := c.Theme()
	s.ensureLayerInfo(v)
	as, qs := v.pending(nil)
	name := v.ws.Name
	if v.ws.ID == s.scratchID {
		name = "默认文件夹"
	}
	topBar(c, pal, func() {
		if v.ws.ID == s.scratchID {
			ui.Icon(c, icHome).Size(16, 16).TextColor(t.TextMuted)
		} else {
			wsTile(c, pal, initial(name), 22)
		}
		// The folder is the workspace's name; its path is for the curious.
		ui.Text(c, name).FontSize(14).Bold().SingleLine().Shrink(0).Tooltip(shortDir(v.ws.Dir))
		if v.ws.OwnerName() != workspace.Personal {
			tag(c, pal, "组织")
		}
		ui.Spacer(c)
		s.sideToggleButton(c, pal, v)
		s.homeMenu(c, pal, v)
	})
	s.sideColumn(c, pal, v, nil, func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			scrollFading(c, pal, nil, func() {
				ui.Column(c).Padding(44, 32, 28).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Width(720).MaxWidthPercent(100).Gap(24).Children(func() {
						ui.Column(c).Gap(10).AlignItems(ui.Center).Padding(8, 0, 4).Children(func() {
							display(c, pal, "要做什么？", 32)
							where := "在「" + name + "」里"
							who := "Alcove 会"
							if ct, ok := s.draftBot(v); ok {
								who = "「" + ct.Name + "」会"
							}
							ui.Text(c, "描述一个任务，"+who+where+"完成，越界前先问你。").FontSize(14).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(600).LineHeight(1.5)
							s.assigneePicker(c, pal, v)
							s.waitingHere(c, pal, v)
						})
					})
				})
			})
			ui.Column(c).Padding(0, 32, 18).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(720).MaxWidthPercent(100).Gap(10).Children(func() {
					s.homeLayerCompactCard(c, pal, v)
					if len(s.creds) == 0 && v.ws.OwnerName() == workspace.Personal {
						s.credentialHint(c, pal)
					}
					if v.err != "" {
						errorNote(c, v.err)
					}
					for _, a := range as {
						s.approvalCard(c, pal, v, a)
					}
					for _, q := range qs {
						s.questionCard(c, pal, v, q)
					}
					s.layerFirstOpenHint(c, v)
					s.sessionNotice(c, v)
					s.composer(c, pal, v, nil, &v.draft, "例如：把 data/ 下的报表汇总成季度报告", 3, v.handing, func(text string) {
						if ct, ok := s.draftBot(v); ok {
							s.handToBot(v, ct, text)
							return
						}
						s.send(v, nil, text)
					}, nil)
				})
			})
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

// assigneePicker is, on the new-task page, who takes the task: Index, who
// runs it here herself (or hands it on), or one of the bots, whose card is
// bound to this workspace.
func (s *Shell) assigneePicker(c *ui.Context, pal *palette, v *wsView) {
	others := s.otherContacts()
	if len(others) == 0 {
		return
	}
	cur, _ := s.draftBot(v)
	ui.Row(c).Key("assignee").Margin(8, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Justify(ui.Center).Children(func() {
		ui.Text(c, "交给").FontSize(12.5).TextColor(c.Theme().TextMuted)
		b := chipButton(c, pal, "assignee:index", "交给「"+s.agentName()+"」", cur.ID == "")
		b.Children(func() {
			avatar(c, s.indexFace(), 16)
			ui.Text(c, s.agentName()).FontSize(12.5).SingleLine()
		})
		if b.Clicked() {
			v.draftBot = ""
		}
		for _, ct := range others {
			ct := ct
			key := ct.Home + "/" + ct.ID
			b := chipButton(c, pal, "assignee:"+key, "交给「"+ct.Name+"」", v.draftBot == key && cur.ID != "")
			b.Children(func() {
				s.botFace(c, ct, 16)
				ui.Text(c, ct.Name).FontSize(12.5).SingleLine()
			})
			if b.Clicked() {
				v.draftBot = key
			}
		}
	})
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
			v.draft = text // the box cleared it; keep it for after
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
				v.err = "没交给「" + ct.Name + "」：" + err.Error()
				if v.draft == "" {
					v.draft = text
				}
				return
			}
			s.openBot(ct)
		})
	}()
}

// waitingHere is, on the new-task page, the workspace's tasks that wait
// on the user, as one line that opens the first: what is here to pick up
// before starting anew.
func (s *Shell) waitingHere(c *ui.Context, pal *palette, v *wsView) {
	var first *taskView
	n := 0
	for _, tk := range ordered(v) {
		if v.waiting(tk) {
			if first == nil {
				first = tk
			}
			n++
		}
	}
	if first == nil {
		return
	}
	label := "「" + clipRunes(taskTitle(first), 24) + "」等你" + v.waitWord(first)
	if n > 1 {
		label = fmt.Sprintf("%d 个任务等你处理，先看「%s」", n, clipRunes(taskTitle(first), 18))
	}
	b := chipButton(c, pal, "waiting-here", label, false).Margin(6, 0, 0).Background(pal.waiting.Alpha(0.1))
	b.Gap(8)
	b.Children(func() {
		stateMark(c, pal, markWait)
		ui.Text(c, label).FontSize(12.5).SingleLine().Shrink(1).MinWidth(0)
		ui.Icon(c, icForward).Size(12, 12).TextColor(c.Theme().TextMuted)
	})
	if b.Clicked() {
		s.openTask(v, first.meta.ID)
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
	if len(pages) == 0 && !hasLayers && !removable {
		return
	}
	iconButton(c, pal, icMore, "更多", false).PopoverMenuButton(func(m *ui.Menu) {
		for _, ct := range pages {
			var pg struct {
				Title string `json:"title"`
			}
			if json.Unmarshal(ct.Raw, &pg) != nil || pg.Title == "" {
				pg.Title = "设置"
			}
			if m.Item(displayName(owner) + " · " + pg.Title).Chosen() {
				s.page = pageView + owner + "#" + ct.ID
			}
		}
		if hasLayers {
			label := "清理会话层…"
			if v.layer.spaceLoaded {
				label = "清理会话层（占用 " + formatBytes(v.layer.space) + "）…"
			}
			if m.Item(label).Disabled(v.layer.compacting).Chosen() {
				v.layer.confirm = true
				v.layer.compactErr = ""
				v.layer.compactNote = ""
			}
		}
		if removable && m.Item("移除工作区").Chosen() {
			s.removeWorkspaceUndoable(v)
		}
	})
}

// credentialHint asks for a model credential before the first task.
func (s *Shell) credentialHint(c *ui.Context, pal *palette) {
	t := c.Theme()
	cardBox(c, pal, cardPlain).Gap(12).Padding(12, 14).AlignItems(ui.Center).Background(t.Accent.Alpha(0.07).Over(pal.content)).Border(1, t.Accent.Alpha(0.2)).Children(func() {
		ui.Icon(c, icAlert).Size(16, 16).TextColor(t.Accent)
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, "还没有模型凭据").FontSize(13).FontWeight(600)
			ui.Text(c, "添加一个模型 API key 后才能执行任务。").FontSize(12.5).TextColor(t.TextMuted)
		})
		if button(c, btnSecondary, "去添加").Clicked() {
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
		ui.Row(c).Padding(6, indent).Children(func() { ui.Spinner(c).Size(12, 12) })
		return
	case l.err != "":
		ui.Text(c, l.err).FontSize(12).TextColor(t.Danger).Padding(6, indent)
		return
	case len(l.entries) == 0 && depth == 0:
		ui.Text(c, "文件夹是空的。").FontSize(12.5).TextColor(t.TextMuted).Padding(8, 8)
		return
	}
	for _, e := range l.entries {
		path := filepath.Join(dir, e.Name())
		isDir := e.IsDir()
		open := s.panels.open[path]
		r := ui.Row(c).Key(path).Height(28).Gap(7).Padding(0, 8, 0, indent).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(e.Name()).Transition(fade)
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
			ic, col := icFile, t.TextMuted
			if isDir {
				ic, col = icFolder, t.Accent.Alpha(0.8)
			}
			ui.Icon(c, ic).Size(14, 14).TextColor(col)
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
				l.err = "读不了这个文件夹：" + describe(err)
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
		if r, err := filepath.Rel(dir, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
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
func (s *Shell) openPath(ws, path string) {
	go func() {
		if s.previews(ws, path) {
			s.openPluginFile(ws, path)
			return
		}
		s.openFilePreview(ws, path)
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
		s.post(func() { s.notice = "打不开 " + path + "：" + describe(err) })
	}
}
