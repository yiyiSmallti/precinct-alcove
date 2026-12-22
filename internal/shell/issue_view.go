package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// issueSend is what came of an issue's buttons.
type issueSend struct {
	copied bool
	opened bool // the browser was asked to open the form
	cut    bool // ... and the whole text is on the clipboard
}

// issuePreview shows an issue word for word as it will be opened and copied.
// It is always there: nothing leaves this computer unseen.
func issuePreview(c *ui.Context, pal *palette, is app.Issue) {
	t := c.Theme()
	ui.Column(c).Gap(4).Children(func() {
		ui.Text(c, tx("会带上的全部内容")).FontSize(12.5).FontWeight(500)
		well(c, pal).Clip().Children(func() {
			ui.Scroll(c).MaxHeight(220).Label(tx("会带上的全部内容")).Children(func() {
				ui.Text(c, is.Text()).Key("issue-text").FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable().Padding(12)
			})
		})
		ui.Text(c, tx("日志里的密钥、路径、网址、名字和引号里的话已经去掉。自动脱敏不保证没有遗漏，打开前请看一遍；提交后所有人都能看到。")).
			FontSize(12).TextColor(t.TextMuted)
	})
}

func (s *Shell) copyIssue(is app.Issue, sent *issueSend) {
	if s.CopyText != nil {
		s.CopyText(is.Text())
		sent.copied = true
	}
}

// openIssue opens the form filled in, in the user's browser, where they
// submit it or not.
func (s *Shell) openIssue(is app.Issue, sent *issueSend) {
	link, cut := is.URL()
	if cut && s.CopyText != nil {
		s.CopyText(is.Body)
	}
	openURL(link)
	sent.opened, sent.cut = true, cut
}

// issueResult says what a click did.
func issueResult(c *ui.Context, pal *palette, sent issueSend) {
	line := ""
	switch {
	case sent.cut:
		line = tx("已在浏览器里打开。内容太长，链接只带了开头；全文在剪贴板里，粘贴到网页上再提交。")
	case sent.opened:
		line = tx("已在浏览器里打开填好的 Issue，在网页上确认后提交。")
	case sent.copied:
		line = tx("已复制。")
	default:
		return
	}
	ui.Text(c, line).FontSize(12).TextColor(pal.done)
}
