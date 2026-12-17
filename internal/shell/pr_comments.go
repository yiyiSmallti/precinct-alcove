package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The forge supplies the file and line together in Path. Keep them on a
// separate line so the author and timestamp cannot squeeze out the line.
func prComments(c *ui.Context, pal *palette, pr *forge.PR) {
	t := c.Theme()
	ui.Column(c).Gap(8).Padding(4, 0).Children(func() {
		ui.Text(c, fmt.Sprintf(tx("评论（%d）"), len(pr.Comments))).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
		if len(pr.Comments) == 0 {
			ui.Text(c, tx("还没有评论")).FontSize(12).TextColor(pal.subtle)
		}
		for _, cm := range pr.Comments {
			ui.Column(c).Key("comment:"+cm.ID).Gap(2).Padding(8, 8).Radius(8).Background(pal.selected).Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, cm.Author).FontSize(12).FontWeight(600).SingleLine().Shrink(0)
					switch cm.Review {
					case "approved":
						markTag(c, pal, pal.done, tx("批准"))
					case "changes_requested":
						markTag(c, pal, pal.waiting, tx("要求修改"))
					}
					ui.Spacer(c)
					if !cm.At.IsZero() {
						ui.Text(c, when(cm.At)).FontSize(11).TextColor(pal.subtle).Shrink(0)
					}
				})
				if cm.Path != "" {
					ui.Text(c, cm.Path).Font(pal.mono).FontSize(11.5).TextColor(t.TextMuted).Selectable()
				}
				if cm.Body != "" {
					ui.Text(c, cm.Body).FontSize(12).LineHeight(1.45).Selectable()
				}
			})
		}
	})
}

// A plain terminal has no conversation overview. On first discovery,
// show its PR in Changes if the wide column is still empty. Never replace
// a tab the user chose, open a floating pane or undo a fold on refresh.
func showTerminalPR(tk *taskView) {
	st := &tk.side
	if tk.isTerminal() && tk.meta.Terminal.Program == termsess.Shell && !st.narrow && !st.folded && !st.hasContent() {
		st.tab(sideTab{kind: tabChanges, id: "changes"})
	}
}
