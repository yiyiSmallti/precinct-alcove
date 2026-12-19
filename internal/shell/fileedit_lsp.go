package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/lsp"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// 语言服务：定义、引用、说明和大纲先问电脑上已装的语言服务，问不到就按名字
// 找。服务会读项目、可能运行它的构建脚本，所以每个项目先问过用户才启动。

const (
	// lookUpTime is how long a search waits for a server, which may first
	// have to start and read the project.
	lookUpTime  = 90 * time.Second
	hoverTime   = 20 * time.Second
	outlineTime = 90 * time.Second
)

// codeNav is the window's language servers.
type codeNav struct {
	servers *lsp.Manager
	ask     *navAsk
}

// navAsk is the question whether a project's server may start.
type navAsk struct {
	root, name string
	again      func() // the search that asked
}

// navTarget is the server for a file being edited, as last looked up.
type navTarget struct {
	lsp.Target
	trust app.CodeTrust
}

// ready reports whether the server may be asked.
func (t navTarget) ready() bool {
	return t.Server != nil && t.Bin != "" && t.trust == app.CodeTrustAllowed
}

// navLook finds an edit's server. Make it on the UI thread, run it off it.
type navLook struct {
	root, file, repo, base string
	app                    *app.App
	off                    bool
}

func (s *Shell) navLook(v *wsView, e *fileEdit, file string) navLook {
	l := navLook{root: e.root, file: file, app: s.App, repo: v.ws.Dir, off: s.ownSettings().Editor.NoLanguageServers || e.root == "" || s.App == nil}
	for _, tk := range v.tasks {
		if wt := tk.meta.Worktree; wt != nil && wt.Dir() == e.root {
			l.base = wt.Base
		}
	}
	return l
}

func (l navLook) run() navTarget {
	if l.off {
		return navTarget{}
	}
	t := navTarget{Target: lsp.Find(l.root, l.file)}
	if t.Server != nil {
		t.trust = l.app.CodeTrustOf(l.root, l.repo, l.base)
	}
	return t
}

// languageServers is the window's manager, made when first needed.
func (s *Shell) languageServers() *lsp.Manager {
	if s.codeNav.servers == nil {
		drop := termsess.Dropped(os.Environ())
		env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return slices.Contains(drop, k)
		})
		s.codeNav.servers = lsp.NewManager(lsp.Config{Env: env, Changed: func() {
			// Not post: it may be called with mu held.
			if s.Post != nil && !s.quitting.Load() {
				s.Post(func() {})
			}
		}})
	}
	return s.codeNav.servers
}

// stopServers stops the servers of the projects in dir. Not on the UI
// thread.
func (s *Shell) stopServers(dir string) {
	s.mu.Lock()
	m := s.codeNav.servers
	s.mu.Unlock()
	if m != nil && dir != "" {
		m.StopUnder(dir)
	}
}

// closeServers ends the servers before Alcove quits.
func (s *Shell) closeServers() {
	s.mu.Lock()
	m := s.codeNav.servers
	s.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

// navDocs are the files being edited in e's folder, e's own first: their
// text, saved or not, is what the server answers about.
func (s *Shell) navDocs(file string, e *fileEdit) []lsp.Doc {
	doc := func(path string, e *fileEdit) lsp.Doc {
		snap := e.buf.Snapshot()
		return lsp.Doc{Path: path, ID: e.buf, Version: snap.Version(), Text: snap.String}
	}
	docs := []lsp.Doc{doc(file, e)}
	for _, changed := range []bool{true, false} {
		s.allEdits(func(_ *wsView, fp *filePreviewState) {
			if o := fp.edit; o != e && o.st != nil && o.root == e.root && o.dirty() == changed {
				docs = append(docs, doc(fp.path, o))
			}
		})
	}
	return docs
}

// findNav looks up the edit's server again.
func (s *Shell) findNav(v *wsView, fp *filePreviewState, e *fileEdit) {
	if k := fp.meta.Kind; k != filepreview.KindCode || e.st == nil {
		return
	}
	look := s.navLook(v, e, fp.path)
	var t navTarget
	s.aside(func() { t = look.run() }, func() { e.lang = t })
}

// navFound is what a search of the code found, and by whom.
type navFound struct {
	editorx.Lookup
	target   navTarget
	byServer bool
	why      error // why the server has no answer
}

// navSearch is a search for word, off the UI thread.
type navSearch struct {
	look    navLook
	servers *lsp.Manager
	docs    []lsp.Doc
	text    string
	offset  int
	word    string
	uses    bool
}

func (n navSearch) run(ctx context.Context) navFound {
	f := navFound{target: n.look.run()}
	if f.target.ready() {
		q := lsp.Query{Target: f.target.Target, Docs: n.docs, File: n.look.file, Offset: n.offset}
		sctx, cancel := context.WithTimeout(ctx, lookUpTime)
		defer cancel()
		var at []lsp.Location
		if n.uses {
			at, f.Partial, f.why = n.servers.References(sctx, q)
		} else {
			at, f.why = n.servers.Definition(sctx, q)
		}
		if ctx.Err() != nil {
			return f
		}
		if len(at) > 0 {
			f.References, f.byServer = at, true
			return f
		}
	}
	if n.uses {
		f.Lookup = editorx.FindReferences(ctx, n.look.root, n.look.file, n.text, n.word, navResultsMax)
	} else {
		f.Lookup = editorx.FindDefinitions(ctx, n.look.root, n.look.file, n.text, n.word)
	}
	return f
}

// byName says why the results are by name alone, "" when nothing better
// could be had.
func (f navFound) byName(indexing bool) string {
	t := f.target
	switch {
	case f.byServer || t.Server == nil || t.trust == app.CodeTrustDenied && t.Bin != "":
		return ""
	case t.Bin == "":
		return fmt.Sprintf(tx("没有装 %s，下面是按名字找到的"), t.Name)
	case !t.ready():
		return tx("下面是按名字找到的")
	case errors.Is(f.why, context.DeadlineExceeded):
		return fmt.Sprintf(tx("%s 太久没有回答，下面是按名字找到的"), t.Name)
	case errors.Is(f.why, lsp.ErrUnsupported):
		return fmt.Sprintf(tx("%s 不支持这项查找，下面是按名字找到的"), t.Name)
	case f.why != nil:
		return fmt.Sprintf(tx("%s 没有回答（%s），下面是按名字找到的"), t.Name, editorx.FirstLine(f.why.Error()))
	case indexing:
		return fmt.Sprintf(tx("%s 还在读取项目，下面是按名字找到的"), t.Name)
	}
	return fmt.Sprintf(tx("%s 没有找到，下面是按名字找到的"), t.Name)
}

// navOpen opens a place in the code: in the editor when it is in the
// workspace, for reading when it is in a library outside it.
func (s *Shell) navOpen(v *wsView, e *fileEdit, file string, line, col int) {
	if e.root != "" && !editorx.Within(filepath.Clean(e.root), filepath.Clean(file)) {
		s.openPathAt(v.ws.ID, file, line)
		return
	}
	s.openEditAt(v, file, line, col)
}

// askServer has the bar ask whether the project's server may start, after a
// search that could have used it.
func (s *Shell) askServer(e *fileEdit, t navTarget, again func()) {
	if t.Server == nil || t.Bin == "" || t.trust != app.CodeTrustUnasked {
		return
	}
	s.codeNav.ask = &navAsk{root: e.root, name: t.Name, again: again}
}

// trustBar asks it, over every edit of the project.
func (s *Shell) trustBar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	ask := s.codeNav.ask
	if ask == nil || ask.root != e.root || s.ownSettings().Editor.NoLanguageServers {
		return
	}
	askBar(c, pal, fmt.Sprintf(tx("用 %s 查找这个项目的代码？"), ask.name), tx("查得更准，还能看说明。它可能运行项目的构建脚本、下载依赖，只对信任的项目开启。"), func() {
		if smallButton(c, btnPrimary, tx("信任并启动")).Clicked() {
			s.codeNav.ask = nil
			s.setCodeTrust(v, e.root, app.CodeTrustAllowed, ask.again)
		}
		if smallButton(c, btnGhost, tx("不用")).Clicked() {
			s.codeNav.ask = nil
			s.setCodeTrust(v, e.root, app.CodeTrustDenied, nil)
		}
	})
}

// setCodeTrust keeps the answer for the folder, has its open files follow
// it, and then runs then.
func (s *Shell) setCodeTrust(v *wsView, root string, t app.CodeTrust, then func()) {
	var err error
	a := s.App
	if a == nil {
		return
	}
	s.aside(func() {
		if err = a.SetCodeTrust(root, t); err == nil && t != app.CodeTrustAllowed && s.Post != nil {
			s.stopServers(root)
		}
	}, func() {
		if err != nil {
			s.notice = tx("没有记住这个选择：") + describe(err)
			return
		}
		s.refreshNav()
		if then != nil {
			then()
		}
	})
}

// refreshNav looks the server of every open file up again.
func (s *Shell) refreshNav() {
	s.allEdits(func(v *wsView, fp *filePreviewState) {
		fp.edit.outlineAt, fp.edit.outlineByServer = 0, false
		s.findNav(v, fp, fp.edit)
	})
}

// setLanguageServers turns the use of language servers on or off.
func (s *Shell) setLanguageServers(on bool) {
	ed := s.settings.Editor
	ed.NoLanguageServers = !on
	s.saveEditorSettings(ed)
	if s.elsewhere() {
		return // another computer's
	}
	s.codeNav.ask = nil
	if m := s.codeNav.servers; !on && m != nil {
		go m.StopUnder("")
	}
	s.refreshNav()
}

// navMenu is what can be done about the file's server.
func (s *Shell) navMenu(m *ui.Menu, v *wsView, fp *filePreviewState, e *fileEdit) {
	t := e.lang
	if t.Server == nil {
		return
	}
	if t.Bin == "" {
		m.Item(fmt.Sprintf(tx("没有装 %s，现在按名字查找"), t.Name)).Disabled(true)
		m.Item(t.Server.Install()).Disabled(true)
		if m.Item(tx("复制安装命令")).Chosen() {
			s.copyText(t.Server.Install())
			e.setStatus(tx("已复制安装命令"))
		}
		if m.Item(tx("装好了，重新检测")).Chosen() {
			s.refreshNav()
		}
		return
	}
	if !t.ready() {
		if m.Item(fmt.Sprintf(tx("信任这个项目并启动 %s…"), t.Name)).Chosen() {
			s.codeNav.ask = &navAsk{root: e.root, name: t.Name}
		}
		return
	}
	if st, why := s.languageServers().State(t.Target); why != "" && (st == lsp.Stopped || st == lsp.Off) {
		m.Item(fmt.Sprintf(tx("上次意外退出：%s"), editorx.Clip(why, 60))).Disabled(true)
	}
	if m.Item(fmt.Sprintf(tx("重新启动 %s"), t.Name)).Chosen() {
		s.languageServers().Restart(t.Target)
		e.outlineAt, e.outlineByServer = 0, false
		s.warmNav(fp, e)
	}
	if m.Item(fmt.Sprintf(tx("在这个项目停用 %s"), t.Name)).Chosen() {
		s.setCodeTrust(v, e.root, app.CodeTrustDenied, nil)
	}
}

// warmNav starts the file's server without a question to ask.
func (s *Shell) warmNav(fp *filePreviewState, e *fileEdit) {
	q, m := lsp.Query{Target: e.lang.Target, Docs: s.navDocs(fp.path, e), File: fp.path}, s.languageServers()
	s.aside(func() {
		ctx, cancel := context.WithTimeout(context.Background(), outlineTime)
		defer cancel()
		_, _ = m.Symbols(ctx, q)
	}, func() {})
}

// navLabel is the file's server in the bottom bar, "" when none is known for
// such files.
func (s *Shell) navLabel(e *fileEdit) string {
	t := e.lang
	switch {
	case t.Server == nil:
		return ""
	case !t.ready():
		return tx("按名字查找")
	}
	switch st, _ := s.languageServers().State(t.Target); st {
	case lsp.Starting:
		return fmt.Sprintf(tx("%s 正在启动"), t.Name)
	case lsp.Indexing:
		return fmt.Sprintf(tx("%s 正在读取项目"), t.Name)
	case lsp.Stopped:
		return fmt.Sprintf(tx("%s 已停止"), t.Name)
	}
	return t.Name
}

func (s *Shell) navStatus(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState, e *fileEdit) {
	label := s.navLabel(e)
	if label == "" {
		return
	}
	b := ui.Row(c).Key("status-nav").AlignSelf(ui.Stretch).AlignItems(ui.Center).Padding(0, 4).Radius(radS).Cursor(ui.CursorPointer).Focusable().MinWidth(0).Tooltip(tx("怎么查定义和引用"))
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(11.5).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").MinWidth(0)
	})
	b.PopoverMenuButton(func(m *ui.Menu) { s.navMenu(m, v, fp, e) })
}

// navHover shows what the name at the request's place is, when the server
// knows.
func (s *Shell) navHover(fp *filePreviewState, e *fileEdit, r editor.HoverRequest) {
	if e.hoverCancel != nil {
		e.hoverCancel()
		e.hoverCancel = nil
	}
	if !e.lang.ready() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hoverTime)
	e.hoverCancel = cancel
	q, m := lsp.Query{Target: e.lang.Target, Docs: s.navDocs(fp.path, e), File: fp.path, Offset: r.Offset}, s.languageServers()
	var h lsp.Hover
	var err error
	s.aside(func() { h, err = m.Hover(ctx, q) }, func() {
		stale := ctx.Err() != nil
		cancel()
		// Not over what was typed since, nor after the pointer has left.
		if stale || err != nil || h.Markdown == "" || e.closed || e.buf.Version() != r.Version || !e.overText && e.st.Cursor() != r.Offset {
			return
		}
		e.st.ShowHover(h.Start, h.End, "", func(c *ui.Context) {
			pal := s.palFor(c)
			if e.hoverMD == nil {
				e.hoverMD = s.markdownOptions(pal, e.root, filepath.Dir(fp.path))
			}
			e.hoverMD.Theme = &markdown.Theme{Link: pal.link, CodeBlockBorder: pal.edge}
			ui.Scroll(c).Key("hover-text").MaxHeight(280).MaxWidth(520).Children(func() {
				ui.Column(c).Children(func() { markdown.View(c, h.Markdown, e.hoverMD) })
			})
		})
	})
}

// readOutline reads the file's outline again after each change, one reading
// at a time. The server's takes the place of our own once it has one.
func (s *Shell) readOutline(fp *filePreviewState, e *fileEdit) {
	at := e.buf.Version() + 1
	if e.outlineAt != at && !e.outlineBusy && !(e.outlineByServer && e.outlineAsking) {
		if e.outlineByServer && e.lang.ready() {
			s.askOutline(fp, e, at)
			return
		}
		e.outlineBusy = true
		text := e.buf.String()
		var syms []editorx.Symbol
		s.aside(func() { syms = editorx.Outline(fp.path, text) }, func() {
			e.outlineBusy = false
			if e.outlineByServer {
				return
			}
			e.outlineAt, e.outlineSyms = at, syms
			if e.lang.ready() && !e.outlineAsking {
				s.askOutline(fp, e, at)
			}
		})
	}
}

func (s *Shell) askOutline(fp *filePreviewState, e *fileEdit, at uint64) {
	e.outlineAsking = true
	q, m := lsp.Query{Target: e.lang.Target, Docs: s.navDocs(fp.path, e), File: fp.path}, s.languageServers()
	var syms []editorx.Symbol
	var err error
	s.aside(func() {
		ctx, cancel := context.WithTimeout(context.Background(), outlineTime)
		defer cancel()
		syms, err = m.Symbols(ctx, q)
	}, func() {
		e.outlineAsking = false
		if e.closed {
			return
		}
		if err != nil {
			if e.outlineByServer {
				e.outlineByServer, e.outlineAt = false, 0
			}
			return
		}
		if len(syms) > 0 || e.outlineByServer {
			// Of a text typed on since, it is read again on the next frame.
			e.outlineByServer, e.outlineAt, e.outlineSyms = true, at, syms
		}
	})
}
