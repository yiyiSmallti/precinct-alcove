package shell

import (
	"regexp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Answering several approvals of 待处理 at once: ⌘-click (Ctrl elsewhere)
// adds one or takes it out, Shift-click chooses those from the anchor on.
// Only approvals are chosen, one kind of thing with one answer. 允许 lets
// each through once, as its own 允许 would; a step that deletes files, runs
// as another user, uses a saved credential or asks to be let through for
// good is left out of it, to be looked at one by one. 拒绝 goes for all.

// inboxPicks is what is chosen on 待处理, by entry key.
type inboxPicks struct {
	set    map[string]bool
	anchor string
}

// pickableApproval is the approval an entry answers, when it can be chosen
// with others.
func pickableApproval(e inboxEntry) *approval {
	if a, ok := e.slip.(*approval); ok && !a.answered {
		return a
	}
	return nil
}

// inboxPickClick is a click on e with the keys held; it reports whether it
// only chose, instead of showing e.
func (s *Shell) inboxPickClick(e inboxEntry, mods ui.Modifiers) bool {
	p := &s.inboxPicks
	mods &= ui.Cmd | ui.Shift
	if mods == 0 || pickableApproval(e) == nil {
		p.set, p.anchor = nil, e.key
		return false
	}
	var shown []string
	for _, x := range s.inboxShown(s.inboxEntries()) {
		if pickableApproval(x) != nil {
			shown = append(shown, x.key)
		}
	}
	set := p.set
	if set == nil {
		set = map[string]bool{}
		// The approval shown is chosen already: a ⌘-click adds to it.
		if cur, ok := s.selectedEntry(s.inboxEntries()); ok && cur.key != e.key && pickableApproval(cur) != nil {
			set[cur.key] = true
			p.anchor = cur.key
		}
	}
	if mods&ui.Shift != 0 {
		if mods&ui.Cmd == 0 {
			set = map[string]bool{}
		}
		from, to := slices.Index(shown, p.anchor), slices.Index(shown, e.key)
		if from < 0 {
			from, p.anchor = to, e.key
		}
		set[e.key] = true
		if to >= 0 {
			for _, k := range shown[min(from, to) : max(from, to)+1] {
				set[k] = true
			}
		}
	} else {
		if set[e.key] {
			delete(set, e.key)
		} else {
			set[e.key] = true
		}
		p.anchor = e.key
	}
	p.set = set
	if len(set) == 0 {
		p.set = nil
	}
	return true
}

// inboxPicked are the chosen approvals still waiting, in the list's order.
func (s *Shell) inboxPicked(items []inboxEntry) []inboxEntry {
	if len(s.inboxPicks.set) == 0 {
		return nil
	}
	var out []inboxEntry
	for _, e := range items {
		if s.inboxPicks.set[e.key] && pickableApproval(e) != nil {
			out = append(out, e)
		}
	}
	return out
}

// inboxRowLit reports whether the row of key is drawn chosen: one of several
// chosen, else the one shown.
func (s *Shell) inboxRowLit(key, shown string, several bool) bool {
	if several {
		return s.inboxPicks.set[key]
	}
	return key == shown
}

// inboxBatchPane is the right side while several approvals are chosen: what
// they are, which must be answered one by one and why, and the answers for
// them all. It reports whether it drew, in the preview's place.
func (s *Shell) inboxBatchPane(c *ui.Context, pal *palette, chosen []inboxEntry) bool {
	if len(chosen) < 2 {
		return false
	}
	if c.Shortcut(0, ui.KeyEscape) {
		s.inboxPicks.set = nil
		return false
	}
	t := c.Theme()
	var safe []*approval
	var held []inboxEntry
	risks := map[string]string{}
	for _, e := range chosen {
		a := pickableApproval(e)
		if why := s.approvalRisk(a); why != "" {
			risks[e.key] = why
			held = append(held, e)
			continue
		}
		safe = append(safe, a)
	}
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		ui.Row(c).Height(paneHeadH).Shrink(0).Padding(0, 12, 0, 20).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, txn("已选 %d 项审批", len(chosen))).FontSize(13).FontWeight(600).SingleLine().Grow(1).MinWidth(0)
			if smallButton(c, btnGhost, tx("清空选择")).Tooltip(tx("清空选择（Esc）")).Clicked() {
				s.inboxPicks.set = nil
			}
		})
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(24, 32, 32).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(12).Children(func() {
					ui.Text(c, tx("批量允许只放行这一次，和逐个点「允许」一样。删除文件、提升权限、使用保存的凭证或要求完全放行的请求不参与批量允许，请逐个打开确认；批量拒绝对它们同样有效。")).
						FontSize(13).LineHeight(1.5).TextColor(t.TextMuted)
					for _, e := range chosen {
						why := risks[e.key]
						ui.Column(c).Key("pick:"+e.key).Gap(4).Padding(8, 12).Radius(radM).Border(1, pal.edge).Children(func() {
							ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, e.title).FontSize(13).FontWeight(550).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
								if why != "" {
									markTag(c, pal, t.Danger, tx("需逐个处理"))
								}
								ui.Spacer(c)
								if why != "" && smallButton(c, btnSecondary, tx("逐个处理")).Label(tx("逐个处理：")+e.title).Clicked() {
									s.inboxPicks.set, s.inboxSel = nil, e.key
								}
							})
							line := e.task
							if e.sum != "" {
								line += " · " + e.sum
							}
							ui.Text(c, line).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(line)
							if why != "" {
								ui.Text(c, why).FontSize(12).TextColor(t.Danger)
							}
						})
					}
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if usableButton(c, btnPrimary, txn("允许 %d 项", len(safe)), len(safe) > 0).Clicked() {
							for _, a := range safe {
								s.chooseApproval(a, "允许")
								answer(a, alrt.AllowedOnce)
							}
							s.inboxPicks.set = nil
							if len(held) > 0 {
								s.inboxSel = held[0].key
							}
						}
						if button(c, btnSecondary, txn("拒绝 %d 项", len(chosen))).Clicked() {
							for _, e := range chosen {
								a := pickableApproval(e)
								s.chooseApproval(a, "拒绝")
								answer(a, alrt.Rejected)
							}
							s.inboxPicks.set = nil
						}
						if len(held) > 0 {
							ui.Text(c, txn("%d 项需逐个处理", len(held))).FontSize(12).TextColor(pal.subtle)
						}
					})
				})
			})
		})
	})
	return true
}

var (
	// deletesFiles is a command that deletes files or throws away work.
	deletesFiles = regexp.MustCompile(`(^|[\s;&|(` + "`" + `])(rm|rmdir|unlink|shred|srm|trash|del|erase|rd|remove-item)(\s|$)|\bgit\s+(clean|rm)\b|\bgit\s+reset\s+--hard\b|\bgit\s+checkout\s+--\s|\s-delete\b|\bdd\s+[^|;&]*\bof=|\bmkfs\b|\btruncate\s`)
	// runsAsOther is a command run with another user's rights.
	runsAsOther = regexp.MustCompile(`(^|[\s;&|(` + "`" + `])(sudo|doas|su|runas|pkexec)(\s|$)|\bchmod\s+(-r\s+)?[0-7]*777\b|\bchown\s+-r\b`)
	// letsAllThrough is a request to stop asking: full access, bypassing the
	// sandbox or the approvals.
	letsAllThrough = regexp.MustCompile(`完全放行|完全访问|全部权限|所有权限|不再询问|full[ -]access|danger-full-access|bypass|dangerously|always allow|allow all|yolo`)
)

// approvalRisk is why an approval must be answered on its own, "" when it
// may go with others.
func (s *Shell) approvalRisk(a *approval) string {
	tool, raw := a.req.ToolName, ""
	if a.term != nil {
		tool, raw = a.term.tool, string(a.term.input)
	} else if _, tk := s.taskForSession(a.req.SessionID); tk != nil {
		if call := tk.session.Call(a.req.CallID); call != nil {
			raw = call.Args
		}
	}
	cmd := strings.ToLower(firstString(raw, "command", "cmd"))
	name := strings.ToLower(tool)
	reason := strings.ToLower(a.req.Reason + " " + a.req.DisplayReason.Text("zh") + " " + a.req.DisplayReason.Text("en"))
	switch {
	case strings.HasPrefix(name, "alcove_vault"):
		return tx("要使用保存的凭证")
	case letsAllThrough.MatchString(reason) || letsAllThrough.MatchString(name):
		return tx("要求完全放行，不再逐步询问")
	case slices.Contains([]string{"delete", "delete_file", "remove", "remove_file", "rm"}, name),
		strings.Contains(raw, "*** Delete File"), deletesFiles.MatchString(cmd):
		return tx("会删除文件或丢掉改动")
	case runsAsOther.MatchString(cmd):
		return tx("要用更高的权限运行")
	}
	return ""
}
