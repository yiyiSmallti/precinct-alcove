package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func (s *Shell) processPage(c *ui.Context, pal *palette) {
	u := &s.cli
	if s.isRemote() {
		ui.Text(c, tx("切回本机后可查看和结束本机任务进程。")).FontSize(13)
		return
	}
	pids := map[string]int{}
	type terminal struct {
		v   *wsView
		tk  *taskView
		pid int
	}
	var terms []terminal
	for _, v := range s.views {
		for _, tk := range ordered(v) {
			if ts := tk.term; ts != nil && ts.term != nil {
				pid := 0
				if ts.pid != nil {
					pid = ts.pid()
				}
				pids[ts.sampleID] = pid
				if pid == 0 {
					pid = u.termSamples[ts.sampleID].PID
				}
				terms = append(terms, terminal{v, tk, pid})
			}
		}
	}
	if !u.sampling && time.Since(u.sampled) > 4*time.Second {
		u.sampling = true
		go func() {
			processes, samples, err := s.App.Resources(pids)
			s.post(func() {
				u.sampled, u.sampling = time.Now(), false
				u.processes, u.termSamples = processes, samples
				if err != nil {
					s.notice = tx("无法读取系统进程用量：") + describe(err)
				}
				time.AfterFunc(5*time.Second, func() { s.post(func() {}) })
			})
		}()
	}
	if len(u.processes)+len(terms) == 0 {
		text := tx("没有运行中的本机进程")
		if u.sampling {
			text = tx("正在读取进程…")
		}
		ui.Text(c, text).FontSize(13)
		return
	}
	settingsGroup(c, pal, tx("本机进程"), func() {
		for _, r := range u.processes {
			name, _ := s.runtimeName(r.Key)
			var labels []string
			for _, id := range r.Running {
				label := id
				if v := s.views[s.byRuntime[r.ID]]; v != nil && v.tasks[id] != nil {
					label = taskTitle(v.tasks[id])
				}
				labels = append(labels, label)
			}
			if len(labels) == 0 {
				labels = append(labels, tx("空闲"))
			}
			s.processRow(c, pal, r.ID, s.runtimeTitle(r.Kind)+" · "+name, strings.Join(labels, "、"), r.PID, r.Sample, func() {
				go func() {
					err := s.App.EndRuntime(r)
					s.post(func() {
						if err != nil {
							s.notice = tx("结束失败：") + describe(err)
						}
						u.sampled = time.Time{}
					})
				}()
			})
		}
		for _, t := range terms {
			key := fmt.Sprintf("term-%s-%d", t.tk.meta.ID, t.tk.term.gen)
			s.processRow(c, pal, key, fmt.Sprintf(tx("终端 · %s"), taskTitle(t.tk)), t.v.ws.Name, t.pid, u.termSamples[t.tk.term.sampleID], func() { s.hangUp(t.v, t.tk) })
		}
	})
}
func (s *Shell) processRow(c *ui.Context, pal *palette, id, title, detail string, pid int, sm app.Sample, end func()) {
	ui.Row(c).Key(id).Padding(12, 4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Tooltip(title)
			ui.Text(c, detail).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(detail)
			info := tx("系统未提供进程用量")
			if pid > 0 {
				info = fmt.Sprintf("PID %d", pid)
				if sm.Available() {
					info += fmt.Sprintf(tx(" · CPU %.1f%% · 内存 %.1f MB"), sm.CPU, float64(sm.RSS)/(1<<20))
				}
			}
			ui.Text(c, info).FontSize(12).TextColor(c.Theme().TextMuted)
		})
		if s.confirms().SkipEndSession {
			if smallUsableButton(c, btnSecondary, tx("结束"), !s.cli.saving).Clicked() {
				end()
			}
			return
		}
		s.confirmCLI(c, tintDanger, "end-"+id, tx("结束"), tx("包含子进程，每 5 秒刷新。共享同一进程的任务合并显示，结束会中断其中的全部任务。"), end)
	})
}
