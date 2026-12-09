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
//   - a list read for another task or runtime shows: it is kept with what
//     it was read for and dropped when that changes.

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// slashTyped reports whether text is a command being typed: a 「/」 at the
// start and no argument yet.
func slashTyped(text string) bool {
	return strings.HasPrefix(text, "/") && !strings.ContainsAny(text, " \n")
}

// slashMenu lists the commands matching what is typed after a 「/」 at the
// start of input; a click puts one in. commands is asked only while the
// menu shows, and reports whether the list is still being read.
func (s *Shell) slashMenu(c *ui.Context, pal *palette, input *string, commands func() ([]termsess.Command, bool)) {
	text := *input
	if !slashTyped(text) {
		return
	}
	list, loading := commands()
	want := strings.ToLower(text[1:])
	var shown []termsess.Command
	for _, cmd := range list {
		if strings.Contains(strings.ToLower(cmd.Name), want) {
			shown = append(shown, cmd)
		}
	}
	t := c.Theme()
	paperCard(c, pal).Key("slash-menu").Children(func() {
		ui.Column(c).MaxHeight(300).Children(func() {
			ui.Scroll(c).Children(func() {
				ui.Column(c).Padding(6).Children(func() {
					if len(shown) == 0 {
						msg := "没有匹配的命令"
						if loading {
							msg = "正在读取命令…"
						}
						ui.Text(c, msg).FontSize(12.5).TextColor(pal.subtle).Padding(6, 8)
					}
					for _, cmd := range shown {
						name := "/" + cmd.Name
						r := ui.Row(c).Key("cmd:"+cmd.Name).Padding(7, 10).Gap(10).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(name).Transition(fade)
						if r.Hovered() {
							r.Background(pal.hover)
						}
						r.Children(func() {
							ui.Text(c, name).FontSize(13).Font(pal.mono).FontWeight(600).SingleLine().Shrink(0)
							ui.Text(c, cmd.Description).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							switch {
							case cmd.Skill:
								tag(c, pal, "技能")
							case cmd.Custom:
								tag(c, pal, "自定义")
							case cmd.Terminal:
								tag(c, pal, "在终端里打开")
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
	})
}

// runtimeSlash is a task composer's 「/」 commands: read in the background
// for key (the runtime and the folder it runs in) each time the menu
// opens, since skills come and go with files and plugins (UI thread).
type runtimeSlash struct {
	key     string
	list    []termsess.Command
	loading bool
	// open is set while the menu shows: typing on in it reads nothing anew.
	open bool
}

// runtimeSlashMenu is the 「/」 menu of a task's composer (tk nil: a task
// not started yet, on the runtime picked for it). A terminal session not
// started yet and a dsh task have none.
func (s *Shell) runtimeSlashMenu(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string) {
	if s.slashes == nil {
		s.slashes = map[*string]*runtimeSlash{}
	}
	st := s.slashes[input]
	if st == nil {
		st = &runtimeSlash{}
		s.slashes[input] = st
	}
	if !slashTyped(*input) || s.App == nil {
		st.open = false
		return
	}
	kind, dir := "", v.ws.Dir
	if tk != nil {
		kind, dir = tk.meta.RuntimeKind(), taskDir(v, tk)
	} else {
		kind = s.settings.RuntimeFor("")
		if v.draftRuntime != "" {
			kind = v.draftRuntime
		}
	}
	if kind == "dsh" || strings.HasPrefix(kind, draftTerminal) {
		st.open = false
		return
	}
	key := kind + "\x00" + dir
	if st.key != key {
		st.key, st.list, st.open = key, nil, false
	}
	if !st.open {
		st.open, st.loading = true, true
		wsID := v.ws.ID
		go func() {
			list := s.App.RuntimeCommands(wsID, kind, dir)
			s.post(func() {
				if st.key == key {
					st.list, st.loading = list, false
				}
			})
		}()
	}
	s.slashMenu(c, pal, input, func() ([]termsess.Command, bool) { return st.list, st.loading })
}
