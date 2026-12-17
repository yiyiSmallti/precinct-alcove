package shell

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type uninstallUI struct {
	loaded   bool
	scanning bool
	busyID   string // the item being removed, or "all"
	plan     app.UninstallPlan
	env      func() app.UninstallEnv // a test's computer; nil for this one
}

var uninstallCategories = []struct {
	cat   app.UninstallCategory
	title string
	empty string
}{
	{app.UninstallHooks, "执行者里的钩子", "没有找到 Alcove 的钩子"},
	{app.UninstallCLI, "命令", "没有找到打开 Alcove 的命令"},
	{app.UninstallService, "后台服务", "没有在后台常驻或开机启动的 Alcove"},
	{app.UninstallCache, "缓存和日志", "没有可以清理的缓存或日志"},
}

// uninstallEnv is the computer to clean, with what only the window knows of
// it.
func (s *Shell) uninstallEnv() app.UninstallEnv {
	if s.cleanup.env != nil {
		return s.cleanup.env()
	}
	e := s.App.UninstallEnv()
	e.Terminals, e.ClearWeb = s.RunningTerminals, s.ClearWebCache
	return e
}

// scanUninstallPlan looks for what can be cleaned, in the background.
func (s *Shell) scanUninstallPlan() {
	if s.App == nil || s.cleanup.scanning || s.cleanup.busyID != "" {
		return
	}
	s.cleanup.scanning = true
	go func() {
		e := s.uninstallEnv()
		plan := e.Plan(context.Background())
		s.post(func() { s.cleanup.scanning, s.cleanup.loaded, s.cleanup.plan = false, true, plan })
	}()
}

// uninstallSettings renders the 卸载与清理 collapsible section in 设置 › 通用.
// Each destructive removal requires an explicit second confirmation click.
func (s *Shell) uninstallSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	un := &s.cleanup
	summary := tx("逐项移除钩子、命令、后台服务和缓存")
	if un.loaded {
		present := 0
		for _, it := range un.plan.Items {
			if it.State != app.UninstallRemoved {
				present++
			}
		}
		if present == 0 {
			summary = tx("没有要清理的")
		} else {
			summary = txn("有 %d 项可以清理", present)
		}
	}

	s.collapsibleGroup(c, pal, "other:uninstall", tx("卸载与清理"), summary, false, func() {
		if !un.loaded && !un.scanning {
			s.scanUninstallPlan()
		}

		// Toolbar row
		ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx("卸载 Alcove 之前，清理它在这台电脑上留下的东西")).FontSize(12.5).FontWeight(500)
				ui.Text(c, tx("对话、任务、工作区、凭据、bot 和批准记录都不会动。改别的程序的配置前先备份。")).FontSize(12).TextColor(t.TextMuted)
			})
			if un.scanning {
				ui.Spinner(c).Size(12, 12)
			}
			if smallUsableButton(c, btnSecondary, tx("重新扫描"), !un.scanning && un.busyID == "").Clicked() {
				s.danger.close()
				s.scanUninstallPlan()
			}
		})

		if !un.loaded {
			ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(12, 12)
				ui.Text(c, tx("正在找可以清理的东西…")).FontSize(12.5).TextColor(t.TextMuted)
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
				ui.Text(c, tx(cat.title)).FontSize(12.5).FontWeight(600)
				if len(items) == 0 {
					ui.Text(c, tx(cat.empty)).FontSize(12).TextColor(t.TextMuted)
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
						ui.Text(c, txn("移除上面全部 %d 项？", presentCount)).FontSize(12.5).TextColor(t.Danger).Grow(1)
						if smallButton(c, btnGhost, tx("取消")).Clicked() {
							s.danger.close()
						}
						if removalButtonIf(c, tx("确认全部移除"), un.busyID == "").Clicked() && un.busyID == "" {
							s.danger.close()
							s.removeUninstallItems("all", func(app.UninstallItem) bool { return true })
						}
					} else {
						ui.Spacer(c)
						if removalButtonIf(c, txn("全部移除（%d 项）", presentCount), un.busyID == "").Clicked() && un.busyID == "" {
							s.danger.press(key)
						}
					}
				})
			}
			if un.plan.RemoveHint != "" {
				ui.Text(c, tx(un.plan.RemoveHint)).FontSize(12).TextColor(t.TextMuted)
			}
		})
	})
}

// uninstallTitle shows an item's title in the UI language, including titles
// that carry a name built in app.UninstallEnv.Plan.
func uninstallTitle(title string) string {
	for _, prefix := range []string{
		tx("登录启动项"), tx("开机启动项"), tx("用户服务"),
		tx("命令"), tx("计划任务"),
	} {
		if rest, ok := strings.CutPrefix(title, prefix+" "); ok {
			return prefix + " " + rest
		}
	}
	if rest, ok := strings.CutSuffix(title, " 里的 Alcove 钩子"); ok {
		return fmt.Sprintf(tx("%s 里的 Alcove 钩子"), rest)
	}
	return tx(title)
}

// uninstallDescription shows an item's description in the UI language.
func uninstallDescription(text string) string {
	const left = " 个没来得及清掉的临时文件，现在没有任务在用。"
	if rest, ok := strings.CutSuffix(text, left); ok {
		if n, err := strconv.Atoi(rest); err == nil {
			return fmt.Sprintf(tx("%d 个没来得及清掉的临时文件，现在没有任务在用。"), n)
		}
	}
	return tx(text)
}

// uninstallDetail shows what removing an item said in the UI language.
func uninstallDetail(detail string) string {
	const own = "现在这个 Alcove 就是它启动的，所以没有停掉；注销或重启电脑后就不再自动启动。"
	if rest, ok := strings.CutSuffix(detail, "。"+own); ok {
		return tx("备份在 ") + rest + tx("。") + tx(own)
	}
	for _, prefix := range []string{tx("备份在 "), tx("原来的配置备份在 ")} {
		if rest, ok := strings.CutPrefix(detail, prefix); ok {
			return prefix + rest
		}
	}
	return tx(detail)
}

func (s *Shell) uninstallItemRow(c *ui.Context, pal *palette, it app.UninstallItem) {
	t := c.Theme()
	un := &s.cleanup
	busy := un.busyID == it.ID || un.busyID == "all" && it.State != app.UninstallRemoved
	confirmKey := "uninstall:" + it.ID

	ui.Column(c).Key("un-item:"+it.ID).Padding(8, 12).Gap(4).Radius(radL).Border(1, pal.hairline).Background(pal.content).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				title := uninstallTitle(it.Title)
				if it.SizeBytes > 0 {
					title += " · " + formatBytes(it.SizeBytes)
				}
				ui.Text(c, title).FontSize(12.5).FontWeight(500)
				ui.Text(c, it.DisplayPath).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Selectable()
			})

			switch {
			case busy:
				ui.Spinner(c).Size(12, 12)
				ui.Text(c, tx("正在移除…")).FontSize(12).TextColor(t.TextMuted)
			case it.State == app.UninstallRemoved:
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icCheck).Size(13, 13).TextColor(pal.done)
					ui.Text(c, tx("已移除")).FontSize(12).TextColor(pal.done)
				})
			case s.danger.waiting(confirmKey):
				if smallButton(c, btnGhost, tx("取消")).Clicked() {
					s.danger.close()
				}
				if removalButton(c, tx("确认移除")).Key("confirm:" + it.ID).Clicked() {
					s.danger.close()
					s.removeUninstallItems(it.ID, func(o app.UninstallItem) bool { return o.ID == it.ID })
				}
			default:
				lbl := tx("移除")
				if it.State == app.UninstallError {
					lbl = tx("重试")
				}
				if removalButtonIf(c, lbl, un.busyID == "").Key("remove:"+it.ID).Clicked() && un.busyID == "" {
					s.danger.press(confirmKey)
				}
			}
		})
		if it.Description != "" && it.State != app.UninstallRemoved {
			ui.Text(c, uninstallDescription(it.Description)).FontSize(11.5).TextColor(t.TextMuted)
		}
		if it.Detail != "" {
			col := t.TextMuted
			if it.State == app.UninstallError {
				col = t.Danger
			}
			ui.Text(c, uninstallDetail(it.Detail)).FontSize(11.5).TextColor(col).Selectable()
		}
	})
}

// removeUninstallItems removes the items of the plan want picks, one after
// another in its order, showing each as it is done.
func (s *Shell) removeUninstallItems(busy string, want func(app.UninstallItem) bool) {
	if s.App == nil || s.cleanup.busyID != "" || s.cleanup.scanning {
		return
	}
	items := slices.Clone(s.cleanup.plan.Items)
	s.cleanup.busyID = busy
	go func() {
		e := s.uninstallEnv()
		for i, it := range items {
			if it.State == app.UninstallRemoved || !want(it) {
				continue
			}
			done := e.Remove(context.Background(), it)
			s.post(func() { s.cleanup.plan.Items[i] = done })
		}
		s.post(func() { s.cleanup.busyID = "" })
	}()
}
