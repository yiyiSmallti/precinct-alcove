package shell

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type uninstallUI struct {
	loaded   bool
	scanning bool
	busyID   string // item id currently being removed, or "all"
	plan     app.UninstallPlan
	err      string
}

var uninstallCategories = []struct {
	cat   app.UninstallCategory
	title string
	empty string
}{
	{app.UninstallHooks, "执行者钩子", "未检测到 Alcove 写入的钩子脚本或代理配置条目"},
	{app.UninstallCLI, "命令行入口（CLI）", "未检测到注册在 PATH 中的 alcove 命令"},
	{app.UninstallService, "后台服务与常驻状态", "未检测到已注册的后台服务或自启项"},
	{app.UninstallCache, "缓存与临时文件", "未检测到可清理的日志或缓存文件"},
}

// uninstallSettings renders the 卸载与清理 collapsible section in 设置 › 通用.
// Each destructive removal requires an explicit second confirmation click.
func (s *Shell) uninstallSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	un := &s.cleanup
	summary := "逐项移除钩子、CLI、后台服务与缓存"
	if un.loaded {
		present := 0
		for _, it := range un.plan.Items {
			if it.State != app.UninstallRemoved {
				present++
			}
		}
		if present == 0 {
			summary = "已全部清理"
		} else {
			summary = fmt.Sprintf("检测到 %d 项可清理内容", present)
		}
	}

	s.collapsibleGroup(c, pal, "other:uninstall", "卸载与清理", summary, false, func() {
		if !un.loaded && !un.scanning {
			s.scanUninstallPlan()
		}

		// Toolbar row
		ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "逐项清理 Alcove 在系统里留下的钩子、CLI、后台服务和缓存").FontSize(12.5).FontWeight(500)
				ui.Text(c, "修改外部代理配置前会自动备份并保留其它配置；不会删除你的模型凭据、工作区和历史任务。").FontSize(12).TextColor(t.TextMuted)
			})
			if un.scanning {
				ui.Spinner(c).Size(12, 12)
			}
			if smallUsableButton(c, btnSecondary, "重新扫描", !un.scanning && un.busyID == "").Clicked() && !un.scanning && un.busyID == "" {
				s.danger.close()
				s.scanUninstallPlan()
			}
		})

		if !un.loaded {
			ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(12, 12)
				ui.Text(c, "正在扫描可清理项…").FontSize(12.5).TextColor(t.TextMuted)
			})
			return
		}

		presentCount := 0
		for _, cat := range uninstallCategories {
			var items []app.UninstallItem
			for _, it := range un.plan.Items {
				if it.Category == cat.cat {
					items = append(items, it)
					if it.State != app.UninstallRemoved {
						presentCount++
					}
				}
			}
			ui.Column(c).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Text(c, cat.title).FontSize(12.5).FontWeight(600)
				if len(items) == 0 {
					ui.Text(c, cat.empty).FontSize(12).TextColor(t.TextMuted)
					return
				}
				for _, it := range items {
					s.uninstallItemRow(c, pal, it)
				}
			})
		}

		// Footer: batch cleanup with confirmation + OS app removal guidance
		ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
			if presentCount > 0 {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					key := "uninstall:all"
					if s.danger.waiting(key) {
						ui.Text(c, fmt.Sprintf("确认清理以上全部 %d 项内容？", presentCount)).FontSize(12.5).TextColor(t.Danger).Grow(1)
						if smallButton(c, btnGhost, "取消").Clicked() {
							s.danger.close()
						}
						if removalButtonIf(c, "确认全部清理", un.busyID == "").Clicked() && un.busyID == "" {
							s.danger.close()
							s.removeAllUninstallItems()
						}
					} else {
						ui.Spacer(c)
						if removalButtonIf(c, fmt.Sprintf("清理全部（%d 项）", presentCount), un.busyID == "").Clicked() && un.busyID == "" {
							s.danger.press(key)
						}
					}
				})
			}
			if un.plan.RemoveHint != "" {
				ui.Text(c, un.plan.RemoveHint).FontSize(12).TextColor(t.TextMuted)
			}
		})
	})
}

func (s *Shell) uninstallItemRow(c *ui.Context, pal *palette, it app.UninstallItem) {
	t := c.Theme()
	un := &s.cleanup
	busy := un.busyID == it.ID || un.busyID == "all"
	confirmKey := "uninstall:" + it.ID

	ui.Column(c).Key("un-item:"+it.ID).Padding(8, 12).Gap(4).Radius(radL).Border(1, pal.hairline).Background(pal.content).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				title := it.Title
				if it.SizeBytes > 0 {
					title += " · " + app.FormatByteSize(it.SizeBytes)
				}
				ui.Text(c, title).FontSize(12.5).FontWeight(500)
				ui.Text(c, it.DisplayPath).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Selectable()
			})

			switch {
			case busy:
				ui.Spinner(c).Size(12, 12)
				ui.Text(c, "清理中…").FontSize(12).TextColor(t.TextMuted)
			case it.State == app.UninstallRemoved:
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icCheck).Size(13, 13).TextColor(pal.done)
					ui.Text(c, "已移除").FontSize(12).TextColor(pal.done)
				})
			case s.danger.waiting(confirmKey):
				if smallButton(c, btnGhost, "取消").Clicked() {
					s.danger.close()
				}
				if removalButton(c, "确认移除").Key("confirm:" + it.ID).Clicked() {
					s.danger.close()
					s.removeSingleUninstallItem(it)
				}
			default:
				lbl := "移除"
				if it.State == app.UninstallError {
					lbl = "重试"
				}
				if removalButtonIf(c, lbl, un.busyID == "").Key("remove:"+it.ID).Clicked() && un.busyID == "" {
					s.danger.press(confirmKey)
				}
			}
		})
		if it.Description != "" && it.State != app.UninstallRemoved {
			ui.Text(c, it.Description).FontSize(11.5).TextColor(t.TextMuted)
		}
		if it.Detail != "" {
			col := t.TextMuted
			if it.State == app.UninstallError {
				col = t.Danger
			}
			ui.Text(c, it.Detail).FontSize(11.5).TextColor(col).Selectable()
		}
	})
}

func (s *Shell) removeSingleUninstallItem(item app.UninstallItem) {
	if s.App == nil {
		return
	}
	s.cleanup.busyID = item.ID
	go func() {
		updated := s.App.RemoveUninstallItem(context.Background(), item)
		s.post(func() {
			s.cleanup.busyID = ""
			for i := range s.cleanup.plan.Items {
				if s.cleanup.plan.Items[i].ID == updated.ID {
					s.cleanup.plan.Items[i] = updated
					break
				}
			}
		})
	}()
}

func (s *Shell) removeAllUninstallItems() {
	if s.App == nil {
		return
	}
	items := append([]app.UninstallItem(nil), s.cleanup.plan.Items...)
	s.cleanup.busyID = "all"
	go func() {
		for i, it := range items {
			if it.State == app.UninstallRemoved {
				continue
			}
			items[i] = s.App.RemoveUninstallItem(context.Background(), it)
		}
		s.post(func() {
			s.cleanup.busyID = ""
			s.cleanup.plan.Items = items
		})
	}()
}
