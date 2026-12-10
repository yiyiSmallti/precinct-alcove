package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The task page's 分工全图: you, the assistant each piece of work in progress
// is with, the executor carrying it out and the device it runs on, four
// columns with a line from each to the next, colored by how the work is
// going. It stands over the page only while something is going, and becomes
// a list by assistant in a window too narrow for four columns.

const (
	// boardWide is the room four columns need: in less, the board lists
	// itself by assistant instead, with no sideways scrolling.
	boardWide float32 = 720
	// The columns' widths (the executors take what is left), the room
	// between them, and between the nodes of one column.
	boardYouW   float32 = 104
	boardAgentW float32 = 156
	boardDevW   float32 = 118
	boardColGap float32 = 22
	boardRowGap float32 = 8
	// boardHeadH is the room the columns' names take over their first node.
	boardHeadH float32 = 18
	// A node's height, by the column it is in: a work with subagents names
	// them under its title.
	boardYouH     float32 = 56
	boardAgentH   float32 = 52
	boardWorkH    float32 = 40
	boardWorkSubH float32 = 56
	boardDevH     float32 = 36
)

// boardWork is one piece of work in progress on the board.
type boardWork struct {
	key    string // unique among the board's works
	title  string
	sub    string // 2 个子代理, "" for none
	mark   mark
	word   string
	agent  string // the assistant's key
	device string // the device's name, "" for none
	open   func() // what a click on its executor node does, nil for none
}

// boardAgent is an assistant on the board: who it is, its picture, and the
// work it has in progress.
type boardAgent struct {
	key   string
	name  string
	face  func(c *ui.Context, size float32) // draws the picture, nil for none
	works []int                             // indexes into the board's works
	waits int
	m     mark
}

// tasksContentWidth is the room the task page's content column has: 720 at
// most, and less in a window too narrow for it.
func tasksContentWidth(c *ui.Context) float32 {
	w, _ := c.Size()
	return min(float32(boardWide), w-2*gutter-sideW-gutter-2*40)
}

// onIndex reports whether a task runs on Index herself, as the window names
// her.
func onIndex(tk *taskView) bool {
	if tk == nil {
		return false
	}
	kind := tk.meta.RuntimeKind()
	return kind == "dsh" || alrt.NormalizeKind(kind) == alrt.KindIndex
}

// panelTaskList is what the plugins pushed onto the panel, as the tasks page
// reads it.
func (s *Shell) panelTaskList() []app.PanelTask {
	if s.App == nil {
		return nil
	}
	list := s.App.PanelTasks
	if s.panelTasks != nil {
		list = s.panelTasks
	}
	return list()
}

// boardContact is the contact of a bot's card.
func (s *Shell) boardContact(it app.BoardItem) (app.Contact, bool) {
	for _, ct := range s.bots.contacts {
		if ct.ID == it.Assignee && (it.Home == "" || ct.Home == it.Home) {
			return ct, true
		}
	}
	return app.Contact{}, false
}

// boardWorks is the work in progress the board shows: the user's own tasks,
// the bots' cards and the plugins' tasks, each with the assistant it is with
// and the device it runs on. The assistants come in the order the work does.
func (s *Shell) boardWorks() ([]boardAgent, []boardWork) {
	var agents []boardAgent
	at := map[string]int{}
	var works []boardWork
	assist := func(key, name string, face func(*ui.Context, float32)) int {
		if i, ok := at[key]; ok {
			return i
		}
		at[key] = len(agents)
		agents = append(agents, boardAgent{key: key, name: name, face: face, m: markRun})
		return len(agents) - 1
	}
	add := func(a int, w boardWork) {
		w.agent = agents[a].key
		agents[a].works = append(agents[a].works, len(works))
		if w.mark == markWait {
			agents[a].waits++
			agents[a].m = markWait
		}
		works = append(works, w)
	}

	// The user's own tasks, at work or waiting.
	for _, row := range s.panelBuiltinFiltered("") {
		if !row.running && !row.waiting {
			continue
		}
		v := s.views[row.ws]
		if v == nil {
			continue
		}
		tk := v.tasks[row.id]
		name := s.panelExecutorLabel(row.runtime)
		var face func(*ui.Context, float32)
		switch {
		case onIndex(tk):
			name = s.agentName()
			face = func(c *ui.Context, size float32) { avatar(c, indexAvatar(), size) }
		case tk != nil:
			name = s.executorName(tk)
			if a := s.localAgent(tk); a != "" {
				face = func(c *ui.Context, size float32) { agentMark(c, a, size) }
			}
		}
		m, word := row.mark, row.state
		if row.waiting {
			m = markWait
		} else {
			m = markRun
			if word == "" {
				word = wordRunning
			}
		}
		sub := ""
		if tk != nil {
			if n := len(subagents(tk)); n > 0 {
				sub = fmt.Sprintf("%d 个子代理", n)
			}
		}
		ws, id := row.ws, row.id
		add(assist("own:"+name, name, face), boardWork{
			key:    "task:" + ws + "/" + id,
			title:  row.title,
			sub:    sub,
			mark:   m,
			word:   word,
			device: s.taskDevice(),
			open: func() {
				if v := s.view(ws); v != nil {
					s.openTask(v, id)
				}
			},
		})
	}

	// The bots' cards that no workspace holds.
	for _, it := range s.botCards() {
		m := panelTaskMark(it.State)
		if m != markRun && m != markWait {
			continue
		}
		ct, found := s.boardContact(it)
		name := it.AssigneeName
		var face func(*ui.Context, float32)
		if found {
			name = ct.Name
			face = func(c *ui.Context, size float32) { s.botFace(c, ct, size) }
		}
		a := assist("bot:"+it.Home+"/"+it.Assignee, name, face)
		var open func()
		if found {
			open = func() { s.openBot(ct) }
		}
		add(a, boardWork{
			key:    "card:" + it.ID,
			title:  it.Title,
			mark:   m,
			word:   panelStateWord(it.State),
			device: it.DeviceLabel,
			open:   open,
		})
	}

	// The plugins' tasks of task_source.
	for _, t := range s.panelTaskList() {
		if t.Offline {
			continue
		}
		m := panelTaskMark(t.State)
		if m != markRun && m != markWait {
			continue
		}
		var face func(*ui.Context, float32)
		if b := s.face(t.Plugin); b != nil {
			face = func(c *ui.Context, size float32) { avatar(c, b, size) }
		}
		add(assist("plugin:"+t.Plugin, s.pluginTitle(t.Plugin), face), boardWork{
			key:   "panel:" + t.Plugin + "/" + t.ID,
			title: t.Title,
			mark:  m,
			word:  panelStateWord(t.State),
		})
	}
	return agents, works
}

// taskBoard is the 分工全图, over the page's lists.
func (s *Shell) taskBoard(c *ui.Context, pal *palette, agents []boardAgent, works []boardWork) {
	if len(works) == 0 {
		return
	}
	t := c.Theme()
	run, wait := 0, 0
	for _, w := range works {
		switch w.mark {
		case markRun:
			run++
		case markWait:
			wait++
		}
	}
	room := tasksContentWidth(c)
	cardBox(c, pal, cardPlain).Key("board").Padding(12, 14).Gap(10).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "分工全图").FontSize(13).FontWeight(600)
			if room >= boardWide {
				ui.Text(c, "你 → 助手 → 执行者 → 设备").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
			}
			ui.Spacer(c)
			ui.RichText(c,
				ui.Span{Text: fmt.Sprintf("%d 在跑", run), Color: markColor(c, pal, markRun), Features: "tnum"},
				ui.Span{Text: " · ", Color: pal.subtle},
				ui.Span{Text: fmt.Sprintf("%d 等你", wait), Color: markColor(c, pal, markWait), Features: "tnum"},
			).FontSize(11.5)
		})
		if room < boardWide {
			s.boardList(c, pal, agents, works)
			return
		}
		s.boardMap(c, pal, agents, works, room)
	})
}

// boardNode is one node of the board's map: its box and what builds it.
type boardNode struct {
	key   string
	x, y  float32 // the node's box in the map, from its top left
	w, h  float32
	kind  cardKind
	label string
	open  func()
	body  func()
}

// boardEdge is one line of the map, from a node's right to the next one's
// left, and the chain of nodes it belongs to for the pointer's sake.
type boardEdge struct {
	from, to string
	chain    []string
	m        mark
	color    ui.Color
	lit      bool
}

// boardMap lays the work out in four columns with a line from each node to
// the next, and dims all but the chain under the pointer.
func (s *Shell) boardMap(c *ui.Context, pal *palette, agents []boardAgent, works []boardWork, room float32) {
	t := c.Theme()
	// The devices, one node each, in the order the work came.
	var devices []string
	devAt := map[string]int{}
	for _, w := range works {
		if w.device == "" {
			continue
		}
		if _, ok := devAt[w.device]; !ok {
			devAt[w.device] = len(devices)
			devices = append(devices, w.device)
		}
	}

	inner := room - 2*14 - 2
	devW := float32(0)
	gaps := 2 * boardColGap
	if len(devices) > 0 {
		devW = boardDevW
		gaps += boardColGap
	}
	workW := inner - boardYouW - boardAgentW - devW - gaps
	xAgent := boardYouW + boardColGap
	xWork := xAgent + boardAgentW + boardColGap
	xDev := xWork + workW + boardColGap

	// The nodes, column by column.
	nodes := []*boardNode{{
		key: "you", w: boardYouW, h: boardYouH, kind: cardPlain,
		body: func() {
			ui.Text(c, "你").FontSize(13).FontWeight(600).SingleLine()
			// The node is narrow: 交代了 N 件, never the whole count.
			ui.Text(c, fmt.Sprintf("%d 件", len(works))).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		},
	}}
	for _, a := range agents {
		a := a
		n := &boardNode{key: "agent:" + a.key, x: xAgent, w: boardAgentW, h: boardAgentH, kind: cardPlain}
		n.body = func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if a.face != nil {
					a.face(c, 20)
				}
				ui.Column(c).Gap(1).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, a.name).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…")
					sub := fmt.Sprintf("%d 件", len(a.works))
					if a.waits > 0 {
						sub += fmt.Sprintf(" · %d 等你", a.waits)
					}
					ui.Text(c, sub).FontSize(11).TextColor(t.TextMuted).SingleLine()
				})
			})
		}
		nodes = append(nodes, n)
	}
	for _, w := range works {
		w := w
		n := &boardNode{key: "work:" + w.key, x: xWork, w: workW, h: boardWorkH, kind: cardPlain, label: w.title}
		if w.sub != "" {
			n.h = boardWorkSubH
		}
		if w.open != nil {
			n.kind, n.open = cardClick, w.open
		}
		n.body = func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, w.title).FontSize(12.5).FontWeight(500).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				statusTag(c, pal, w.mark, w.word)
			})
			if w.sub != "" {
				ui.Text(c, w.sub).FontSize(11).TextColor(t.TextMuted).SingleLine()
			}
		}
		nodes = append(nodes, n)
	}
	for _, d := range devices {
		d := d
		n := &boardNode{key: "dev:" + d, x: xDev, w: devW, h: boardDevH, kind: cardPlain}
		n.body = func() {
			ui.Text(c, d).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		}
		nodes = append(nodes, n)
	}

	// Each column is stacked, and the stacks are centered against the
	// tallest one.
	colH := func(ns []*boardNode) float32 {
		if len(ns) == 0 {
			return 0
		}
		var h float32
		for i, n := range ns {
			if i > 0 {
				h += boardRowGap
			}
			h += n.h
		}
		return h
	}
	var cols [4][]*boardNode
	cols[0] = nodes[:1]
	cols[1] = nodes[1 : 1+len(agents)]
	cols[2] = nodes[1+len(agents) : 1+len(agents)+len(works)]
	cols[3] = nodes[1+len(agents)+len(works):]
	body := max(colH(cols[0]), colH(cols[1]), colH(cols[2]), colH(cols[3]))
	for _, col := range cols {
		y := (body - colH(col)) / 2
		for _, n := range col {
			n.y = y
			y += n.h + boardRowGap
		}
	}

	// The lines: you to each assistant, an assistant to its executors, an
	// executor to its device. The waiting ones keep their color all the way
	// up, so that what is stuck on the user reads at a glance.
	edges := []boardEdge{}
	for _, a := range agents {
		ak := "agent:" + a.key
		edges = append(edges, boardEdge{from: "you", to: ak, chain: []string{"you", ak}, m: a.m})
		for _, i := range a.works {
			w := works[i]
			wk := "work:" + w.key
			chain := []string{"you", ak, wk}
			edges = append(edges, boardEdge{from: ak, to: wk, chain: chain, m: w.mark})
			if w.device != "" {
				dk := "dev:" + w.device
				edges = append(edges, boardEdge{from: wk, to: dk, chain: append(chain, dk), m: w.mark})
			}
		}
	}

	pos := make(map[string]ui.Rect, len(nodes))
	for _, n := range nodes {
		pos[n.key] = ui.Rect{X: n.x, Y: n.y, W: n.w, H: n.h}
	}

	box := ui.Box(c).Key("board-map").Height(boardHeadH + body)
	var els []struct {
		key string
		el  ui.Element
	}
	box.Children(func() {
		for _, h := range []struct {
			x, w float32
			name string
		}{{0, boardYouW, "你"}, {xAgent, boardAgentW, "助手"}, {xWork, workW, "执行者"}, {xDev, devW, "设备"}} {
			if h.w <= 0 {
				continue
			}
			ui.Text(c, h.name).FontSize(11).TextColor(t.TextMuted).LetterSpacing(0.6).
				Absolute().Left(h.x).Top(0).Width(h.w).Height(boardHeadH)
		}
		for _, n := range nodes {
			card := cardBox(c, pal, n.kind).Key(n.key).Gap(2).Padding(7, 10).Justify(ui.Center).
				Absolute().Left(n.x).Top(boardHeadH + n.y).Width(n.w).Height(n.h)
			if n.label != "" {
				card.Label(n.label)
			}
			card.Children(n.body)
			if n.open != nil && card.Clicked() {
				n.open()
			}
			els = append(els, struct {
				key string
				el  ui.Element
			}{n.key, card})
		}
	})

	// The chain under the pointer stays whole, the rest fades.
	hovered := ""
	for _, e := range els {
		if e.el.Hovered() {
			hovered = e.key
			break
		}
	}
	inChain := func(chain []string, key string) bool {
		for _, k := range chain {
			if k == key {
				return true
			}
		}
		return false
	}
	edgeLit := func(e boardEdge) bool {
		return hovered == "" || hovered == "you" || inChain(e.chain, hovered)
	}
	lit := map[string]bool{}
	if hovered == "" || hovered == "you" {
		for _, n := range nodes {
			lit[n.key] = true
		}
	} else {
		lit[hovered] = true
		for _, e := range edges {
			if !edgeLit(e) {
				continue
			}
			for _, key := range e.chain {
				lit[key] = true
			}
		}
	}
	for _, e := range els {
		if !lit[e.key] {
			e.el.Opacity(0.32)
		}
	}
	for i := range edges {
		edges[i].color = markColor(c, pal, edges[i].m)
		edges[i].lit = edgeLit(edges[i])
	}
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		for _, e := range edges {
			a, b := pos[e.from], pos[e.to]
			col := e.color
			if !e.lit {
				col = col.Alpha(0.12)
			}
			x1, y1 := r.X+a.X+a.W, r.Y+a.Y+a.H/2
			x2, y2 := r.X+b.X, r.Y+b.Y+b.H/2
			dx := (x2 - x1) / 2
			path := (&ui.Path{}).MoveTo(x1, y1).CubeTo(x1+dx, y1, x2-dx, y2, x2, y2)
			w := float32(1.6)
			if e.m == markWait {
				w = 2
			}
			p.StrokePath(path, w, col)
		}
	})
}

// boardList is the board in a window too narrow for four columns: the work
// by assistant, each row naming its device at its end.
func (s *Shell) boardList(c *ui.Context, pal *palette, agents []boardAgent, works []boardWork) {
	for _, a := range agents {
		a := a
		var lead func()
		if a.face != nil {
			lead = func() { a.face(c, 16) }
		}
		panelGroupBox(c, pal, "bw:"+a.key, func() {
			panelGroupTitle(c, a.name, len(a.works), lead)
		}, func() {
			for _, i := range a.works {
				s.boardListRow(c, pal, works[i])
			}
		})
	}
}

// boardListRow is one piece of work in the board's narrow list: what it is,
// how it is going, and where it runs.
func (s *Shell) boardListRow(c *ui.Context, pal *palette, w boardWork) {
	t := c.Theme()
	row := ui.Row(c).Key("bl:"+w.key).Padding(9, 14).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Transition(fade)
	if w.open != nil {
		row.Cursor(ui.CursorPointer).Focusable().Label(w.title)
		if row.Hovered() {
			row.Background(pal.hover)
		}
	}
	row.Children(func() {
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, w.title).FontSize(13).FontWeight(500).SingleLine()
			if w.sub != "" {
				ui.Text(c, w.sub).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
			}
		})
		statusTag(c, pal, w.mark, w.word)
		if w.device != "" {
			tag(c, pal, w.device)
		}
	})
	if w.open != nil && row.Clicked() {
		w.open()
	}
}
