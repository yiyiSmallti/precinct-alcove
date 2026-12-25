package shell

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// Prefixes scope only the command palette, not names or values in the forms.
func paletteScope(query string) (scope, q string) {
	q = strings.TrimSpace(query)
	// A Chinese input method types the full-width forms, and 》 for >.
	for _, p := range [...][2]string{{">", ">"}, {"＞", ">"}, {"》", ">"}, {"@", "@"}, {"＠", "@"}} {
		if rest, ok := strings.CutPrefix(q, p[0]); ok {
			return p[1], strings.TrimSpace(rest)
		}
	}
	return "", q
}

// Keep the original order (including waiting tasks first) within each tier.
func matchCommands(all []command, query string) []command {
	if len(query) > 2048 {
		return nil
	}
	scope, q := paletteScope(query)
	if q == "" && scope == "" {
		return all[:min(14, len(all))]
	}
	q = strings.ToLower(q)
	words := strings.Fields(q)
	var tiers [7][]command
	for _, cmd := range all {
		if scope == ">" && cmd.source != "" || scope == "@" && cmd.source != "bot" {
			continue
		}
		title := strings.ToLower(cmd.title)
		rank := 5
		switch {
		case title == q:
			rank = 0
		case strings.HasPrefix(title, q):
			rank = 1
		case strings.Contains(title, q):
			rank = 2
		case matchesWords(words, title):
			rank = 3
		case slices.Contains(strings.Fields(strings.ToLower(cmd.alias)), q):
			// A keyword typed whole goes before one only holding it: "port"
			// is the ports panel before "report".
			rank = 4
		case !matchesWords(words, title+" "+cmd.sub+" "+cmd.alias+" "+cmd.hint):
			// A slip in an English keyword still finds the setting, last.
			if cmd.source != "setting" || !nearWords(words, title+" "+strings.ToLower(cmd.alias)) {
				continue
			}
			rank = 6
		}
		tiers[rank] = append(tiers[rank], cmd)
	}
	var out []command
	for _, tier := range tiers {
		out = append(out, tier...)
		if len(out) >= 40 {
			return out[:40]
		}
	}
	return out
}

// nearWords is matchesWords forgiving one typing slip in each English word
// of four letters or more.
func nearWords(words []string, text string) bool {
	fields := strings.Fields(text)
	for _, w := range words {
		if !strings.Contains(text, w) && !slices.ContainsFunc(fields, func(f string) bool { return oneSlip(w, f) }) {
			return false
		}
	}
	return true
}

// oneSlip reports whether a and b, both plain English words, differ by one
// letter missing, added, changed or swapped with its neighbour.
func oneSlip(a, b string) bool {
	plain := func(w string) bool {
		return len(w) >= 4 && strings.IndexFunc(w, func(r rune) bool { return r < 'a' || r > 'z' }) < 0
	}
	if !plain(a) || !plain(b) {
		return false
	}
	if len(a) < len(b) {
		a, b = b, a
	}
	i := 0
	for i < len(b) && a[i] == b[i] {
		i++
	}
	if len(a) == len(b) {
		return i == len(a) || a[i+1:] == b[i+1:] ||
			i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:]
	}
	return len(a) == len(b)+1 && a[i+1:] == b[i:]
}

func (p *paletteState) chooseResult(in ui.Element, list []command) {
	if in.Changed() || len(list) == 0 {
		p.sel, p.chosen, p.reveal = 0, "", true
		return
	}
	if p.chosen != "" {
		for i, item := range list {
			if item.key == p.chosen {
				if p.sel != i {
					p.sel, p.reveal = i, true
				}
				break
			}
		}
	}
	p.sel = min(p.sel, len(list)-1)
	switch {
	case in.Shortcut(0, ui.KeyDown):
		p.sel = min(p.sel+1, len(list)-1)
	case in.Shortcut(0, ui.KeyUp):
		p.sel = max(p.sel-1, 0)
	default:
		return
	}
	p.chosen, p.reveal = list[p.sel].key, true
}

func (s *Shell) paletteActions() []command {
	out := []command{{key: "shortcuts", title: tx("键盘快捷键"), alias: "快捷键一览 shortcut keybindings", icon: icKeyboard, run: func() { s.jumpSetting(tabShortcuts, "", "") }}}
	v := s.pageView()
	for _, d := range windowShortcuts {
		switch d.id {
		case "find":
			if s.page != PageTasks {
				continue
			}
		case "previous", "next":
			if v == nil || len(v.tasks) == 0 {
				continue
			}
		case "tree", "changes", "browser", "terminal", "background":
			if v == nil || s.page != pageWS+v.ws.ID {
				continue
			}
			if d.id == "terminal" && len(s.terminalSessions(v, v.tasks[v.current])) == 0 {
				continue
			}
			if d.id == "background" && s.railRunning(v, v.tasks[v.current]) == 0 {
				continue
			}
		default:
			continue
		}
		out = append(out, command{key: d.id, alias: d.id, icon: icPanel})
	}
	return out
}

func (s *Shell) paletteDestinations() []command {
	var out []command
	for _, ct := range s.bots.contacts {
		if ct.Source == bots.SourceLocalAgent {
			continue
		}
		open := func() { s.openBot(ct) }
		if ct.ID == bots.IndexID {
			open = s.openIndex
		}
		out = append(out, command{source: "bot", key: botPage(ct.Home, ct.ID), title: ct.Name, sub: "Bot · " + deviceTitle(ct.HomeName), alias: ct.ID + " " + ct.Signature, icon: icAgent, run: open})
	}
	for _, r := range s.bots.rooms {
		r := r
		out = append(out, command{source: "bot", key: roomPage(r.ID), title: r.Name, sub: tx("群聊") + " · " + fmt.Sprintf(tx("%d 人"), len(r.Members)), alias: r.ID + " " + strings.Join(roomMemberNames(r), " "), icon: icChat, run: func() { s.openRoom(r.ID) }})
	}
	for _, it := range s.bots.board {
		p := it.Project
		if p == nil || p.IssueID == "" || it.Title == "" || it.Plugin != "" {
			continue
		}
		out = append(out, command{source: "issue", key: "issue:" + it.ID, title: it.Title, sub: "Issue #" + p.IssueID + " · " + p.Repo, alias: p.ProjectID + " " + p.TicketID, icon: icBoard, run: func() {
			s.page, s.taskSel = PageTasks, "b:"+it.ID
			s.clearBoardFilters()
			s.boardSearch = it.ID
		}})
	}
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		if v == nil {
			continue
		}
		tabs := func(st *sideState, task, name string) {
			for _, tab := range st.tabs {
				key := fmt.Sprintf("tab:%s/%s/%s", w.ID, task, tab.id)
				open := func() {
					if task != "" {
						s.openTask(v, task)
					} else {
						s.newTask(w.ID)
					}
					s.sideOpen(v, tab)
				}
				alias := tab.path
				if tab.kind == tabBrowser {
					raw := tab.url
					if bt := s.webTabOf(w.ID, tab.id); bt != nil && bt.url != "" {
						raw = bt.url
					}
					if u, err := url.Parse(raw); err == nil {
						alias = u.Host + u.Path
						if u.Port() != "" {
							out = append(out, command{source: "port", key: "port:" + key, title: u.Host, sub: tx("端口 · ") + name, alias: "port " + u.Port(), icon: icGlobe, run: open})
						}
					}
				}
				out = append(out, command{source: "tab", key: key, title: s.tabTitle(tab, v), sub: tx("标签页 · ") + name, alias: "tab " + alias, icon: tabIcon(tab.kind), run: open})
			}
		}
		tabs(&v.homeSide, "", s.wsName(w))
		for _, tk := range ordered(v) {
			tabs(&tk.side, tk.meta.ID, taskTitle(tk))
		}
	}
	return append(out, s.settingCommands()...)
}

// PaletteSource searches a local index off the UI thread. Return only matching
// hits. Open runs on selection on the UI thread, like a native menu action.
type PaletteSource func(ctx context.Context, workspaceID, query string) ([]PaletteHit, error)
type PaletteHit struct {
	ID, Title, Detail string
	Open              func()
}
type PaletteSources struct {
	Chats, Issues, Ports PaletteSource
}
