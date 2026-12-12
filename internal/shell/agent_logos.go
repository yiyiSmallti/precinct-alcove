package shell

import (
	"embed"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Agent logos: the mark of the user's own agent before a session that runs
// it (the sidebar, the task panel, the session's title, the agent page).
// An agent without a logo here gets a grey tile with its initial.

//go:embed agent-logos/*.png
var agentLogoFiles embed.FS

var agentLogos = func() map[string]*ui.Bitmap {
	logos := map[string]*ui.Bitmap{}
	entries, err := agentLogoFiles.ReadDir("agent-logos")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".png")
		if !ok {
			continue
		}
		data, err := agentLogoFiles.ReadFile("agent-logos/" + e.Name())
		if err != nil {
			panic(err)
		}
		bitmap, err := ui.DecodeBitmap(data)
		if err != nil {
			panic(err)
		}
		logos[name] = bitmap
	}
	return logos
}()

// agentMark draws agent id's logo, size wide and tall.
func agentMark(c *ui.Context, id string, size float32) {
	if logo := agentLogos[id]; logo != nil {
		// A ground under it: some logos are drawn on transparent, and on the
		// light sheet that ground is the paper's white. In the dark a white
		// disc reads as a sticker in the sidebar, so the logo takes the
		// surface's own wash instead.
		ground := white
		if c.Theme().Dark {
			ground = c.Theme().Text.Alpha(0.1)
		}
		ui.Row(c).Size(size, size).Shrink(0).Radius(size * 0.24).Clip().Background(ground).Children(func() {
			ui.Image(c, logo).Fit(ui.Cover).Size(size, size)
		})
		return
	}
	// design-value: 没有 logo 的代理用石墨灰, 深浅两个模式同一个色
	col := ui.Hex("#5B6472")
	letter := initial(termsess.Title(id))
	ui.Row(c).Size(size, size).Shrink(0).Radius(size * 0.24).Background(col).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, letter).FontSize(size * 0.58).FontWeight(700).TextColor(white).SingleLine()
	})
}

// localAgent is the user's own agent a task runs, "" for none: a terminal
// session's program (not the login shell), or the agent behind a runtime
// in native mode (本机: claude-code-native runs the user's claude).
func (s *Shell) localAgent(tk *taskView) string {
	if tk == nil {
		return ""
	}
	if tk.isTerminal() {
		if p := tk.meta.Terminal.Program; p != termsess.Shell {
			return p
		}
		return ""
	}
	kind := tk.meta.RuntimeKind()
	native := false
	for _, r := range s.runtimeList() {
		if r.Kind == kind {
			native = r.Mode == "native"
			break
		}
	}
	if !native && !strings.HasSuffix(kind, "-native") {
		return ""
	}
	base := strings.TrimSuffix(alrt.NormalizeKind(kind), "-native")
	if base == "claude-code" {
		base = termsess.Claude
	}
	if _, ok := agents.Get(base); ok {
		return base
	}
	return ""
}
