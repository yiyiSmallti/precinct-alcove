package shell

// The 「/」 menu over a composer: a terminal session's (the program's
// commands and the user's own, ADR 0014 第 2 期) and a task's on a managed
// runtime (Index's own commands and the skills a `/name` loads).
//
// Ways the task's menu can go wrong, and what guards against each:
//   - it lists a command the runtime does not take, so picking it sends
//     text the model reads as a message: App.RuntimeCommands lists Index's
//     own commands only for Index, skills only from the folders the
//     runtime's launch points it at, and nothing for dsh, whose commands
//     are its own;
//   - it lists a skill under a name the runtime does not load it by (the
//     folder names it, not its front matter) or misses one added since:
//     the list follows the runtimes' rule and is read anew each time the
//     menu opens;
//   - it lists the skills of a folder the task does not run in (its
//     session layer's mount holds skills not merged back yet; a window
//     mirroring another device has neither the folder nor that device's
//     plugins): the device the task is on lists them, for the folder it
//     launches the runtime in;
//   - a list read for another task or runtime shows: it is kept with what
//     it was read for and dropped when that changes.
//
// And the keyboard's part (both menus):
//   - Enter puts a command in when the user meant to send what they typed:
//     Enter takes the highlighted command only when the arrows chose it or
//     what is typed is no command whole; "/compact" typed out sends;
//   - the arrows or Tab act on a list the user no longer sees (another
//     runtime's, a menu Escape closed, one gone with the text): the keys
//     go by the list last drawn for this composer, filtered by the text as
//     it is when the key comes, and a composer with no menu drawn has none.

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// slashTyped reports whether text is a command being typed: a 「/」 at the
// start and no argument yet.
func slashTyped(text string) bool {
	return strings.HasPrefix(text, "/") && !strings.ContainsAny(text, " \n")
}

// slashPick is the keyboard's place in a composer's 「/」 menu.
type slashPick struct {
	all []termsess.Command // the menu's commands, as last drawn
	// query is the text sel was chosen for; another resets it.
	query string
	sel   int
	moved bool // the arrows chose sel
	// reveal scrolls sel into view in the next frame (only then: every
	// frame would keep the user from scrolling).
	reveal bool
	// dismissed is the text Escape closed the menu on.
	dismissed string
}

// slashPicks are the composers' menus as last drawn, by composer (UI
// thread: frames and OnTextKey both run there).
var slashPicks = map[*string]*slashPick{}

// dropSlash forgets input's menu: none is drawn over it now.
func dropSlash(input *string) { delete(slashPicks, input) }

// slashMatches are the commands of all whose name has what is typed after
// the 「/」 of text, in order.
func slashMatches(all []termsess.Command, text string) []termsess.Command {
	want := strings.ToLower(strings.TrimPrefix(text, "/"))
	var out []termsess.Command
	for _, cmd := range all {
		if strings.Contains(strings.ToLower(cmd.Name), want) {
			out = append(out, cmd)
		}
	}
	return out
}

// slashKey is a composer's key while its 「/」 menu shows: the arrows move
// the highlight, Tab puts the highlighted command in, Enter too unless
// what is typed is a command whole and the arrows were not used, Escape
// closes the menu until the text changes. It reports whether it took k.
func slashKey(input *string, k ui.TextKey) bool {
	p := slashPicks[input]
	if p == nil || k.Mods != 0 {
		return false
	}
	text := k.Text()
	if !slashTyped(text) || p.dismissed == text {
		return false
	}
	shown := slashMatches(p.all, text)
	if len(shown) == 0 {
		return false
	}
	if p.query != text {
		p.query, p.sel, p.moved = text, 0, false
	}
	p.sel = min(p.sel, len(shown)-1)
	switch k.Key {
	case ui.KeyDown:
		p.sel, p.moved, p.reveal = (p.sel+1)%len(shown), true, true
	case ui.KeyUp:
		p.sel, p.moved, p.reveal = (p.sel-1+len(shown))%len(shown), true, true
	case ui.KeyEscape:
		p.dismissed = text
	case ui.KeyEnter, ui.KeyTab:
		whole := slices.ContainsFunc(shown, func(c termsess.Command) bool { return "/"+c.Name == text })
		if k.Key == ui.KeyEnter && whole && !p.moved {
			return false
		}
		k.SetText("/" + shown[p.sel].Name + " ")
		// The editor made anew puts the caret after the command.
		refocusInput = input
	default:
		return false
	}
	return true
}

// slashMenu lists the commands matching what is typed after a 「/」 at the
// start of input; a click, or the keyboard (slashKey), puts one in.
// commands is asked only while the menu shows; its note is shown when
// nothing matches (the list still being read, or why it could not be).
func (s *Shell) slashMenu(c *ui.Context, pal *palette, input *string, commands func() (list []termsess.Command, note string)) {
	text := *input
	p := slashPicks[input]
	if !slashTyped(text) || p != nil && p.dismissed == text {
		if p != nil && p.dismissed != text {
			dropSlash(input)
		}
		return
	}
	if p == nil {
		p = &slashPick{}
		slashPicks[input] = p
	}
	p.dismissed = ""
	list, note := commands()
	p.all = list
	shown := slashMatches(list, text)
	if p.query != text {
		p.query, p.sel, p.moved = text, 0, false
	}
	if p.sel >= len(shown) {
		p.sel = 0
	}
	t := c.Theme()
	cardBox(c, pal, cardPlain).Key("slash-menu").Children(func() {
		ui.Column(c).MaxHeight(300).Children(func() {
			ui.Scroll(c).Children(func() {
				ui.Column(c).Padding(4).Children(func() {
					if len(shown) == 0 {
						msg := tx("没有匹配的命令")
						if note != "" {
							msg = note
						}
						ui.Text(c, msg).FontSize(12.5).TextColor(pal.subtle).Padding(4, 8)
					}
					for i, cmd := range shown {
						name := "/" + cmd.Name
						r := ui.Row(c).Key("cmd:"+cmd.Name).Padding(8, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(name).Transition(fade)
						if i == p.sel {
							r.Background(pal.hover)
							if p.reveal {
								r.ScrollIntoView()
								p.reveal = false
							}
						} else if r.Hovered() {
							r.Background(pal.hover)
						}
						r.Children(func() {
							ui.Text(c, name).FontSize(13).Font(pal.mono).FontWeight(600).SingleLine().Shrink(0)
							ui.Text(c, skillAbout(cmd.Name, cmd.Description)).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							switch {
							case cmd.Skill:
								tag(c, pal, tx("技能"))
							case cmd.Custom:
								tag(c, pal, tx("自定义"))
							case cmd.Terminal:
								tag(c, pal, tx("在终端里打开"))
							}
						})
						if r.Clicked() {
							*input = name + " "
							refocusInput = input
						}
					}
				})
			})
		})
		if len(shown) > 0 {
			ui.Text(c, tx("↑↓ 选择 · Tab 或 ↵ 填入 · Esc 关闭")).FontSize(11).TextColor(pal.subtle).Padding(4, 16, 8).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline)
		}
	})
}

// runtimeSlash is a task composer's 「/」 commands: read in the background
// for key (the device, the task, its runtime) each time the menu opens,
// since skills come and go with files and plugins (UI thread).
type runtimeSlash struct {
	key     string
	list    []termsess.Command
	loading bool
	err     string // why the list could not be read
	// open is set while the menu shows: typing on in it reads nothing anew.
	open bool
}

// runtimeSlashMenu is the 「/」 menu of a task's composer (tk nil: a task
// not started yet, on the runtime picked for it). A terminal session not
// started yet and a dsh task have none. The device the task is on lists
// them (App.RuntimeCommands): it alone knows the folder the task runs in
// (a worktree, a session layer) and the skills there; a window mirroring
// another device asks that one.
func (s *Shell) runtimeSlashMenu(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string) {
	st := s.slashFor(input)
	none := func() {
		st.open = false
		dropSlash(input)
	}
	if !slashTyped(*input) {
		none()
		return
	}
	kind, sid := "", ""
	if tk != nil {
		kind, sid = tk.meta.RuntimeKind(), tk.meta.ID
	} else {
		kind = s.settings.ProjectRuntime(v.ws.ID)
		if v.draftRuntime != "" {
			kind = v.draftRuntime
		}
	}
	if kind == "dsh" || strings.HasPrefix(kind, draftTerminal) {
		none()
		return
	}
	var rc *mesh.RemoteClient
	if s.isRemote() {
		// A read-only controller sends nothing, so has no commands to put
		// in.
		if rc = s.remote.activeClient; rc == nil || s.remote.activeRole == mesh.RoleReadOnly {
			none()
			return
		}
	} else if s.App == nil {
		none()
		return
	}
	wsID := v.ws.ID
	s.readSlash(c, pal, input, st, strings.Join([]string{s.remote.activeID, wsID, sid, kind}, "\x00"), func() ([]termsess.Command, string) {
		if rc != nil {
			return remoteCommands(rc, wsID, sid, kind)
		}
		return s.App.RuntimeCommands(wsID, sid, kind), ""
	}, func(list []termsess.Command) []termsess.Command { return s.chatCommands(v, tk, list) })
}

// readSlash draws input's 「/」 menu from st, reading its commands anew in
// the background (read) each time the menu opens for key; shape, on the UI
// thread, makes the list the menu shows of what was read.
func (s *Shell) readSlash(c *ui.Context, pal *palette, input *string, st *runtimeSlash, key string, read func() ([]termsess.Command, string), shape func([]termsess.Command) []termsess.Command) {
	if st.key != key {
		st.key, st.list, st.err, st.open = key, nil, "", false
	}
	if !st.open {
		st.open, st.loading = true, true
		go func() {
			list, why := read()
			s.post(func() {
				if st.key == key {
					if shape != nil {
						list = shape(list)
					}
					st.list, st.loading, st.err = list, false, why
				}
			})
		}()
	}
	s.slashMenu(c, pal, input, func() ([]termsess.Command, string) {
		if st.loading {
			return st.list, tx("正在读取命令…")
		}
		return st.list, st.err
	})
}

// slashFor is input's 「/」 menu state, made on first use.
func (s *Shell) slashFor(input *string) *runtimeSlash {
	if s.slashes == nil {
		s.slashes = map[*string]*runtimeSlash{}
	}
	st := s.slashes[input]
	if st == nil {
		st = &runtimeSlash{}
		s.slashes[input] = st
	}
	return st
}

// botSlashMenu is the 「/」 menu of a bot's box: /issue while cloister runs,
// and the skills a `/name` loads into its brain's turn (App.BotCommands). Only the device the brain runs
// on can tell them, so a bot whose home is another device, and a window
// mirroring another device, have none.
func (s *Shell) botSlashMenu(c *ui.Context, pal *palette, ct app.Contact, input *string) {
	st := s.slashFor(input)
	if !slashTyped(*input) || s.App == nil || s.isRemote() || ct.Home != s.App.Identity.ID || ct.Status == "disabled" {
		st.open = false
		dropSlash(input)
		return
	}
	s.readSlash(c, pal, input, st, "bot\x00"+ct.Home+"\x00"+ct.ID, func() ([]termsess.Command, string) {
		return s.App.BotCommands(ct.Home, ct.ID), ""
	}, nil)
}

// remoteCommands asks the device rc is connected to for a task's 「/」
// commands; why says what went wrong when it could not tell.
func remoteCommands(rc *mesh.RemoteClient, wsID, sid, kind string) (list []termsess.Command, why string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp mesh.RuntimeCommandsResponse
	err := rc.Call(ctx, mesh.MethodRuntimeCommands, mesh.RuntimeCommandsRequest{WorkspaceID: wsID, SessionID: sid, RuntimeKind: kind}, &resp)
	switch {
	case notSupported(err):
		return nil, tx("这台设备上的 Alcove 较旧，列不出命令")
	case err != nil:
		return nil, tx("读不到命令：") + describe(err)
	}
	for _, c := range resp.Commands {
		list = append(list, termsess.Command{Name: c.Name, Description: c.Description, Skill: c.Skill})
	}
	return list, ""
}

// slashState is the composers' 「/」 menus kept on Shell.
type slashState struct {
	// slashes are the task composers' 「/」 commands, by composer.
	slashes map[*string]*runtimeSlash
}
