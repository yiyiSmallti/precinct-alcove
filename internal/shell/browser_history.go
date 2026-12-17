package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
)

func (s *Shell) historyActions(c *ui.Context, t *browserTab) {
	if len(t.removed) != 0 && smallButton(c, btnGhost, "撤销").Tooltip("恢复上次移除的历史记录").Clicked() {
		t.profile.RestoreHistory(t.removed)
		t.pendingClear, t.removed = "", nil
		s.saveBrowser(t.profile)
	}
	smallUsableButton(c, btnGhost, "清除", len(t.profile.History) > 0).PopoverMenuButton(func(m *ui.Menu) {
		for _, label := range []string{"最近一小时", "今天", "全部"} {
			if m.Item(label).Chosen() {
				t.pendingClear = label
			}
		}
	})
}

func (s *Shell) confirmHistoryClear(c *ui.Context, t *browserTab) {
	ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
		ui.Text(c, "清除"+t.pendingClear+"的历史？").FontSize(12).Grow(1).MinWidth(0)
		if smallButton(c, btnGhost, "取消").Clicked() {
			t.pendingClear = ""
		}
		if smallButton(c, btnSecondary, "确认清除").Clicked() {
			s.clearHistory(t, time.Now())
		}
	})
}

func (s *Shell) clearHistory(t *browserTab, now time.Time) {
	var since time.Time
	switch t.pendingClear {
	case "最近一小时":
		since = now.Add(-time.Hour)
	case "今天":
		since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	case "全部":
	default:
		return
	}
	t.pendingClear = ""
	if removed := t.profile.ClearSince(since); len(removed) > 0 {
		t.removed = removed
		s.saveBrowser(t.profile)
	} else {
		s.notice = "所选时间范围内没有历史记录"
	}
}
