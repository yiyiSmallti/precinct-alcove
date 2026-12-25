package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// 看板's filter: five dimensions — folder, state, executor, pull request and
// device — each a set of the values picked. Within one a row passes on any
// of them; across them it has to pass every one that has a pick. An empty
// set narrows nothing. What is picked is kept per device the window shows
// (this computer, or each remote host), across restarts.

// boardFilters is what the board is narrowed to.
type boardFilters struct {
	WS      []string `json:"ws,omitempty"`      // workspace IDs
	States  []string `json:"states,omitempty"`  // keys of taskGroups, or panelFilterTerminal
	Bots    []string `json:"bots,omitempty"`    // executors, by botKey
	PRs     []string `json:"prs,omitempty"`     // prFilter keys
	Devices []string `json:"devices,omitempty"` // device keys (rowDevice)
}

// count is how many values are picked in all, the number the button shows.
func (f boardFilters) count() int {
	return len(f.WS) + len(f.States) + len(f.Bots) + len(f.PRs) + len(f.Devices)
}

func (f boardFilters) active() bool { return f.count() > 0 }

// toggleValue adds v to the set at *set, or takes it out when it is there.
func toggleValue(set *[]string, v string) {
	if i := slices.Index(*set, v); i >= 0 {
		*set = slices.Delete(*set, i, i+1)
		return
	}
	*set = append(*set, v)
}

// anyOf reports whether a set lets v through: an empty one lets all.
func anyOf(set []string, v string) bool {
	return len(set) == 0 || slices.Contains(set, v)
}

// passes reports whether a row passes every dimension that has a pick.
func (f boardFilters) passes(r taskRow) bool {
	if len(f.States) > 0 {
		ok := false
		for _, k := range f.States {
			if k == panelFilterTerminal && r.term || k != panelFilterTerminal && taskGroups[r.group].key == k {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return anyOf(f.WS, r.ws) && anyOf(f.Bots, r.botKey()) && anyOf(f.PRs, r.prKey()) && anyOf(f.Devices, r.device)
}

// The pull request states a row is filtered by, in the menu's order.
const (
	prNone     = "none"
	prDraft    = "draft"
	prReview   = "review"
	prFailing  = "failing"
	prApproved = "approved"
	prMerged   = "merged"
	prClosed   = "closed"
)

var prFilters = []struct{ key, title string }{
	{prNone, "没有 PR"},
	{prDraft, "草稿"},
	{prReview, "待评审"},
	{prFailing, "检查失败"},
	{prApproved, "已批准"},
	{prMerged, "已合并"},
	{prClosed, "已关闭"},
}

// prFilter is where a pull request falls among prFilters. How it ended
// comes first, then a draft; an open one with a failed check is 检查失败
// whatever its review says, one approved 已批准, the rest 待评审.
func prFilter(pr *forge.PR) string {
	switch {
	case pr == nil:
		return prNone
	case pr.State == "merged":
		return prMerged
	case pr.State == "closed":
		return prClosed
	case pr.Draft:
		return prDraft
	}
	for _, ck := range pr.Checks {
		if checkMark(ck.State) == markFail {
			return prFailing
		}
	}
	if pr.Review == "approved" {
		return prApproved
	}
	return prReview
}

// prKey is the row's pull request state as the window last read it: only
// a session has one, and only once its request was looked up — the filter
// asks no forge itself.
func (r taskRow) prKey() string {
	if r.tk == nil {
		return prNone
	}
	return prFilter(r.tk.pr.pr)
}

// hereDevice is the device the window shows: this computer, or the remote
// host it is connected to.
func (s *Shell) hereDevice() string {
	if s.isRemote() {
		return s.remote.activeID
	}
	if s.App != nil && s.App.Identity != nil && s.App.Identity.ID != "" {
		return s.App.Identity.ID
	}
	return "local"
}

// markRowDevices says on each row the device its work runs on: a bot's card
// where its hands are now, everything else the device the window shows.
func (s *Shell) markRowDevices(rows []taskRow) {
	here := s.hereDevice()
	hands := map[string][2]string{}
	for _, it := range s.bots.board {
		if h := it.Hand; h != nil && h.Device != "" {
			hands[it.ID] = [2]string{h.Device, h.DeviceName}
		}
	}
	for i := range rows {
		r := &rows[i]
		r.device = here
		if strings.HasPrefix(r.key, "b:") {
			if h, ok := hands[r.id]; ok {
				r.device, r.deviceName = h[0], h[1]
			}
		}
		r.deviceName = s.deviceLabel(r.device, r.deviceName)
	}
}

// deviceLabel is how the board names a device: 本机 for this computer, the
// remote host's name, else the name the card gave.
func (s *Shell) deviceLabel(key, named string) string {
	switch {
	case s.App != nil && s.App.Identity != nil && key == s.App.Identity.ID, key == "local":
		return tx("本机")
	case s.isRemote() && key == s.remote.activeID && s.remote.activeName != "":
		return s.remote.activeName
	case named != "":
		return named
	}
	return key
}

// boardDevices reports whether the rows run on more than one device: only
// then are the device filter and the rows' device tag shown.
func boardDevices(rows []taskRow) bool {
	for _, r := range rows {
		if r.device != rows[0].device {
			return true
		}
	}
	return false
}

// clearBoardFilters drops every pick of the filter (not the search).
func (s *Shell) clearBoardFilters() { s.setBoardFilters(boardFilters{}) }

// setBoardFilters narrows the board to f and remembers it.
func (s *Shell) setBoardFilters(f boardFilters) {
	s.syncBoardFilters()
	if !f.active() && !s.boardSel.active() {
		return
	}
	s.boardSel = f
	s.saveBoardFilters()
}

// boardFilterKey is what the filter is remembered by: the device shown.
func (s *Shell) boardFilterKey() string {
	if s.isRemote() {
		return "remote:" + s.remote.activeID
	}
	return "local"
}

func (s *Shell) boardFiltersPath() string {
	if s.App == nil || s.App.Layout.Root == "" {
		return ""
	}
	return filepath.Join(s.App.Layout.Root, "board-filters.json")
}

// readBoardFilters is every remembered filter, by boardFilterKey.
func readBoardFilters(name string) map[string]boardFilters {
	m := map[string]boardFilters{}
	if name == "" {
		return m
	}
	if b, err := os.ReadFile(name); err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

// syncBoardFilters loads the filter remembered for the device shown, once
// each time the window comes to show another one.
func (s *Shell) syncBoardFilters() {
	key := s.boardFilterKey()
	if s.boardSelFor == key {
		return
	}
	s.boardSelFor = key
	s.boardSel = readBoardFilters(s.boardFiltersPath())[key]
}

// saveBoardFilters remembers the filter for the device shown.
func (s *Shell) saveBoardFilters() {
	name := s.boardFiltersPath()
	if name == "" {
		return
	}
	m := readBoardFilters(name)
	if s.boardSel.active() {
		m[s.boardFilterKey()] = s.boardSel
	} else {
		delete(m, s.boardFilterKey())
	}
	if err := fsutil.WriteJSON(name, m, 0o600); err != nil {
		s.notice = tx("无法保存看板筛选：") + describe(err)
	}
}

// boardFilterNames are the executor names the board filter offers: the
// rows' own, but for the coding CLIs on this computer (SourceLocalAgent),
// which are executors and not bots to find.
func (s *Shell) boardFilterNames(rows []taskRow) []string {
	names := []string{}
	for _, r := range rows {
		k := r.botKey()
		if k == "" || slices.Contains(names, k) || s.isLocalAgentName(k) {
			continue
		}
		names = append(names, k)
	}
	return names
}

// isLocalAgentName reports whether name is a coding CLI's contact name.
func (s *Shell) isLocalAgentName(name string) bool {
	for _, ct := range s.bots.contacts {
		if ct.Source == bots.SourceLocalAgent && ct.Name == name {
			return true
		}
	}
	return false
}

// boardFilter is the board's filter: a button saying what it narrows
// to and how many values are picked, how many rows of how many it lets
// through, and a menu of the five dimensions, each value a check of its own.
// The folder and device dimensions show only where the rows have more than
// one; a value picked stays in the menu, so it can be taken out again.
func (s *Shell) boardFilter(c *ui.Context, pal *palette, rows []taskRow, shown int) {
	t := c.Theme()
	s.syncBoardFilters()
	f := &s.boardSel
	// A folder that is gone narrows nothing (once the folders are read).
	if len(s.workspaces) > 0 {
		f.WS = slices.DeleteFunc(f.WS, func(id string) bool { return s.find(id) == nil })
	}
	n := countRows(rows)

	var parts []string
	summary := func(set []string, one func(string) string, word string) {
		switch len(set) {
		case 0:
		case 1:
			parts = append(parts, one(set[0]))
		default:
			parts = append(parts, fmt.Sprintf("%s %d", word, len(set)))
		}
	}
	summary(f.WS, func(id string) string {
		if w := s.find(id); w != nil {
			return s.wsName(*w)
		}
		return id
	}, tx("文件夹"))
	summary(f.States, func(k string) string { return stateFilterTitle(k) }, tx("状态"))
	summary(f.Bots, func(k string) string { return k }, tx("执行者"))
	summary(f.PRs, func(k string) string { return prFilterTitle(k) }, tx("PR"))
	summary(f.Devices, func(k string) string { return s.deviceLabel(k, rowDeviceName(rows, k)) }, tx("设备"))
	text := tx("全部任务")
	if len(parts) > 0 {
		text = strings.Join(parts, " · ")
	}
	on := f.active()
	b := chipButton(c, pal, "board-filter", tx("筛选看板"), on).Height(btnM.h).Shrink(1).MinWidth(0).MaxWidth(240).
		Tooltip(tx("按文件夹、状态、执行者、PR 或设备筛选，同一类可多选"))
	b.Children(func() {
		ui.Icon(c, icFolder).Size(13, 13).TextColor(pal.subtle).Shrink(0)
		ui.Text(c, text).FontSize(12.5).TextColor(t.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if on {
			ui.Text(c, fmt.Sprint(f.count())).FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(t.Accent).Shrink(0).
				Label(fmt.Sprintf(tx("已选 %d 项"), f.count()))
		}
		ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
	})
	changed := false
	pick := func(set *[]string, v string) {
		toggleValue(set, v)
		changed = true
	}
	b.PopoverMenuButton(func(m *ui.Menu) {
		heading := func(title string) { m.Item(title).Disabled(true) }
		first := true
		section := func(title string) {
			if !first {
				m.Separator()
			}
			first = false
			heading(title)
		}

		folders := 0
		for _, w := range s.workspaces {
			if s.scope.includes(w) {
				folders++
			}
		}
		if folders > 1 || len(f.WS) > 0 {
			section(tx("文件夹"))
			for _, w := range s.workspaces {
				if !s.scope.includes(w) {
					continue
				}
				if m.Item(s.wsName(w)).Checked(slices.Contains(f.WS, w.ID)).Chosen() {
					pick(&f.WS, w.ID)
					if slices.Contains(f.WS, w.ID) {
						s.curWS = w.ID // where a new task starts
					}
				}
			}
		}

		section(tx("状态"))
		counts := map[string]int{panelFilterTerminal: n.term}
		for i, g := range taskGroups {
			counts[g.key] = n.group[i]
			if n.group[i] > 0 || slices.Contains(f.States, g.key) {
				if m.Item(fmt.Sprintf("%s %d", tx(g.title), counts[g.key])).Checked(slices.Contains(f.States, g.key)).Chosen() {
					pick(&f.States, g.key)
				}
			}
		}
		if n.term > 0 || slices.Contains(f.States, panelFilterTerminal) {
			if m.Item(fmt.Sprintf("%s %d", tx("终端会话"), n.term)).Checked(slices.Contains(f.States, panelFilterTerminal)).Chosen() {
				pick(&f.States, panelFilterTerminal)
			}
		}

		if boardExecutors(rows) || len(f.Bots) > 0 {
			section(tx("执行者"))
			names := s.boardFilterNames(rows)
			for _, k := range f.Bots {
				if !slices.Contains(names, k) {
					names = append(names, k)
				}
			}
			for _, k := range names {
				if m.Item(k).Checked(slices.Contains(f.Bots, k)).Chosen() {
					pick(&f.Bots, k)
				}
			}
		}

		prCounts := map[string]int{}
		for _, r := range rows {
			prCounts[r.prKey()]++
		}
		// One state across every row narrows nothing: the section shows
		// once the rows' pull requests differ, or one is picked.
		if len(prCounts) > 1 || len(f.PRs) > 0 {
			section(tx("PR 状态"))
		}
		for _, p := range prFilters {
			if len(prCounts) <= 1 && len(f.PRs) == 0 {
				break
			}
			if prCounts[p.key] == 0 && !slices.Contains(f.PRs, p.key) {
				continue
			}
			if m.Item(fmt.Sprintf("%s %d", tx(p.title), prCounts[p.key])).Checked(slices.Contains(f.PRs, p.key)).Chosen() {
				pick(&f.PRs, p.key)
			}
		}

		if boardDevices(rows) || len(f.Devices) > 0 {
			section(tx("设备"))
			keys := []string{}
			for _, r := range rows {
				if !slices.Contains(keys, r.device) {
					keys = append(keys, r.device)
				}
			}
			for _, k := range f.Devices {
				if !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
			for _, k := range keys {
				if m.Item(s.deviceLabel(k, rowDeviceName(rows, k))).Checked(slices.Contains(f.Devices, k)).Chosen() {
					pick(&f.Devices, k)
				}
			}
		}

		if f.active() {
			m.Separator()
			if m.Item(tx("清除筛选")).Chosen() {
				*f = boardFilters{}
				changed = true
			}
		}
	})
	if changed {
		s.saveBoardFilters()
	}
	// How many rows of how many the filter and the search let through, so a
	// narrowed list is never taken for all of it.
	if s.taskFiltersActive() {
		ui.Text(c, fmt.Sprintf("%d / %d", shown, n.all)).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0).SingleLine().
			Label(fmt.Sprintf(tx("显示 %d / %d 个任务"), shown, n.all))
	}
}

// rowDeviceName is the name a row gave the device, "" when none did.
func rowDeviceName(rows []taskRow, key string) string {
	for _, r := range rows {
		if r.device == key && r.deviceName != "" {
			return r.deviceName
		}
	}
	return ""
}

func stateFilterTitle(k string) string {
	if k == panelFilterTerminal {
		return tx("终端会话")
	}
	for _, g := range taskGroups {
		if g.key == k {
			return tx(g.title)
		}
	}
	return k
}

func prFilterTitle(k string) string {
	for _, p := range prFilters {
		if p.key == k {
			return tx(p.title)
		}
	}
	return k
}

// rowDeviceTag is the small device a row's work runs on, after its title,
// shown only while the board's rows run on more than one.
func rowDeviceTag(c *ui.Context, pal *palette, r taskRow, cols boardColumns) {
	if !cols.devices || r.deviceName == "" {
		return
	}
	ui.Row(c).Height(20).Padding(0, 4).Gap(4).Radius(radM).Border(1, pal.hairline).AlignItems(ui.Center).Shrink(0).
		Label(tx("设备：") + r.deviceName).Tooltip(fmt.Sprintf(tx("运行在「%s」"), r.deviceName)).Children(func() {
		ui.Text(c, r.deviceName).FontSize(11).TextColor(pal.subtle).SingleLine().MaxWidth(96).Ellipsis("…")
	})
}
