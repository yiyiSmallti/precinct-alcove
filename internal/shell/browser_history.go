package shell

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

func (s *Shell) historyActions(c *ui.Context, t *browserTab) {
	if len(t.removed) != 0 && smallButton(c, btnGhost, tx("撤销")).Tooltip(tx("恢复上次移除的历史记录")).Clicked() {
		t.profile.RestoreHistory(t.removed)
		t.pendingClear, t.removed = "", nil
		s.saveBrowser(t.profile)
	}
	smallUsableButton(c, btnGhost, tx("清除"), len(t.profile.History) > 0).PopoverMenuButton(func(m *ui.Menu) {
		for _, label := range []string{"最近一小时", "今天", "全部"} {
			if m.Item(tx(label)).Chosen() {
				t.pendingClear = label
			}
		}
	})
}

func (s *Shell) confirmHistoryClear(c *ui.Context, t *browserTab) {
	ui.Row(c).AlignItems(ui.Center).Gap(4).Wrap().Children(func() {
		ui.Text(c, fmt.Sprintf(tx("清除%s的历史？"), tx(t.pendingClear))).FontSize(12).Grow(1).MinWidth(96)
		rowEnd(c, "history-clear").Gap(4).Children(func() {
			if smallButton(c, btnGhost, tx("取消")).Clicked() {
				t.pendingClear = ""
			}
			if smallButton(c, btnSecondary, tx("确认清除")).Clicked() {
				s.clearHistory(t, time.Now())
			}
		})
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
		s.notice = tx("所选时间范围内没有历史记录")
	}
}
