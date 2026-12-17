package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
)

// patrolSourceState is what the patrol's sources need beyond the saved
// setting: the commands as typed, and the channels each connection listed.
type patrolSourceState struct {
	commands string
	typed    bool // commands holds the dialog's own text
	places   map[string][]connectors.Place
}

// patrolSources lets the owner give this bot's patrol more to read: GitHub
// repositories, chat channels and read-only commands. All are off until
// picked here.
func (s *Shell) patrolSources(c *ui.Context, pal *palette, d *botDialog) {
	p := &d.page.Patrol
	st := &d.patrolSrc
	if !st.typed {
		st.commands, st.typed = strings.Join(p.Commands, "\n"), true
	}
	railGroup(c, pal, tx("巡视还能读"))
	botHint(c, tx("只读，读到的内容只当资料。不选就只看任务和对话。"))
	github := s.App.PatrolGitHubSources()
	if len(github) == 0 {
		botHint(c, tx("GitHub：还没有带仓库的 GitHub 来源，可在 Issue 的来源设置里添加。"))
	}
	ui.Row(c).Gap(8).Wrap().Children(func() {
		for _, src := range github {
			on := slices.Contains(p.GitHub, src.ID)
			if botToggle(c, pal, "gh-"+src.ID, "GitHub "+src.Target, on) {
				p.GitHub = toggled(p.GitHub, src.ID, !on)
			}
		}
	})
	for _, link := range s.App.PatrolChatLinks() {
		name := chatLinkName(link)
		places, listed := st.places[link.ID]
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(12)
			for _, ch := range p.Chats {
				if ch.Link == link.ID && !slices.ContainsFunc(places, func(v connectors.Place) bool { return v.ID == ch.Place }) {
					if botToggle(c, pal, "chat-"+link.ID+ch.Place, ch.Name, true) {
						p.Chats = slices.DeleteFunc(p.Chats, func(v app.PatrolChat) bool { return v == ch })
					}
				}
			}
			for _, v := range places {
				on := slices.ContainsFunc(p.Chats, func(ch app.PatrolChat) bool { return ch.Link == link.ID && ch.Place == v.ID })
				if botToggle(c, pal, "chat-"+link.ID+v.ID, v.Name, on) {
					if on {
						p.Chats = slices.DeleteFunc(p.Chats, func(ch app.PatrolChat) bool { return ch.Link == link.ID && ch.Place == v.ID })
					} else {
						p.Chats = append(p.Chats, app.PatrolChat{Link: link.ID, Place: v.ID, Name: v.Name})
					}
				}
			}
			if !listed && smallButton(c, btnSecondary, tx("列出频道")).Label(fmt.Sprintf(tx("列出 %s 的频道"), name)).Clicked() {
				id := link.ID
				s.botOperation(d, func() (func(), error) {
					got, err := s.App.PatrolPlaces(context.Background(), id)
					return func() {
						if st.places == nil {
							st.places = map[string][]connectors.Place{}
						}
						st.places[id] = got
					}, err
				})
			}
		})
	}
	areaField(c, pal, &st.commands, btnM, true).Lines(2, 5).Label(tx("只读命令")).Placeholder(tx("每行一条，例如 gh pr list 或 git status"))
	botHint(c, tx("只能用 gh 和 git 的查看类命令，最多 5 条，在这个 Bot 的文件夹里运行。"))
	p.Commands = strings.Split(st.commands, "\n")
}

func toggled(list []string, id string, on bool) []string {
	list = slices.DeleteFunc(slices.Clone(list), func(v string) bool { return v == id })
	if on {
		list = append(list, id)
	}
	return list
}
