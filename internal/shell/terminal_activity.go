package shell

import (
	"regexp"
	"strings"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func terminalLightTheme() *vterm.Theme {
	t := vterm.LightTheme()
	for i, color := range map[int]string{2: "#127038", 3: "#806100", 6: "#006980", 10: "#147336", 11: "#875900", 14: "#006b80", 15: "#626262"} {
		t.Palette[i] = ui.Hex(color)
	}
	return t
}

var sensitiveTerminalLine = regexp.MustCompile("(?i)(password|passwd|authorization|bearer|token|api[_ -]?key|secret|cookie|private key|验证码|密钥|密码|sk-[a-z0-9_-]{10}|[a-z0-9_+/=-]{32,}|://[^ /]+@)")

// Only show narrative lines, never a shell prompt, arbitrary command output,
// authentication challenge or the terminal's input field.
func terminalProgress(screen string) []string {
	var lines []string
	for _, line := range strings.Split(screen, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "• ") || sensitiveTerminalLine.MatchString(line) {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "• "))
		if line == "" || strings.Contains(line, "esc to interrupt") || strings.Contains(line, "$ ") || strings.Contains(line, "tool calls") {
			continue
		}
		lines = append(lines, clip(line, 200))
	}
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	return lines
}

func terminalFallback(c *ui.Context, pal *palette, tk *taskView) {
	ts := tk.term
	if ts == nil || ts.term == nil {
		ui.Text(c, tx("暂无对话记录 · 打开终端查看历史")).TextColor(pal.subtle)
		return
	}
	label := tx("正在同步记录 · 可切到终端查看")
	if ts.unreadable != "" {
		label = tx("记录暂不可用 · 可切到终端查看")
	}
	ui.Text(c, label).FontSize(12).TextColor(pal.subtle)
	if ts.needsTerminal || tk.meta.Terminal == nil || tk.meta.Terminal.Program != "codex" {
		return
	}
	if lines := terminalProgress(ts.term.Text()); len(lines) > 0 {
		ui.Text(c, tx("终端最近进展")).FontSize(12).FontWeight(600)
		for _, line := range lines {
			ui.Text(c, line).Selectable().LineHeight(1.5)
		}
	}
}

func displayEntries(tk *taskView) []*events.Entry {
	if tk.term != nil && !tk.term.needsTerminal && tk.meta.Terminal != nil && tk.meta.Terminal.AgentSession == "" && tk.meta.Terminal.Transcript == "" && len(tk.session.Entries) == 0 && len(tk.term.screenEntries) > 0 {
		return tk.term.screenEntries
	}
	return tk.session.Entries
}
