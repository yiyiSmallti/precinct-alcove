package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

const (
	// maxShownOutput is how much of one output a cell shows; the file keeps
	// all of it.
	maxShownOutput = 20_000
	// maxKernelInbox bounds what waits for the window to take it.
	maxKernelInbox = 2000
)

// notebookEditState is a notebook open as cells. nb is what is edited; the
// edit's buffer has its source while that is what shows, and is written from
// nb on the way there.
type notebookEditState struct {
	sourceMode bool
	nb         *editorx.Notebook
	err        string
	rev        int    // counts nb's changes
	bufRev     int    // the revision the buffer has
	bufAt      uint64 // the buffer's version then

	cells   map[int]*nbCellView
	list    ui.ListState
	md      *markdown.Options
	deleted []nbDeleted

	// The Python that runs the cells. trusted is set once the user agreed to
	// run this notebook's code, which ask waits for.
	trusted  bool
	ask      []int
	finding  bool
	found    bool
	python   editorx.Python
	noPython bool
	version  string
	kernel   *editorx.Kernel
	gen      int // tells events of a Python ended from the current one's
	starting bool
	ready    bool
	stopping bool
	queue    []int // keys of cells to run
	running  int   // the key of the cell running, 0 for none
	runErr   string
	inbox    *nbInbox
}

type nbDeleted struct {
	at   int
	cell *editorx.NotebookCell
}

// nbInbox holds a Python's events until the UI thread takes them.
type nbInbox struct {
	mu     sync.Mutex
	events []editorx.KernelEvent
	posted bool
}

// nbCellView is a cell on screen.
type nbCellView struct {
	buf     *editor.Buffer
	st      *editor.State
	at      uint64 // the version the cell's source is of
	editing bool   // Markdown: its source shows
	focus   bool

	outs       []nbOutputView
	run, shown int // the cell's Run and Changed outs are of, shown plus one
}

// nbOutputView is an output as the cell shows it.
type nbOutputView struct {
	text, note string
	bad        bool
	md         string
	pic        *nbPicture
}

type nbPicture struct {
	src ui.ImageSource
	err string
}

func newNotebookEdit(nb *editorx.Notebook, err error, buf *editor.Buffer) *notebookEditState {
	ns := &notebookEditState{nb: nb, bufAt: buf.Version(), cells: map[int]*nbCellView{}}
	if err != nil {
		ns.err, ns.sourceMode = tx(err.Error()), true
	}
	return ns
}

// pull takes what was typed in the cells.
func (ns *notebookEditState) pull() {
	if ns.nb == nil || ns.sourceMode {
		return
	}
	for key, cv := range ns.cells {
		if v := cv.buf.Version(); v != cv.at {
			if i := ns.nb.Index(key); i >= 0 {
				ns.nb.Cells[i].Source = cv.buf.String()
				ns.rev++
			}
			cv.at = v
		}
	}
}

// toSource writes the notebook into the edit's buffer when it changed since
// the last time.
func (ns *notebookEditState) toSource(e *fileEdit) {
	if ns.nb != nil && ns.rev != ns.bufRev {
		applyText(e.buf, ns.nb.Text())
		if ns.rev == e.savedRev && !e.unsynced {
			e.buf.MarkSaved()
		}
	}
	ns.bufRev, ns.bufAt = ns.rev, e.buf.Version()
}

// showSource moves between the cells and the source.
func (ns *notebookEditState) showSource(e *fileEdit, on bool) {
	if on {
		ns.pull()
		ns.toSource(e)
		ns.sourceMode = true
		e.autofocus = true
		return
	}
	if e.buf.Version() != ns.bufAt || ns.nb == nil {
		nb, err := editorx.ParseNotebook(e.buf.String())
		if err != nil {
			ns.err = tx(err.Error())
			return
		}
		// Cells are new ones, with keys of their own: what ran in the old
		// ones, and is still to come from them, has no place.
		ns.stopRuns()
		ns.nb, ns.cells, ns.deleted = nb, map[int]*nbCellView{}, nil
		ns.rev++
		ns.bufRev, ns.bufAt = ns.rev, e.buf.Version()
		if !e.buf.Modified() && !e.unsynced {
			e.savedRev = ns.rev
		}
	}
	ns.err, ns.sourceMode = "", false
}

// take shows text, written to disk in place of the cells. One that is not a
// notebook any more shows as source.
func (ns *notebookEditState) take(e *fileEdit, text string) {
	applyText(e.buf, text)
	ns.bufAt = ^uint64(0) // the cells are read from the source again
	ns.showSource(e, false)
	if ns.err != "" {
		ns.sourceMode = true
	}
	e.savedRev = ns.rev
}

func (ns *notebookEditState) close() {
	ns.queue, ns.ask = nil, nil
	ns.endKernel()
}

// endKernel ends the Python, and its variables with it.
func (ns *notebookEditState) endKernel() {
	ns.gen++
	if k := ns.kernel; k != nil {
		go k.Close()
	}
	ns.kernel, ns.inbox = nil, nil
	ns.starting, ns.ready, ns.stopping, ns.running = false, false, false, 0
}

// stopRuns asks the running cell to stop; asked again, it ends the Python.
func (ns *notebookEditState) stopRuns() {
	ns.queue = nil
	switch {
	case ns.running == 0 && !ns.starting:
	case ns.stopping || ns.starting:
		ns.endKernel()
		ns.runErr = tx("Python 已强制停止，变量都清空了")
	default:
		ns.stopping = true
		k := ns.kernel
		go func() { _ = k.Interrupt() }()
	}
}

// runCells runs cells by their keys, in order, once the user has agreed to
// run this notebook's code.
func (s *Shell) runCells(fp *filePreviewState, e *fileEdit, keys ...int) {
	ns := e.nbEdit
	ns.pull()
	ns.runErr = ""
	if !ns.trusted {
		ns.ask = keys
		s.findPython(fp, e)
		return
	}
	for _, key := range keys {
		i := ns.nb.Index(key)
		if i < 0 || ns.nb.Cells[i].Type != "code" || key == ns.running || slices.Contains(ns.queue, key) {
			continue
		}
		ns.queue = append(ns.queue, key)
	}
	s.pumpCells(fp, e)
}

// findPython looks for the Python the notebook would run with.
func (s *Shell) findPython(fp *filePreviewState, e *fileEdit) {
	ns := e.nbEdit
	if ns.finding || ns.found {
		return
	}
	ns.finding = true
	var py editorx.Python
	var ok bool
	s.aside(func() { py, ok = editorx.FindPython(e.root, filepath.Dir(fp.path)) }, func() {
		ns.finding, ns.found, ns.noPython, ns.python = false, ok, !ok, py
	})
}

// pumpCells starts what can start: the Python, then the next cell.
func (s *Shell) pumpCells(fp *filePreviewState, e *fileEdit) {
	ns := e.nbEdit
	if e.closed || ns.running != 0 || len(ns.queue) == 0 || ns.starting {
		return
	}
	if ns.kernel == nil {
		s.startKernel(fp, e)
		return
	}
	if !ns.ready {
		return
	}
	key := ns.queue[0]
	ns.queue = ns.queue[1:]
	i := ns.nb.Index(key)
	if i < 0 || ns.nb.Cells[i].Type != "code" {
		s.pumpCells(fp, e)
		return
	}
	cell, k := ns.nb.Cells[i], ns.kernel
	cell.ClearOutputs()
	ns.rev++
	if strings.TrimSpace(cell.Source) == "" {
		s.pumpCells(fp, e)
		return
	}
	ns.running = key
	code := cell.Source
	go func() { _ = k.Run(key, code) }() // a dead Python says so itself
}

func (s *Shell) startKernel(fp *filePreviewState, e *fileEdit) {
	ns := e.nbEdit
	ns.starting, ns.ready = true, false
	ns.gen++
	gen := ns.gen
	in := &nbInbox{}
	ns.inbox = in
	py, dir := ns.python, filepath.Dir(fp.path)
	on := func(ev editorx.KernelEvent) {
		if !in.put(ev) {
			return
		}
		// Output comes faster than a window draws: take it in bunches.
		time.AfterFunc(80*time.Millisecond, func() {
			s.post(func() {
				for _, ev := range in.take() {
					if ns.gen == gen && !e.closed {
						s.kernelEvent(fp, e, ev)
					}
				}
			})
		})
	}
	var k *editorx.Kernel
	var err error
	s.aside(func() { k, err = editorx.StartKernel(py, dir, on) }, func() {
		if ns.gen != gen || e.closed {
			if k != nil {
				go k.Close()
			}
			return
		}
		ns.starting = false
		if err != nil {
			ns.queue, ns.runErr = nil, tx("没能启动 Python：")+err.Error()
			return
		}
		ns.kernel = k
		s.pumpCells(fp, e)
	})
}

// put adds an event, and reports whether someone has to come for it.
func (in *nbInbox) put(ev editorx.KernelEvent) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	last := len(in.events) - 1
	switch {
	case ev.Type == "stream" && last >= 0 && in.events[last].Type == "stream" && in.events[last].Name == ev.Name && in.events[last].Cell == ev.Cell:
		if len(in.events[last].Text) < 4<<20 { // more than a cell keeps
			in.events[last].Text += ev.Text
		}
	case len(in.events) < maxKernelInbox || ev.Type == "done" || ev.Type == "dead" || ev.Type == "ready":
		in.events = append(in.events, ev)
	}
	come := !in.posted
	in.posted = true
	return come
}

func (in *nbInbox) take() []editorx.KernelEvent {
	in.mu.Lock()
	defer in.mu.Unlock()
	evs := in.events
	in.events, in.posted = nil, false
	return evs
}

// kernelEvent takes an event of the notebook's Python, whether or not its
// tab is in front.
func (s *Shell) kernelEvent(fp *filePreviewState, e *fileEdit, ev editorx.KernelEvent) {
	ns := e.nbEdit
	var cell *editorx.NotebookCell
	if i := ns.nb.Index(ev.Cell); i >= 0 {
		cell = ns.nb.Cells[i]
	}
	switch ev.Type {
	case "ready":
		ns.ready, ns.version = true, ev.Version
	case "stream", "output":
		if cell == nil {
			return
		}
		if ev.Type == "stream" {
			cell.AddStream(ev.Name, ev.Text)
		} else {
			cell.AddOutput(ev.Output)
		}
		ns.rev++
	case "done":
		stopped := ns.stopping
		ns.running, ns.stopping = 0, false
		if cell != nil {
			cell.Count = ev.Count
			ns.rev++
		}
		if !ev.OK && !stopped {
			// What follows counts on what failed. Stopping emptied the queue
			// itself: what is in it was asked for since.
			ns.queue = nil
		}
	case "dead":
		why := editorx.Clip(strings.TrimSpace(ev.Text), 300)
		if why != "" {
			why = tx("：") + why
		}
		ns.endKernel()
		ns.queue, ns.runErr = nil, tx("Python 意外退出，变量都清空了")+why
	}
	s.pumpCells(fp, e)
}

// view is the cell's editor.
func (ns *notebookEditState) view(s *Shell, fp *filePreviewState, e *fileEdit, cell *editorx.NotebookCell) *nbCellView {
	cv := ns.cells[cell.Key]
	if cv == nil {
		cv = &nbCellView{buf: editor.NewBuffer(cell.Source)}
		cv.at = cv.buf.Version()
		cv.st = &editor.State{Buffer: cv.buf, FitContent: true, NoScrollPastEnd: true, LineNumbers: editor.LineNumbersOn, SoftWrap: true}
		for l := range strings.Lines(cell.Source) {
			if len(l) > longLineBytes {
				cv.st.SoftWrap = false
			}
		}
		cv.st.RenderFindBar, cv.st.RenderGoToLine = e.st.RenderFindBar, e.st.RenderGoToLine
		key := cell.Key
		cv.st.OnInput = func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyEnter || ev.Mods != ui.Shift && ev.Mods != ui.Cmd {
				return false
			}
			i := ns.nb.Index(key)
			if i < 0 {
				return false
			}
			if c := ns.nb.Cells[i]; c.Type == "code" {
				s.runCells(fp, e, key)
			} else {
				cv.editing = false
			}
			if ev.Mods == ui.Shift {
				ns.next(s, fp, e, i)
			}
			return true
		}
		ns.cells[cell.Key] = cv
	}
	if cv.st.SoftWrap || cell.Type == "code" {
		lang := "cell.md"
		if cell.Type == "code" {
			lang = "cell.py"
		}
		if l := editor.LanguageFor(lang); cv.buf.Language() != l && cv.st.SoftWrap {
			cv.buf.SetLanguage(l)
		}
	}
	cv.st.Font = e.st.Font
	return cv
}

// next goes to the cell after i, as Shift+Enter does, making one at the end.
func (ns *notebookEditState) next(s *Shell, fp *filePreviewState, e *fileEdit, i int) {
	if i+1 == len(ns.nb.Cells) {
		ns.nb.Insert(i+1, "code")
		ns.rev++
	}
	ns.view(s, fp, e, ns.nb.Cells[i+1]).focus = true
	ns.list.ScrollIntoView(i + 1)
}

func (ns *notebookEditState) insert(s *Shell, fp *filePreviewState, e *fileEdit, at int, kind string) {
	cell := ns.nb.Insert(at, kind)
	ns.rev++
	cv := ns.view(s, fp, e, cell)
	cv.editing, cv.focus = true, true
	ns.list.ScrollIntoView(ns.nb.Index(cell.Key))
}

// askRestartPython ends the notebook's Python. Its variables go with it, so it
// asks; one still starting has none yet.
func (s *Shell) askRestartPython(ns *notebookEditState, e *fileEdit) {
	k := ns.kernel
	run := func() {
		if ns.kernel != k {
			return // it ended, or another took its place, while this was asked
		}
		ns.queue = nil
		ns.endKernel()
		e.setStatus(tx("Python 已重启，下次运行时从头开始"))
	}
	if !ns.ready {
		run()
		return
	}
	s.ask = &askBox{
		title: tx("重启 Python？"),
		body:  tx("所有变量会清空，正在运行的单元会停下。单元里的代码和输出都还在。"),
		ok:    tx("重启 Python"),
		run:   run,
	}
}

// notebookToolbar switches between cells and source, and runs the notebook.
func (s *Shell) notebookToolbar(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit) {
	ns := e.nbEdit
	ns.pull()
	t := c.Theme()
	ui.Row(c).Key("nb-toolbar").Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		mode := 0
		if ns.sourceMode {
			mode = 1
		}
		if segmentPick(c, pal, "nb-mode", tx("笔记本模式"), &mode, tx("笔记本"), tx("源码")) {
			ns.showSource(e, mode == 1)
		}
		if ns.sourceMode {
			if ns.err != "" {
				ui.Text(c, tx("不能按单元显示：")+ns.err).FontSize(12).TextColor(pal.waiting).SingleLine().Ellipsis("…").Tooltip(ns.err)
			}
			return
		}
		if ns.running != 0 || ns.starting {
			label, tip := tx("停止"), tx("停下正在运行的单元，变量还在")
			if ns.stopping || ns.starting {
				label, tip = tx("强制停止"), tx("结束 Python，变量会清空")
			}
			if smallButton(c, btnDanger, label).Tooltip(tip).Clicked() {
				ns.stopRuns()
			}
		} else if smallButton(c, btnPrimary, tx("全部运行")).Tooltip(tx("按顺序运行所有代码单元")).Clicked() {
			var keys []int
			for _, cell := range ns.nb.Cells {
				if cell.Type == "code" {
					keys = append(keys, cell.Key)
				}
			}
			s.runCells(fp, e, keys...)
		}
		if smallUsableButton(c, btnGhost, tx("重启 Python"), ns.kernel != nil).Tooltip(tx("结束 Python，清空所有变量")).Clicked() {
			s.askRestartPython(ns, e)
		}
		if smallButton(c, btnGhost, tx("清除输出")).Tooltip(tx("清除所有单元的输出")).Clicked() {
			for _, cell := range ns.nb.Cells {
				if cell.Type == "code" && cell.Key != ns.running && (len(cell.Outputs) > 0 || cell.Count > 0) {
					cell.ClearOutputs()
					ns.rev++
				}
			}
		}
		if smallButton(c, btnGhost, tx("+ 代码")).Clicked() {
			ns.insert(s, fp, e, len(ns.nb.Cells), "code")
		}
		if smallButton(c, btnGhost, "+ Markdown").Clicked() {
			ns.insert(s, fp, e, len(ns.nb.Cells), "markdown")
		}
		if n := len(ns.deleted); n > 0 && smallButton(c, btnGhost, tx("撤销删除")).Tooltip(tx("放回刚删除的单元")).Clicked() {
			d := ns.deleted[n-1]
			ns.deleted = ns.deleted[:n-1]
			ns.nb.Restore(d.at, d.cell)
			ns.rev++
		}
		ui.Spacer(c)
		if ns.version != "" {
			ui.Text(c, "Python "+ns.version).FontSize(11.5).TextColor(t.TextMuted).Shrink(0).Tooltip(ns.python.String())
		}
	})
}

// notebookBody is the cells.
func (s *Shell) notebookBody(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit) {
	ns := e.nbEdit
	t := c.Theme()
	bar := func(title, note string, buttons func()) { askBar(c, pal, title, note, buttons) }
	if ns.ask != nil {
		dir := filepath.Dir(fp.path)
		switch {
		case ns.finding:
			bar(tx("正在找本机的 Python"), "", func() { ui.Spinner(c).Size(12, 12) })
		case ns.noPython:
			bar(tx("没有找到 Python"), tx("装好 Python 3，或在项目里建好 .venv 再运行"), func() {
				if smallButton(c, btnGhost, tx("知道了")).Clicked() {
					ns.ask, ns.noPython = nil, false
				}
			})
		default:
			bar(tx("运行这个笔记本里的代码？"), fmt.Sprintf(tx("会用 %s 在 %s 里运行。代码能读写你的文件、访问网络，只运行你信任的笔记本。"), ns.python.String(), dir), func() {
				if smallButton(c, btnPrimary, tx("信任并运行")).Clicked() {
					keys := ns.ask
					ns.ask, ns.trusted = nil, true
					s.runCells(fp, e, keys...)
				}
				if smallButton(c, btnGhost, tx("取消")).Clicked() {
					ns.ask = nil
				}
			})
		}
	}
	if ns.runErr != "" {
		bar(tx("运行停止"), ns.runErr, func() {
			if smallButton(c, btnGhost, tx("知道了")).Clicked() {
				ns.runErr = ""
			}
		})
	}
	if ns.md == nil {
		ns.md = s.markdownOptions(pal, e.root, filepath.Dir(fp.path))
	}
	ns.md.Theme = &markdown.Theme{Link: pal.link, CodeBlockBorder: pal.edge}
	ui.List(c, &ns.list, len(ns.nb.Cells), func(i int) {
		if i < len(ns.nb.Cells) { // one may have gone while the rows build
			s.notebookCell(c, pal, fp, e, i)
		}
	}).ItemKey(func(i int) any {
		if i >= len(ns.nb.Cells) {
			return -i
		}
		return ns.nb.Cells[i].Key
	}).Grow(1).MinHeight(0).Padding(12, 16).Gap(12)
	ui.Row(c).Height(28).Shrink(0).Padding(0, 12).Gap(12).AlignItems(ui.Center).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, txn("%d 个单元", len(ns.nb.Cells))).FontSize(11.5).TextColor(t.TextMuted)
		ui.Spacer(c)
		s.editNote(c, pal, e)
	})
}

func (s *Shell) notebookCell(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit, i int) {
	ns := e.nbEdit
	t := c.Theme()
	cell := ns.nb.Cells[i]
	cv := ns.view(s, fp, e, cell)
	code := cell.Type == "code"
	cardBox(c, pal, cardPlain).Clip().Children(func() {
		ui.Row(c).Padding(4, 12).Gap(4).AlignItems(ui.Center).
			Background(pal.code).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			badge := map[string]string{"markdown": "Markdown", "raw": tx("原始文本")}[cell.Type]
			if e.tight && cell.Type == "markdown" {
				badge = "MD"
			}
			if code {
				badge = "[ ]"
				if cell.Count > 0 {
					badge = fmt.Sprintf("[%d]", cell.Count)
				}
			}
			ui.Text(c, badge).FontSize(11.5).Font(pal.mono).FontWeight(600).TextColor(t.TextMuted).Shrink(0)
			switch {
			case ns.running == cell.Key:
				ui.Spinner(c).Size(12, 12)
			case slices.Contains(ns.queue, cell.Key):
				ui.Text(c, tx("等待运行")).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
			}
			ui.Spacer(c)
			if code {
				waiting := ns.running == cell.Key || slices.Contains(ns.queue, cell.Key)
				if smallUsableButton(c, btnSecondary, tx("运行"), !waiting).Tooltip(tx("运行这个单元（Shift+Enter）")).Clicked() {
					s.runCells(fp, e, cell.Key)
				}
			} else if cell.Type == "markdown" {
				label := tx("编辑单元")
				if cv.editing {
					label = tx("看结果")
				}
				if smallButton(c, btnGhost, label).Clicked() {
					cv.editing = !cv.editing
					cv.focus = cv.editing
				}
			}
			smallButton(c, btnGhost, tx("更多")).PopoverMenuButton(func(m *ui.Menu) { s.cellMenu(m, fp, e, cell) })
		})
		if cell.Type == "markdown" && !cv.editing {
			body := ui.Column(c).Padding(12)
			if body.DoubleClicked() {
				cv.editing, cv.focus = true, true
			}
			body.Children(func() {
				if strings.TrimSpace(cell.Source) == "" {
					ui.Text(c, tx("空的 Markdown 单元，双击编辑")).FontSize(12.5).TextColor(pal.subtle)
					return
				}
				markdown.View(c, cell.Source, ns.md)
			})
		} else {
			ui.Column(c).Padding(4).MinHeight(36).Children(func() {
				el := editor.View(c, cv.st)
				if cv.focus {
					el.Focus()
				}
			})
		}
		cv.focus = false
		if code && len(cell.Outputs) > 0 {
			s.refreshOutputs(cv, cell)
			ui.Column(c).Padding(8, 12).Gap(8).
				Background(pal.content).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				for _, o := range cv.outs {
					s.notebookOutput(c, pal, ns, o)
				}
				if cell.Clipped {
					ui.Text(c, tx("输出太多，后面的没有保留")).FontSize(11.5).TextColor(pal.waiting)
				}
			})
		}
	})
}

func (s *Shell) cellMenu(m *ui.Menu, fp *filePreviewState, e *fileEdit, cell *editorx.NotebookCell) {
	ns := e.nbEdit
	i := ns.nb.Index(cell.Key)
	if i < 0 {
		return
	}
	for _, k := range [][2]string{{"code", tx("转为代码")}, {"markdown", tx("转为 Markdown")}} {
		if cell.Type != k[0] && m.Item(k[1]).Disabled(ns.running == cell.Key).Chosen() {
			cell.SetType(k[0])
			ns.view(s, fp, e, cell).editing = true
			ns.rev++
		}
	}
	m.Separator()
	if m.Item(tx("在上方插入代码")).Chosen() {
		ns.insert(s, fp, e, i, "code")
	}
	if m.Item(tx("在下方插入代码")).Chosen() {
		ns.insert(s, fp, e, i+1, "code")
	}
	if m.Item(tx("在下方插入 Markdown")).Chosen() {
		ns.insert(s, fp, e, i+1, "markdown")
	}
	m.Separator()
	if m.Item(tx("上移")).Disabled(i == 0).Chosen() && ns.nb.Move(i, -1) {
		ns.rev++
	}
	if m.Item(tx("下移")).Disabled(i == len(ns.nb.Cells)-1).Chosen() && ns.nb.Move(i, 1) {
		ns.rev++
	}
	m.Separator()
	if cell.Type == "code" && m.Item(tx("清除输出")).Disabled(ns.running == cell.Key).Chosen() {
		cell.ClearOutputs()
		ns.rev++
	}
	if m.Item(tx("删除单元")).Disabled(ns.running == cell.Key).Chosen() {
		ns.pull()
		ns.deleted = append(ns.deleted, nbDeleted{i, ns.nb.Delete(i)})
		ns.rev++
	}
}

// refreshOutputs works out what the outputs show, keeping what it made of
// those that did not change.
func (s *Shell) refreshOutputs(cv *nbCellView, cell *editorx.NotebookCell) {
	if cv.run == cell.Run && cv.shown == cell.Changed+1 {
		return
	}
	keep := len(cv.outs) - 1 // the last may have grown
	if cv.run != cell.Run || keep < 0 {
		keep = 0
	}
	cv.outs = cv.outs[:keep]
	for _, o := range cell.Outputs[keep:] {
		cv.outs = append(cv.outs, s.outputView(o))
	}
	cv.run, cv.shown = cell.Run, cell.Changed+1
}

func (s *Shell) outputView(o editorx.NotebookOutput) nbOutputView {
	v := nbOutputView{bad: o.Type == "error" || o.Name == "stderr"}
	data, _ := o.Image()
	if svg := o.SVG(); data == nil && svg != "" {
		data = []byte(svg)
	}
	if data != nil {
		pic := &nbPicture{}
		v.pic = pic
		var src ui.ImageSource
		var err error
		s.aside(func() { src, err = decodePicture(data) }, func() {
			if pic.src = src; err != nil {
				pic.err = tx("这张图显示不了：") + err.Error()
			}
		})
		return v
	}
	if md := o.Markdown(); md != "" && len(md) <= maxShownOutput {
		v.md = md
		return v
	}
	v.text = strings.TrimRight(o.Plain(), "\n")
	if cut := len(v.text) - maxShownOutput; cut > 0 {
		v.text = strings.ToValidUTF8(v.text[cut:], "")
		v.note = tx("输出较长，只显示最后一部分；保存的文件里有全部")
	}
	if o.HTML() != "" {
		v.note = tx("这是网页内容，这里只显示文字；保存后点「完成」，在预览里看完整样子")
	}
	return v
}

func (s *Shell) notebookOutput(c *ui.Context, pal *palette, ns *notebookEditState, o nbOutputView) {
	t := c.Theme()
	if o.note != "" {
		ui.Text(c, o.note).FontSize(11.5).TextColor(pal.subtle)
	}
	switch {
	case o.pic != nil && o.pic.src != nil:
		ui.Image(c, o.pic.src).AlignSelf(ui.Start).MaxWidthPercent(100)
	case o.pic != nil && o.pic.err != "":
		ui.Text(c, o.pic.err).FontSize(12).TextColor(t.TextMuted)
	case o.pic != nil:
		ui.Spinner(c).Size(14, 14)
	case o.md != "":
		markdown.View(c, o.md, ns.md)
	case o.text != "":
		color := t.Text
		if o.bad {
			color = t.Danger
		}
		ui.Text(c, o.text).FontSize(12).Font(pal.mono).TextColor(color).Selectable()
	}
}
