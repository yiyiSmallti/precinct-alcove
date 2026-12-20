package shell

import (
	"errors"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

// Pausing, resuming and canceling downloads in the 下载列表 panel.

// over says the download can no longer be paused.
func (d *webDownload) over() { d.transfer, d.paused, d.busy = nil, false, false }

func downloadFailed(err error) string {
	if errors.Is(err, webnative.ErrCanceled) {
		return tx("已取消")
	}
	return fmt.Sprintf(tx("下载失败：%s"), describe(err))
}

// downloadEnded hears that the download written to path is over, on the UI
// thread.
func (s *Shell) downloadEnded(tab *browserTab, path string, err error) {
	s.saving.Delete(path)
	if tab.downloads.finish(path, err) {
		return
	}
	s.post(func() {
		for i := range tab.profile.downloads {
			item := &tab.profile.downloads[i]
			if item.path != path || item.status != "正在下载" {
				continue
			}
			item.over()
			if err != nil {
				item.status = downloadFailed(err)
			} else {
				item.done = true
				item.status = "已完成"
			}
			s.notice = fmt.Sprintf(tx("%s · %s"), item.name, tx(item.status))
			break
		}
	})
}

// steer pauses, resumes or cancels a download. Called under s.mu.
func (s *Shell) steer(p *webProfile, item *webDownload, do func(webnative.Transfer) error, paused bool) {
	if item.transfer == nil || item.busy {
		return
	}
	item.busy = true
	tr := item.transfer
	go func() {
		err := do(tr)
		s.post(func() {
			for i := range p.downloads {
				d := &p.downloads[i]
				if d.transfer != tr { // it is over, or another
					continue
				}
				d.busy = false
				switch {
				case err == nil:
					d.paused = paused
				case d.paused:
					// What it would go on from is gone with its page.
					d.over()
					d.status = tx("下载中断，请重新下载")
				default:
					s.notice = tx("这个下载现在不能暂停或取消")
				}
			}
		})
	}()
}

// readProgress has the panel show how far the downloads are.
func (s *Shell) readProgress(t *browserTab) {
	if t.reading || time.Now().Before(t.refresh) {
		return
	}
	var running []webnative.Transfer
	for _, d := range t.profile.downloads {
		if d.transfer != nil && !d.paused && !d.busy {
			running = append(running, d.transfer)
		}
	}
	if len(running) == 0 {
		return
	}
	t.reading = true
	p := t.profile
	go func() {
		type progress struct{ got, all int64 }
		now := map[webnative.Transfer]progress{}
		for _, tr := range running {
			got, all := tr.Progress()
			now[tr] = progress{got, all}
		}
		s.post(func() {
			t.reading, t.refresh = false, time.Now().Add(time.Second)
			for i := range p.downloads {
				if n, ok := now[p.downloads[i].transfer]; ok {
					p.downloads[i].got, p.downloads[i].all = n.got, n.all
				}
			}
		})
	}()
}

// progressText is how far a download is, "" when nothing is known.
func (d *webDownload) progressText() string {
	switch {
	case d.transfer == nil || d.got <= 0:
		return ""
	case d.all > 0:
		return fmt.Sprintf("%d%% · %s / %s", min(100, d.got*100/d.all), sizeText(d.got), sizeText(d.all))
	}
	return sizeText(d.got)
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func (s *Shell) downloadRows(c *ui.Context, pal *palette, t *browserTab) {
	p := t.profile
	if len(p.downloads) == 0 {
		ui.Text(c, tx("还没有下载")).FontSize(12).TextColor(pal.subtle)
	}
	for i := range p.downloads {
		item := &p.downloads[i]
		status := tx(item.status)
		if item.paused {
			status = tx("已暂停")
		}
		if text := item.progressText(); text != "" {
			status += " · " + text
		}
		ui.Row(c).Key(i).Padding(4, 0).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, item.name+" · "+status).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(item.path + " " + status)
			if item.transfer != nil && item.status == "正在下载" {
				if item.paused {
					if smallUsableButton(c, btnGhost, tx("继续"), !item.busy).Label(tx("继续下载") + " " + item.name).Clicked() {
						s.steer(p, item, webnative.Transfer.Resume, false)
					}
				} else if smallUsableButton(c, btnGhost, tx("暂停"), !item.busy).Label(tx("暂停下载") + " " + item.name).Clicked() {
					s.steer(p, item, webnative.Transfer.Pause, true)
				}
				if smallUsableButton(c, btnGhost, tx("取消"), !item.busy).Label(tx("取消下载") + " " + item.name).Clicked() {
					s.steer(p, item, webnative.Transfer.Cancel, false)
				}
			}
			if item.done && s.Reveal != nil && smallButton(c, btnGhost, tx("显示文件")).Clicked() {
				go s.Reveal(item.path)
			}
		})
	}
	s.readProgress(t)
	c.After(time.Second)
}
