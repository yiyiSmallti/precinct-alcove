package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/development"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

const (
	extensionTools = "plugin-tools"
	extensionPage  = "plugin-panel:"
)

type extensionState struct {
	developer bool
	git       string
	watch     *devWatch
	log       []string
	status    map[string]string
	observed  extensionObservations
	choices   map[string]string
	temporary map[string]string
	fonts     map[string]*extensionFontState
	applying  bool                // an appearance choice is being saved
	listed    bool                // this device's workspaces have been read
	removing  map[string]bool     // workspaces whose removal is under way
	webBases  sync.Map            // addresses of plugins' editor pages (string → true)
	pages     map[string]*webPage // plugins' own pages that were opened, by page id

	// saveHookCall stands in for the hosts' save hook in tests.
	saveHookCall func(context.Context, mesh.PluginSaveHookRequest) (mesh.PluginSaveHookResponse, error)
}

type devWatch struct {
	dir             string
	cancel          context.CancelFunc
	active, pending *development.Snapshot
	problem         string
}

func (s *Shell) localExtensions() bool { return !s.isRemote() || s.showsHost() }

func (s *Shell) extensions() []host.Installed {
	if !s.localExtensions() {
		return nil
	}
	var out []host.Installed
	for _, r := range s.plugins {
		if !r.Incomplete && r.Contributes != nil && (r.SignedBy >= 0 || s.unsignedBuild()) {
			out = append(out, r)
		}
	}
	if w := s.ext.watch; s.ext.developer && w != nil && w.active != nil {
		p := w.active
		if _, installed := s.installed(p.Name); !installed {
			out = append(out, host.Installed{Name: p.Name, Version: p.Version, Contributes: p.Contributions, SHA256: p.Revision, SignedBy: -1})
		}
	}
	return out
}

// extensionsFor are the plugins that take part in workspaces of owner: what
// the install dialog said they are enabled for.
func (s *Shell) extensionsFor(owner string) []host.Installed {
	return slices.DeleteFunc(s.extensions(), func(r host.Installed) bool { return !r.ShownFor(owner) })
}

// extensionsHere are those of the workspace in front; before one is, the
// personal ones. What a user chose to look like (themes, fonts, language)
// is the window's and asks extensions instead.
func (s *Shell) extensionsHere() []host.Installed {
	return s.extensionsFor(s.ownerHere())
}

// ownerHere is the owner of the workspace in front, the user before one is.
func (s *Shell) ownerHere() string {
	if w := s.find(s.curWS); w != nil {
		return w.OwnerName()
	}
	return workspace.Personal
}

func (s *Shell) unsignedBuild() bool {
	return s.App != nil && s.App.Plugins != nil && s.App.Plugins.AllowUnsigned
}

func (s *Shell) extensionLog(line string) {
	s.ext.log = append(s.ext.log, time.Now().Format("15:04:05")+"  "+line)
	if len(s.ext.log) > 60 {
		s.ext.log = s.ext.log[1:]
	}
}

func panelPage(name, id string) string { return extensionPage + name + "#" + id }

func (s *Shell) extensionNav() []navItem {
	var out []navItem
	here := s.extensionsHere()
	for _, r := range here {
		for _, p := range r.Contributes.Pages {
			out = append(out, navItem{page: webPageID(r.Name, p.ID), title: p.Title, icon: pageIcon(p)})
		}
	}
	pages := len(out)
	for _, r := range here {
		for _, p := range r.Contributes.Panels {
			if len(out)-pages >= 4 {
				return out
			}
			out = append(out, navItem{page: panelPage(r.Name, p.ID), title: p.Title + " · " + r.Name, icon: icPanel})
		}
	}
	return out
}

func (s *Shell) addExtensionCommands(out []command) []command {
	if s.choice("language") != "" {
		for i, cmd := range out {
			key := cmd.key
			switch key {
			case "new", "new-scratch":
				key = "newTask"
			case "settings-plugins":
				key = "plugins"
			}
			out[i].title = s.extensionText(key, cmd.title)
		}
	}
	for _, r := range s.extensionsHere() {
		for _, cmd := range r.Contributes.Commands {
			if !s.extensionAvailable(cmd) {
				continue
			}
			hint := ""
			for _, b := range r.Contributes.Keybindings {
				if b.Command == cmd.ID {
					hint = strings.Replace(b.Key, "Mod+", keyHint("", false), 1)
					break
				}
			}
			out = append(out, command{key: "ext:" + r.Name + "#" + cmd.ID, title: cmd.Title, icon: icPuzzle, sub: r.Name, hint: hint, run: func() { s.runExtension(r, cmd.ID, "") }})
		}
		for _, p := range r.Contributes.Pages {
			page := webPageID(r.Name, p.ID)
			out = append(out, command{key: page, title: p.Title, icon: pageIcon(p), sub: fmt.Sprintf(tx("插件网页 · %s"), s.packageTitle(r.Name)), run: func() { s.page = page }})
		}
		for _, p := range r.Contributes.Panels {
			page := panelPage(r.Name, p.ID)
			out = append(out, command{key: page, title: p.Title, icon: icPanel, sub: fmt.Sprintf(tx("面板 · %s"), r.Name), run: func() { s.page = page }})
		}
	}
	return out
}

func (s *Shell) extensionAvailable(cmd pkg.Command) bool {
	return (cmd.When != "workspace" || s.curWS != "") && (cmd.Action != "task.new" || s.sidebarTarget() != nil)
}

func (s *Shell) extensionShortcut(c *ui.Context) {
	if s.palette.open || s.plan != nil {
		return
	}
	for _, r := range s.extensionsHere() {
		for _, b := range r.Contributes.Keybindings {
			if b.When == "workspace" && s.curWS == "" || len(b.Key) == 0 {
				continue
			}
			mods := ui.Cmd
			if strings.Contains(b.Key, "Shift+") {
				mods |= ui.Shift
			}
			if strings.Contains(b.Key, "Alt+") {
				mods |= ui.Alt
			}
			if c.Shortcut(mods, ui.KeyA+ui.Key(b.Key[len(b.Key)-1]-'A')) {
				s.runExtension(r, b.Command, "")
				return
			}
		}
	}
}

func (s *Shell) runExtension(r host.Installed, id, event string) {
	for _, cmd := range r.Contributes.Commands {
		if cmd.ID != id {
			continue
		}
		if !s.extensionAvailable(cmd) {
			s.notice = tx("请先选择工作区")
			return
		}
		s.extensionLog(r.Name + " · " + event + " " + cmd.ID)
		switch cmd.Action {
		case "panel.open":
			s.page = panelPage(r.Name, cmd.Target)
		case "page.open":
			s.page = webPageID(r.Name, cmd.Target)
		case "tasks.open":
			s.page = PageTasks
		case "plugins.open":
			s.openPlugins()
		case "settings.open":
			s.page = PageSettings
		case "task.new":
			s.newTaskHere()
		case "message":
			s.notice = r.Name + " · " + cmd.Text
		case "status.update":
			if s.ext.status == nil {
				s.ext.status = map[string]string{}
			}
			s.ext.status[r.Name+"#"+r.SHA256+"#"+cmd.Target] = cmd.Text
		case "ui.action":
			if r.SignedBy < 0 || r.Sidecar == "" {
				s.notice = tx("仅已签名插件可以调用后台进程")
				return
			}
			calls := s.calls()
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
				defer cancel()
				payload, _ := json.Marshal(map[string]string{"event": event})
				if err := calls.UIAction(ctx, r.Name, cmd.Target, cmd.ID, payload); err != nil {
					s.post(func() { s.notice = r.Name + " · " + describe(err); s.extensionLog(s.notice) })
				}
			}()
		}
		return
	}
}

// extensionEvent runs the hooks of event in the plugins enabled for one of
// owners, the owners of the workspaces it is about; none is the window's.
func (s *Shell) extensionEvent(event string, owners ...string) {
	for _, r := range s.extensions() {
		if len(owners) > 0 && !slices.ContainsFunc(owners, r.ShownFor) {
			continue
		}
		for _, h := range r.Contributes.Hooks {
			if h.Event == event && h.Command != "" {
				s.runExtension(r, h.Command, event)
			}
		}
	}
}

func (s *Shell) extensionPanel(c *ui.Context, pal *palette) {
	for _, r := range s.extensionsHere() {
		for _, p := range r.Contributes.Panels {
			if s.page != panelPage(r.Name, p.ID) {
				continue
			}
			pageHeader(c, pal, head{title: p.Title, parents: []crumb{{label: tx("插件"), open: s.openPlugins}}})
			columnPage(c, pal, colW, func() {
				ui.Text(c, fmt.Sprintf(tx("来自 %s"), r.Name)).FontSize(12).TextColor(c.Theme().TextMuted)
				for i, item := range p.Items {
					if item.Command == "" {
						ui.Text(c, item.Text).Selectable()
						continue
					}
					if button(c.Key(fmt.Sprint(i)), btnSecondary, item.Text).Clicked() {
						s.runExtension(r, item.Command, "")
					}
				}
			})
			return
		}
	}
	s.openPlugins()
}

func (s *Shell) extensionWindow(c *ui.Context, pal *palette) {
	active := s.extensionsHere()
	s.observeExtensions(pal.mono)
	warning := s.ext.developer || s.unsignedBuild()
	show := warning
	for _, r := range active {
		show = show || len(r.Contributes.Status) > 0
	}
	if !show {
		s.window(c, pal, ui.Row(c).Fill())
		return
	}
	ui.Column(c).Fill().Children(func() {
		s.window(c, pal, ui.Row(c).Grow(1).MinHeight(0))
		ui.Row(c).Padding(4, 12).Gap(8).AlignItems(ui.Center).Shrink(0).Background(pal.content).Children(func() {
			if warning {
				title := tx("开发者模式 · 允许未签名插件")
				if w := s.ext.watch; w != nil && w.active == nil {
					title = tx("开发者模式 · 插件已暂停，请检查或重新同意")
				}
				ui.Icon(c, icAlert).Size(14, 14).TextColor(pal.waiting)
				ui.Text(c, title).FontSize(12).TextColor(pal.waiting).Shrink(0)
				if s.localExtensions() && smallButton(c, btnSecondary, tx("开发工具")).Clicked() {
					s.page = extensionTools
				}
			}
			ui.Spacer(c)
			ui.Row(c).Gap(8).MinWidth(0).Clip().AlignItems(ui.Center).Children(func() {
				for _, r := range active {
					for _, item := range r.Contributes.Status {
						label := item.Text
						if text := s.ext.status[r.Name+"#"+r.SHA256+"#"+item.ID]; text != "" {
							label = text
						}
						tip := r.Name + " · " + item.Tooltip
						if item.Command == "" {
							ui.Text(c, label).FontSize(12).Tooltip(tip).SingleLine().Ellipsis("…")
							continue
						}
						if smallButton(c.Key(r.Name+"#"+item.ID), btnGhost, label).Tooltip(tip).Clicked() {
							s.runExtension(r, item.Command, "")
						}
					}
				}
			})
		})
	})
}

func (s *Shell) stopDevelopment() {
	if w := s.ext.watch; w != nil {
		s.clearDevStatus(w.active)
		w.cancel()
		s.ext.watch = nil
	}
	s.ext.temporary = nil
}

func (s *Shell) watchDevelopment(dir string) {
	if !s.localExtensions() || !s.ext.developer || !filepath.IsAbs(dir) || s.App == nil || s.App.Plugins == nil {
		return
	}
	s.stopDevelopment()
	ctx, cancel := context.WithCancel(context.Background())
	w := &devWatch{dir: dir, cancel: cancel}
	s.ext.watch = w
	env := pkg.Env{AlcoveVersion: s.App.Plugins.AlcoveVersion, GOOS: s.App.Plugins.GOOS}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var last string
		for !s.quitting.Load() && ctx.Err() == nil {
			snap, err := development.ReadDev(dir, env)
			key := ""
			if err != nil {
				key = err.Error()
			} else {
				key = snap.Revision
			}
			if key != last {
				last = key
				s.post(func() {
					if s.ext.watch == w && s.ext.developer {
						s.acceptSnapshot(w, snap, err)
					}
				})
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Shell) acceptSnapshot(w *devWatch, p *development.Snapshot, err error) {
	old := w.active
	s.clearDevStatus(old)
	w.active, w.pending, w.problem = nil, nil, ""
	if err != nil {
		w.problem = describe(err)
		s.extensionLog("暂停加载 · " + w.problem)
		return
	}
	if _, exists := s.installed(p.Name); exists {
		w.problem = tx("与已安装插件同名，请更换开发包名")
		s.extensionLog(w.problem)
		return
	}
	if old == nil || old.Name != p.Name || old.Contributions.ReviewKey() != p.Contributions.ReviewKey() {
		w.pending = p
		s.extensionLog(p.Name + " · 等待确认开发目录及命令权限")
		return
	}
	w.active = p
	s.extensionLog(p.Name + " · 已热重载 " + p.Revision[:10])
}

func (s *Shell) clearDevStatus(p *development.Snapshot) {
	if p != nil {
		for _, item := range p.Contributions.Status {
			delete(s.ext.status, p.Name+"#"+p.Revision+"#"+item.ID)
		}
	}
}
