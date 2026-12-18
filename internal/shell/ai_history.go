package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/aivault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

const tabHistory tabKind = "ai-history"
const historyPageSize = 40

type aiHistory struct {
	scanner          *aivault.Scanner
	sessions         []aivault.Session
	agents, dirs     []string
	busy, searching  bool
	warning, problem string
	filter, last     aivault.Filter
	days, limit      int
	daysRead         bool // days has the user's default
	cancel           context.CancelFunc
	hits             []aivault.Hit
	selected         *aivault.Hit
	confirm          bool
	start            int
	docked, floating ui.ListState // the rows in the column, and over the page
	toTop            bool         // what was found is new: read it from its top
}

func (s *Shell) historyAllowed(v *wsView) bool {
	return s.App != nil && !s.isRemote() && v != nil && v.ws.OwnerName() == workspace.Personal
}

// historyPage is 历史 on the rail; false where there is no history to show.
func (s *Shell) historyPage() (morePage, bool) {
	home := s.historyHome()
	if home == nil || s.scope == scopeOrg {
		return morePage{}, false
	}
	return morePage{key: navHistory, title: tx("历史"), ic: icHistory,
		open: func() { s.openHistory(home) },
		here: func() bool {
			return s.page == pageWS+home.ws.ID && s.sideShown(home) && s.sideOf(home).cur == string(tabHistory)
		}}, true
}

// historyHome is the workspace 历史 opens over: the current personal one, else
// the default folder; nil where there is no history to show.
func (s *Shell) historyHome() *wsView {
	if s.App == nil || s.isRemote() {
		return nil
	}
	id := s.curWS
	if w := s.find(id); w == nil || w.OwnerName() != workspace.Personal {
		id = s.scratchID
	}
	if id == "" {
		return nil
	}
	return s.view(id)
}

func (s *Shell) openHistory(v *wsView) {
	if !s.historyAllowed(v) {
		return
	}
	s.focus(v.ws.ID)
	s.sideOpen(v, sideTab{kind: tabHistory, id: string(tabHistory)})
	s.sideOf(v).float = true
	s.scanHistory()
}

func (s *Shell) scanHistory() {
	h := &s.history
	if h.busy || s.isRemote() {
		return
	}
	if h.scanner == nil {
		home, err := os.UserHomeDir()
		if err != nil {
			h.warning = describe(err)
			return
		}
		h.scanner = &aivault.Scanner{Home: home, Env: os.Getenv, DataDir: s.App.Layout.Root}
	}
	if !h.daysRead {
		h.daysRead, h.days = true, s.more().HistoryDays
	}
	h.scanner.Skip = slices.Clone(s.more().HistorySkip)
	h.busy = true
	h.selected = nil
	h.warning, h.problem = "", ""
	go func() {
		rows, err := h.scanner.Scan(context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s.learnAgentSessions(ctx)
		cancel()
		s.post(func() {
			h.busy = false
			if err != nil {
				h.warning = describe(err)
			}
			// The logs of Alcove's own tasks live beside external sessions.
			// Such a task is already the single entry point for going on.
			owned := map[string]bool{}
			s.withLocalState(func() {
				for _, tasks := range s.index {
					for _, task := range tasks {
						if agent, id := historyShown(task); agent != "" && id != "" {
							owned[agent+"\x00"+id] = true
						}
					}
				}
			})
			h.sessions = slices.DeleteFunc(rows, func(row aivault.Session) bool { return owned[row.Agent+"\x00"+row.ID] })
			h.updateFilters()
			s.searchHistory()
		})
	}()
}

func (h *aiHistory) updateFilters() {
	h.dirs, h.agents = nil, nil
	for _, row := range h.sessions {
		if row.Dir != "" {
			h.dirs = append(h.dirs, row.Dir)
		}
		h.agents = append(h.agents, row.Agent)
	}
	slices.Sort(h.dirs)
	h.dirs = slices.Compact(h.dirs)
	slices.Sort(h.agents)
	h.agents = slices.Compact(h.agents)
	if !slices.Contains(h.dirs, h.filter.Project) {
		h.filter.Project = ""
	}
	if !slices.Contains(h.agents, h.filter.Agent) {
		h.filter.Agent = ""
	}
}

func (s *Shell) searchHistory() {
	h := &s.history
	if h.cancel != nil {
		h.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.limit, h.searching, h.last = historyPageSize, true, h.filter
	h.toTop = true
	rows, f := h.sessions, h.filter
	if h.days > 0 {
		f.Since = time.Now().AddDate(0, 0, -h.days)
	}
	go func() {
		hits := aivault.Search(ctx, rows, f)
		s.post(func() {
			if ctx.Err() == nil {
				h.hits, h.searching = hits, false
			}
		})
	}()
}
func historyProject(dir string) string {
	if dir == "" {
		return tx("未知项目")
	}
	return filepath.Base(dir)
}

func (s *Shell) historyPane(c *ui.Context, pal *palette, v *wsView) {
	if !s.historyAllowed(v) {
		return
	}
	h := &s.history
	if h.selected != nil {
		s.historyPreview(c, pal, v, *h.selected)
		return
	}
	ui.Column(c).Padding(12, 16, 0).Gap(8).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.SearchField(c, &h.filter.Query).Placeholder(tx("搜索标题和对话全文")).Label(tx("搜索历史")).Grow(1).MinWidth(0)
			if h.busy || h.searching {
				ui.Spinner(c)
			}
			if iconButton(c, pal, icReload, tx("刷新历史"), false).Disabled(h.busy).Clicked() {
				s.scanHistory()
			}
		})
		ui.Row(c).Gap(4).Wrap().Children(func() {
			for _, item := range []struct {
				label  string
				values []string
				key    *string
			}{
				{"项目", h.dirs, &h.filter.Project}, {"执行者", h.agents, &h.filter.Agent},
			} {
				label := tx(item.label)
				if *item.key != "" {
					if item.label == "项目" {
						label = clip(historyProject(*item.key), 16)
					} else {
						label = clip(termsess.Title(*item.key), 16)
					}
				}
				pillMenuLook(c, pal, "history-filter:"+item.label, historyFilterLabel(item.label), label, *item.key != "").Tooltip(*item.key).PopoverMenuButton(func(m *ui.Menu) {
					if m.Item(historyAllLabel(item.label)).Radio(*item.key == "").Chosen() {
						*item.key = ""
					}
					for _, value := range item.values {
						text := shortHomePaths(value)
						if item.label == "执行者" {
							text = termsess.Title(value)
						}
						if m.Item(text).Radio(*item.key == value).Chosen() {
							*item.key = value
						}
					}
				})
			}
			label := tx("时间")
			if h.days != 0 {
				label = txn("近 %d 天", h.days)
			}
			pillMenuLook(c, pal, "history-days", tx("筛选时间"), label, h.days != 0).PopoverMenuButton(func(m *ui.Menu) {
				for _, day := range []int{0, 1, 7, 30, 90} {
					text := tx("全部时间")
					if day > 0 {
						text = txn("近 %d 天", day)
					}
					if m.Item(text).Radio(h.days == day).Chosen() {
						h.days = day
						s.searchHistory()
					}
				}
			})
		})
		if h.warning != "" {
			ui.Text(c, h.warning).FontSize(12).TextColor(c.Theme().Danger).Selectable()
		}
		if h.last != h.filter {
			s.searchHistory()
		}
		note := fmt.Sprintf(tx("本机会话 · %d 条"), len(h.hits))
		if h.busy {
			note = tx("正在读取本机历史…")
		} else if h.searching {
			note = tx("正在搜索…")
		} else if len(h.hits) == 0 {
			note = tx("没有找到匹配的本机会话")
		}
		ui.Text(c, note).FontSize(12).TextColor(pal.subtle)
	})
	if h.searching || h.busy {
		return
	}
	rows := h.hits[:min(len(h.hits), h.limit)]
	count := len(rows)
	if len(h.hits) > len(rows) {
		count++
	}
	// A window made wider moves the pane from over the page into the column,
	// and the frame that does draws it in both: each has a list of its own.
	list := &h.docked
	if s.sideOf(v).narrow {
		list = &h.floating
	}
	// Asked for here and not where the search ends: a list is laid out when
	// View has let go of mu, and its state is not to change under it.
	if h.toTop && count > 0 {
		h.toTop = false
		h.docked.ScrollTo(0, ui.Start)
		h.floating.ScrollTo(0, ui.Start)
	}
	// Only the rows in sight are built, so a long history scrolls as a short
	// one does.
	s.fileList(c.Key("history-rows"), list, count, func(i int) {
		if i < len(rows) {
			s.historyRow(c, pal, rows[i], i == 0)
			return
		}
		ui.Row(c).Key("more").Padding(8, 0).Children(func() {
			if smallButton(c, btnGhost, tx("显示更多历史")).Clicked() {
				h.limit += historyPageSize
			}
		})
	}).Grow(1).MinHeight(0).Padding(12, 16, paneInset)
}

func (s *Shell) historyRow(c *ui.Context, pal *palette, hit aivault.Hit, first bool) {
	h := &s.history
	row := hit.Session
	b := lineRow(c, pal, row.Key(), first).Padding(8).Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf(tx("预览历史 · %s"), row.Title)).Tooltip(row.Dir)
	b.Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, row.Title).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Grow(1).Basis(0).MinWidth(0)
				ui.Text(c, row.Updated.Local().Format("2006-01-02")).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).SingleLine().Shrink(0)
			})
			ui.Text(c, termsess.Title(row.Agent)+" · "+historyProject(row.Dir)).FontSize(11.5).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…")
			if hit.Message >= 0 {
				ui.Text(c, singleLinePreview(clip(hit.Snippet, 256))).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…")
			}
		})
	})
	if b.Clicked() {
		h.selected = &hit
		h.confirm = false
		h.problem = ""
		h.start = max(0, hit.Message)
	}
}

func (s *Shell) historyPreview(c *ui.Context, pal *palette, v *wsView, hit aivault.Hit) {
	h := &s.history
	row := hit.Session
	dir := row.Dir
	if dir == "" {
		dir = v.ws.Dir
	}
	ui.Column(c).Gap(8).Padding(12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if smallButton(c, btnGhost, tx("返回历史")).Disabled(h.busy).Clicked() {
				h.selected = nil
			}
			ui.Spacer(c)
			if smallButton(c, btnGhost, tx("移除记录")).Disabled(h.busy).Clicked() {
				h.confirm = true
			}
		})
		heading(c, row.Title, headingCard).MaxLines(3).Ellipsis("…").Selectable()
		ui.Column(c).Children(func() {
			detailRow(c, pal, tx("执行者"), true, func() { detailText(c, termsess.Title(row.Agent)) })
			detailRow(c, pal, tx("时间"), false, func() { detailText(c, row.Updated.Local().Format("2006-01-02 15:04")) })
			detailRow(c, pal, tx("项目"), false, func() {
				where := shortHomePaths(dir)
				if row.Dir == "" {
					where = tx("未记录项目，将使用当前目录 · ") + where
				}
				ui.Text(c, where).FontSize(12.5).LineHeight(1.6).Padding(2, 0).Shrink(1).MinWidth(0).Selectable().Tooltip(dir)
			})
		})
		switch {
		case h.busy:
			ui.Spinner(c)
		case h.confirm:
			ui.Text(c, tx("仅从 Alcove 历史中移除，原始会话会保留。")).FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				if smallButton(c, btnSecondary, tx("取消")).Clicked() {
					h.confirm = false
				}
				if removalButton(c, tx("确认移除")).Clicked() {
					s.removeHistory(row)
				}
			})
		default:
			ui.Row(c).Gap(8).Wrap().Children(func() {
				if row.CanResume() {
					if smallButton(c, btnSecondary, tx("终端恢复")).Clicked() {
						s.continueHistory(row, dir, viewTerminal, "")
					}
					if termsess.Rich(row.Agent) && smallButton(c, btnSecondary, tx("对话恢复")).Clicked() {
						s.continueHistory(row, dir, viewConversation, "")
					}
				}
				if len(row.Messages) > 0 {
					destinations := s.agentDestinations()
					hint := tx("生成交接草稿，确认后发送")
					if len(destinations) == 0 {
						hint = tx("暂无可用的执行者，请先配置执行者")
					}
					smallButton(c, btnPrimary, tx("交给…")).Disabled(len(destinations) == 0).Tooltip(hint).PopoverMenuButton(func(m *ui.Menu) {
						for _, d := range destinations {
							if m.Item(d.label).Chosen() {
								s.continueHistory(row, dir, "", d.kind)
							}
						}
					})
				}
			})
			if !row.CanResume() && len(row.Messages) > 0 {
				ui.Text(c, tx("此记录无法原地恢复，可交给执行者在新会话中继续。")).FontSize(12).TextColor(pal.subtle)
			}
		}
		if h.problem != "" {
			ui.Text(c, h.problem).FontSize(12).TextColor(c.Theme().Danger).Selectable()
		}
	})
	paneBody(c, fmt.Sprintf("history-preview-%s-%d", row.Key(), h.start), 12, func() {
		if h.start > 0 && smallButton(c, btnGhost, tx("更早消息")).Clicked() {
			h.start = max(0, h.start-historyPageSize)
		}
		end := min(len(row.Messages), h.start+historyPageSize)
		for i := h.start; i < end; i++ {
			msg := row.Messages[i]
			name := termsess.Title(row.Agent)
			if msg.User {
				name = tx("你")
			}
			if i == hit.Message {
				name += tx(" · 搜索命中")
			}
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, name).FontSize(12).FontWeight(600).TextColor(pal.subtle)
				ui.Text(c, msg.Text).FontSize(13).Selectable()
			})
		}
		if end < len(row.Messages) && smallButton(c, btnGhost, tx("后续消息")).Clicked() {
			h.start = end
		}
	})
}

func (s *Shell) removeHistory(row aivault.Session) {
	h := &s.history
	h.busy = true
	dir := s.App.Layout.Root
	go func() {
		err := aivault.Remove(dir, row)
		s.post(func() {
			h.busy = false
			if err != nil {
				h.problem = describe(err)
				return
			}
			h.selected = nil
			h.sessions = slices.DeleteFunc(slices.Clone(h.sessions), func(other aivault.Session) bool { return other.Key() == row.Key() })
			h.updateFilters()
			s.searchHistory()
		})
	}()
}

func historyFilterLabel(kind string) string {
	if kind == "项目" {
		return tx("筛选项目")
	}
	return tx("筛选执行者")
}

func historyAllLabel(kind string) string {
	if kind == "项目" {
		return tx("全部项目")
	}
	return tx("全部执行者")
}
