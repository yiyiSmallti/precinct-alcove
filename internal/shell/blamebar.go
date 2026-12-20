package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// blameBar is the line over a text file's preview that turns inline blame on
// and off. The preview's title row has no room left in a narrow column.
func (s *Shell) blameBar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState) {
	if s.isRemote() || fp.plugin || fp.starting || fp.err != "" || !filepreview.SupportsBlame(fp.meta.Kind) {
		return
	}
	t := c.Theme()
	ui.Row(c).Shrink(0).Padding(4, 8, 4, 12).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Icon(c, icBranch).Size(13, 13).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, tx("每行的作者和提交时间")).FontSize(12).TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		label := tx("显示 Blame")
		if fp.blame {
			label = tx("隐藏 Blame")
		}
		if smallButton(c, btnSecondary, label).Clicked() {
			fp.blame = !fp.blame
			go s.reloadFilePreview(v.ws.ID, fp.path, t.Dark)
		}
	})
}
