package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Workspace task requests (task.start): a plugin asks to run a task in one
// of the user's own workspaces. The window asks, in the conversation of
// whoever asks and in 等你处理, with a button per workspace; the plugin
// learns only the answer. The assistant plugin is the brain of every bot
// here, so a task one of them hands out is that bot's request, asked in its
// conversation under its name, not Index's.

// taskAsk is one request waiting for the user.
type taskAsk struct {
	plugin string
	req    sidecar.TaskRequest
	// bot and botName are the contact bot that asks, "" for the plugin.
	bot, botName string
	answer       chan string // the workspace picked, "" declined
	at           time.Time   // when it came, the time its row shows
}

// maxAskWorkspaces is how many workspaces a request offers, the current
// project first.
const maxAskWorkspaces = 4

// ConfirmTask is app.Config.ConfirmTask: it shows the request until the
// user answers or ctx ends.
func (s *Shell) ConfirmTask(ctx context.Context, plugin string, req sidecar.TaskRequest) (string, bool) {
	ask := &taskAsk{plugin: plugin, req: req, answer: make(chan string, 1), at: time.Now()}
	ask.bot, ask.botName = s.askingBot(plugin, req)
	s.post(func() {
		s.taskAsks = append(s.taskAsks, ask)
		s.noteAsk(ask)
	})
	select {
	case ws := <-ask.answer:
		return ws, ws != ""
	case <-ctx.Done():
		s.post(func() { s.dropAsk(ask) })
		return "", false
	}
}

// askingBot is the contact bot of this device a request comes from, with
// its name: the bot task.start names, when the assistant plugin hands out a
// task of its own (as the app grants it, startIn). Index's own requests, and
// any other plugin's, are the plugin's.
func (s *Shell) askingBot(plugin string, req sidecar.TaskRequest) (string, string) {
	if s.App == nil || plugin != dailySource || req.Origin != "daily" || strings.HasPrefix(req.ID, "from.") || req.Bot == "" || req.Bot == bots.IndexID {
		return "", ""
	}
	b, err := s.App.Bots.Get(req.Bot)
	if err != nil || b.Home != s.App.Identity.ID {
		return "", ""
	}
	if b.Name == "" {
		return b.ID, b.ID
	}
	return b.ID, b.Name
}

// askContact is the contact of the bot that asks, when the window has it.
func (s *Shell) askContact(ask *taskAsk) (app.Contact, bool) {
	if ask.bot == "" || s.App == nil {
		return app.Contact{}, false
	}
	return s.contact(botPage(s.App.Identity.ID, ask.bot))
}

// askWho is who asks: the bot handing the task out, else the plugin.
func (s *Shell) askWho(ask *taskAsk) string {
	if ask.bot == "" {
		return s.pluginTitle(ask.plugin)
	}
	if ct, ok := s.askContact(ask); ok && ct.Name != "" {
		return ct.Name
	}
	return ask.botName
}

// askFace is the picture of who asks.
func (s *Shell) askFace(ask *taskAsk) func(c *ui.Context, size float32) {
	if ask.bot == "" {
		return s.pluginFace(ask.plugin)
	}
	ct, ok := s.askContact(ask)
	if !ok {
		ct = app.Contact{ID: ask.bot, Name: ask.botName, Home: s.App.Identity.ID}
	}
	return func(c *ui.Context, size float32) { s.botFace(c, ct, size) }
}

// askPage is the conversation a request is asked in.
func (s *Shell) askPage(ask *taskAsk) string {
	if ask.bot != "" {
		return botPage(s.App.Identity.ID, ask.bot)
	}
	return pageInbox + ask.plugin
}

// noteAsk tells the user of a request that just came, as a system
// notification unless they are looking at it: nothing starts until they
// choose a folder. A click opens the conversation its card is in.
func (s *Shell) noteAsk(ask *taskAsk) {
	group := ask.plugin
	if ask.bot != "" {
		group = s.askPage(ask) // OpenInbox opens a bot's page
	}
	shown := s.page == s.askPage(ask) || s.page == PageWaiting
	s.syncDockBadge(false)
	s.deliverPluginNotification(notifCategoryWaiting, group, s.askWho(ask), tx("等你选文件夹，选好才开始"), plainText(ask.req.Title, 200), shown)
}

func (s *Shell) dropAsk(ask *taskAsk) {
	for i, a := range s.taskAsks {
		if a == ask {
			s.taskAsks = append(s.taskAsks[:i], s.taskAsks[i+1:]...)
			return
		}
	}
}

// answerAsk records the user's answer. An agreed task is listed in its
// workspace right away, under the plugin's name and the request's title.
func (s *Shell) answerAsk(ask *taskAsk, ws string) {
	s.dropAsk(ask)
	// A task handed to another device runs and is listed there (ADR 0019).
	remote := ask.req.Device != "" && ask.req.Device != s.App.Identity.ID
	if ws != "" && !remote {
		if v := s.view(ws); v != nil {
			sid := app.TaskSessionID(ask.plugin, ask.req.ID)
			if v.tasks[sid] == nil {
				kind := s.settings.RuntimeFor(ask.req.Origin)
				if ask.req.Executor != "" {
					kind = alrt.NormalizeKind(ask.req.Executor)
				}
				s.addTask(v, tasks.Task{ID: sid, Title: ask.req.Title, Source: ask.plugin, Runtime: kind})
			}
		}
	}
	ask.answer <- ws
}

// askWorkspaces are the user's own workspaces a request offers, and the
// one it names, "" when it names none. The named one comes first; the
// current project, the one last shown, comes next and is only an order:
// it says nothing of where the request means to run.
func (s *Shell) askWorkspaces(req sidecar.TaskRequest) ([]workspace.Workspace, string) {
	offered := func(w workspace.Workspace) bool {
		return w.OwnerName() == workspace.Personal && w.ID != s.scratchID && !w.Missing()
	}
	var mine []workspace.Workspace
	for _, w := range s.workspaces {
		if offered(w) {
			mine = append(mine, w)
		}
	}
	named := namedWorkspace(req.Title+"\n"+req.Detail, mine)
	var out []workspace.Workspace
	add := func(w *workspace.Workspace) {
		if w == nil || len(out) >= maxAskWorkspaces || !offered(*w) {
			return
		}
		for _, o := range out {
			if o.ID == w.ID {
				return
			}
		}
		out = append(out, *w)
	}
	add(s.find(named))
	add(s.find(s.curProj))
	for i := range s.workspaces {
		add(&s.workspaces[i])
	}
	return out, named
}

// namedWorkspace is the workspace text names, "" when it names none or more
// than one: its folder written out (the deepest one, for a path inside
// several), else its name in 「」, as people and bots write it.
func namedWorkspace(text string, list []workspace.Workspace) string {
	best, depth, tie := "", 0, false
	for _, w := range list {
		dir := filepath.Clean(w.Dir)
		if w.Dir == "" || dir == "/" || !mentionsDir(text, dir) {
			continue
		}
		switch n := len(dir); {
		case n > depth:
			best, depth, tie = w.ID, n, false
		case n == depth && best != w.ID:
			tie = true
		}
	}
	if best != "" {
		if tie {
			return ""
		}
		return best
	}
	for _, w := range list {
		if w.Name == "" || !strings.Contains(text, "「"+w.Name+"」") {
			continue
		}
		if best != "" && best != w.ID {
			return ""
		}
		best = w.ID
	}
	return best
}

// mentionsDir reports whether text writes dir out as a path of its own, or
// a path inside it: /a/b names /a/b and /a/b/c, never /a/bc.
func mentionsDir(text, dir string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], dir)
		if j < 0 {
			return false
		}
		at, end := i+j, i+j+len(dir)
		if (at == 0 || !pathByte(text[at-1])) && (end == len(text) || text[end] == '/' || !pathByte(text[end])) {
			return true
		}
		i = at + 1
	}
}

// pathByte is a byte that continues a path's name.
func pathByte(b byte) bool {
	return b == '-' || b == '_' || b == '.' || b == '/' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// askCard is one request, drawn as a task's approval: what the plugin or
// bot wants done, and a button per workspace to run it in. Only the
// workspace the request names is the main button: an unnamed one leaves the
// pick to the user, so a click without reading never sends it elsewhere.
// titled is false where the page around it names the request and who asks
// already (待处理's pane).
func (s *Shell) askCard(c *ui.Context, pal *palette, ask *taskAsk, key any, titled bool) {
	t := c.Theme()
	name := s.askWho(ask)
	waitCard(c, pal, key).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if titled {
				s.askFace(ask)(c, 26)
			}
			ui.Text(c, tx("需要你确认")).FontSize(13.5).Bold()
			ui.Text(c, name+tx(" 想在工作区里运行任务")).FontSize(13).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0)
		})
		if titled {
			ui.Text(c, ask.req.Title).FontSize(14).FontWeight(600).Selectable()
		}
		if ask.req.Detail != "" {
			ui.Text(c, ask.req.Detail).FontSize(13).TextColor(t.TextMuted).Selectable().MaxLines(6).Ellipsis("…")
		}
		list, named := s.askWorkspaces(ask.req)
		note := tx("会在你选的工作区里新建一个任务，用那个工作区的模型和权限运行；越界的操作照常问你，结果交回") + name + "。"
		switch {
		case len(list) == 0:
			note = tx("你还没有自己的文件夹。先在侧栏添加一个，再回来选择；也可以拒绝。")
		case named == "":
			note += tx("请求里没写在哪个工作区，看清要改的是哪个再选。")
		}
		ui.Text(c, note).FontSize(12).TextColor(pal.subtle)
		ui.Row(c).Gap(8).Wrap().Padding(4, 0, 0).AlignItems(ui.Center).Children(func() {
			for _, w := range list {
				label := fmt.Sprintf(tx("在「%s」里运行"), s.wsName(w))
				level := btnSecondary
				if w.ID == named {
					level = btnPrimary
				}
				if button(c, level, label).Key(w.ID).Clicked() {
					s.answerAsk(ask, w.ID)
				}
			}
			if button(c, btnSecondary, tx("拒绝")).Key("decline").Clicked() {
				s.answerAsk(ask, "")
			}
		})
	})
}

// asksOf lists the requests one plugin asks itself, not those of its bots.
func (s *Shell) asksOf(plugin string) []*taskAsk {
	var out []*taskAsk
	for _, a := range s.taskAsks {
		if a.plugin == plugin && a.bot == "" {
			out = append(out, a)
		}
	}
	return out
}

// asksOfBot lists the requests of one contact bot of this device.
func (s *Shell) asksOfBot(ct app.Contact) []*taskAsk {
	var out []*taskAsk
	if s.App == nil || ct.Home != s.App.Identity.ID {
		return nil
	}
	for _, a := range s.taskAsks {
		if a.bot != "" && a.bot == ct.ID {
			out = append(out, a)
		}
	}
	return out
}
