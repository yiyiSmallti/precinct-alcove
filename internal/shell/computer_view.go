package shell

import (
	"context"
	"fmt"
	"runtime"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/computeruse"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

type computerDialog struct {
	ws     string
	result computeruse.Result
	busy   bool
	err    string
}

// computerAction is the MCP page's way into 电脑操作: its menu title and what
// choosing it does, nil where the workspace cannot have it.
func (s *Shell) computerAction() (string, func()) {
	if !computeruse.Supported || s.App == nil || s.isRemote() || s.more().ComputerOff {
		return "", nil
	}
	w := s.find(s.curWS)
	if w == nil || w.OwnerName() != workspace.Personal {
		return "", nil
	}
	title := tx("电脑操作")
	session := s.App.ComputerSession(w.ID)
	if session != nil {
		title += tx(" · 已开启")
	}
	return title, func() {
		d := &computerDialog{ws: w.ID}
		s.mcp.computer = d
		if session != nil {
			s.loadComputer(d, session, "")
		}
	}
}

func (s *Shell) loadComputer(d *computerDialog, session *computeruse.Session, permission string) {
	if d.busy {
		return
	}
	d.busy = true
	d.err = ""
	go func() {
		ctx := context.Background()
		if permission != "" {
			_, err := (computeruse.Native{}).Run(ctx, computeruse.Request{Tool: permission})
			if err != nil {
				s.post(func() { d.busy = false; d.err = describe(err) })
				return
			}
		}
		r, err := session.Inventory(ctx)
		s.post(func() {
			d.busy = false
			if s.App.ComputerSession(d.ws) != session {
				return
			}
			if err != nil {
				d.err = describe(err)
				return
			}
			d.result = r
		})
	}()
}

func (s *Shell) computerPanel(c *ui.Context, pal *palette) {
	d := s.mcp.computer
	if d == nil {
		return
	}
	if d.ws != s.curWS || s.isRemote() {
		s.mcp.computer = nil
		return
	}
	session := s.App.ComputerSession(d.ws)
	open := true
	note := func(v string) { ui.Text(c, v).FontSize(12.5).TextColor(c.Theme().TextMuted) }
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("computer-access").Width(560).MaxWidthPercent(92).MaxHeightPercent(86).Radius(14).
			Background(pal.content).Border(1, pal.hairline).Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(tx("电脑操作"))
		ui.Column(c).Padding(16, 20, 12).Gap(8).Children(func() {
			heading(c, fmt.Sprintf(tx("电脑操作 · %s"), s.curWorkspaceName()), headingCard)
			note(tx("开启后，此工作区新启动的交互式 Index 任务可读取已授权应用的窗口、截图和文字，也能点击和输入。窗口内容会发给任务使用的模型。"))
			note(tx("只授权可信应用。应用重启后需重新授权，关闭电脑操作或退出 Alcove 会清除全部授权。"))
			if session != nil {
				if runtime.GOOS == "darwin" && !d.busy && d.err == "" && (!d.result.Accessibility || !d.result.Screenshots) {
					note(tx("在系统设置 → 隐私与安全性中允许 Alcove 或电脑操作助手，完成后刷新。"))
					ui.Row(c).Gap(8).Children(func() {
						if !d.result.Accessibility && smallButton(c, btnSecondary, tx("请求辅助功能权限")).Clicked() {
							s.loadComputer(d, session, "request_accessibility")
						}
						if !d.result.Screenshots && smallButton(c, btnSecondary, tx("请求屏幕录制权限")).Clicked() {
							s.loadComputer(d, session, "request_screenshots")
						}
					})
				}
				if runtime.GOOS == "windows" {
					note(tx("请在同一桌面使用相同权限级别的应用。无法控制管理员窗口和安全桌面。"))
				}
				if d.busy {
					ui.Spinner(c)
				} else if len(d.result.Apps) == 0 && d.err == "" {
					note(tx("没有可授权的应用，请打开应用后刷新。"))
				}
			}
			if d.err != "" {
				errorNote(c, d.err)
			}
		})
		if session != nil {
			ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(0, 20, 12).Gap(8).Children(func() {
					for _, a := range d.result.Apps {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							label := fmt.Sprintf("%s · %d", a.Name, a.PID)
							ui.Column(c).MinWidth(0).Grow(1).Gap(4).Children(func() {
								ui.Text(c, label).FontSize(13).SingleLine().Ellipsis("…")
								ui.Text(c, a.Path).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(a.Path)
							})
							if a.Blocked() {
								tag(c, pal, tx("受保护"))
								return
							}
							allowed := session.Allowed(a)
							action := "授权"
							if allowed {
								action = "撤回"
							}
							if smallButton(c, btnSecondary, tx(action)).Label(tx(action) + " " + label).Clicked() {
								if err := session.Allow(a, !allowed); err != nil {
									d.err = describe(err)
								}
							}
						})
					}
				})
			})
		}
		ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if session == nil {
				if button(c, btnPrimary, tx("开启电脑操作")).Clicked() {
					if current := s.App.EnableComputer(d.ws, true); current != nil {
						s.loadComputer(d, current, "")
					} else {
						d.err = tx("本机运行时尚未就绪，无法开启电脑操作")
					}
				}
			} else {
				if button(c, btnSecondary, tx("关闭并撤回全部授权")).Clicked() {
					s.App.EnableComputer(d.ws, false)
					s.mcp.computer = &computerDialog{ws: d.ws}
				}
				if usableButton(c, btnSecondary, tx("刷新"), !d.busy).Clicked() {
					s.loadComputer(d, session, "")
				}
			}
			if button(c, btnSecondary, tx("完成")).Clicked() {
				open = false
			}
		})
	})
	if !open {
		s.mcp.computer = nil
	}
}
