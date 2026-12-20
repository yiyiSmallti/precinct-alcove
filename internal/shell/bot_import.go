package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// botImportState keeps the state of the "导入外部 Agent 配置" dialog.
type botImportState struct {
	botImport botImportUI
}

type botImportUI struct {
	open            bool
	scanning        bool
	busy            bool
	err             string
	candidates      []bots.ExternalCandidate
	selected        int
	id              string
	name            string
	signature       string
	inheritMemory   bool
	inheritChannels bool
	pasting         bool
	pasteText       string
	confirmPage     *bots.Page
	confirmTicks    map[string]bool
	confirmErr      string
}

// openBotImport opens the external agent import dialog and scans common local
// config folders (~/.openclaw, ~/.hermes, ~/.claude/agents) in the background.
func (s *Shell) openBotImport() {
	s.botImport = botImportUI{
		open:     true,
		scanning: true,
		selected: -1,
	}
	s.scanExternalAgents()
}

func (s *Shell) scanExternalAgents() {
	if s.App == nil {
		s.botImport.scanning = false
		return
	}
	s.botImport.scanning = true
	s.botImport.err = ""
	go func() {
		cands := s.App.DiscoverExternalAgents()
		s.post(func() {
			s.botImport.scanning = false
			if !s.botImport.open {
				return
			}
			s.setBotImportCandidates(cands)
		})
	}()
}

func (s *Shell) setBotImportCandidates(cands []bots.ExternalCandidate) {
	st := &s.botImport
	st.candidates = cands
	st.err = ""
	if len(cands) > 0 {
		s.selectBotImportCandidate(0)
	} else {
		st.selected = -1
		st.id, st.name, st.signature = "", "", ""
	}
}

func (s *Shell) selectBotImportCandidate(idx int) {
	st := &s.botImport
	if idx < 0 || idx >= len(st.candidates) {
		return
	}
	st.selected = idx
	c := st.candidates[idx]
	st.id = c.SuggestedID
	st.name = c.Name
	st.signature = c.Signature
	st.inheritMemory = c.MemoryCount > 0
	st.inheritChannels = len(c.ChannelLabels) > 0
	st.err = ""
}

func (s *Shell) pickExternalAgentFolder() {
	if s.PickFolder == nil || s.App == nil {
		return
	}
	s.botImport.busy, s.botImport.err = true, ""
	go func() {
		dir, err := s.PickFolder()
		if err != nil || strings.TrimSpace(dir) == "" {
			s.post(func() {
				s.botImport.busy = false
				if err != nil {
					s.botImport.err = describe(err)
				}
			})
			return
		}
		cands, err := s.App.InspectExternalAgentPath(dir)
		s.post(func() {
			s.botImport.busy = false
			if err != nil {
				s.botImport.err = describe(err)
				return
			}
			s.botImport.pasting = false
			s.setBotImportCandidates(cands)
		})
	}()
}

func (s *Shell) pickExternalAgentFile() {
	if s.PickFiles == nil || s.App == nil {
		return
	}
	s.botImport.busy, s.botImport.err = true, ""
	go func() {
		paths, err := s.PickFiles()
		if err != nil || len(paths) == 0 {
			s.post(func() {
				s.botImport.busy = false
				if err != nil {
					s.botImport.err = describe(err)
				}
			})
			return
		}
		cands, err := s.App.InspectExternalAgentPath(paths[0])
		s.post(func() {
			s.botImport.busy = false
			if err != nil {
				s.botImport.err = describe(err)
				return
			}
			s.botImport.pasting = false
			s.setBotImportCandidates(cands)
		})
	}()
}

// pickAlcoveBotFile imports a .alcovebot archive directly into the confirmation step.
func (s *Shell) pickAlcoveBotFile() {
	if s.PickFiles == nil || s.App == nil {
		return
	}
	go func() {
		paths, err := s.PickFiles()
		if err != nil || len(paths) == 0 {
			if err != nil {
				s.post(func() { s.notice = "没能打开文件：" + describe(err) })
			}
			return
		}
		raw, err := os.ReadFile(paths[0])
		if err != nil {
			s.post(func() { s.notice = "读文件失败：" + describe(err) })
			return
		}
		pg, err := s.App.ImportBot(context.Background(), raw, filepath.Base(paths[0]))
		s.post(func() {
			if err != nil {
				s.notice = "没能导入 bot：" + describe(err)
				return
			}
			s.botImport = botImportUI{
				open:         true,
				selected:     -1,
				confirmPage:  &pg,
				confirmTicks: defaultPageTicks(pg),
			}
		})
	}()
}

func (s *Shell) parsePastedAgentConfig() {
	if s.App == nil {
		return
	}
	text := s.botImport.pasteText
	s.botImport.busy, s.botImport.err = true, ""
	go func() {
		cands, err := s.App.InspectExternalAgentText(text, "")
		s.post(func() {
			s.botImport.busy = false
			if err != nil {
				s.botImport.err = describe(err)
				return
			}
			s.botImport.pasting = false
			s.setBotImportCandidates(cands)
		})
	}()
}

func (s *Shell) stageSelectedExternalAgent() {
	st := &s.botImport
	if s.App == nil || st.selected < 0 || st.selected >= len(st.candidates) || st.busy {
		return
	}
	cand := st.candidates[st.selected]
	id, name, sig := st.id, st.name, st.signature
	opts := app.ExternalImportOptions{
		InheritMemory:   st.inheritMemory,
		InheritChannels: st.inheritChannels,
	}
	st.busy, st.err = true, ""
	go func() {
		pg, err := s.App.ImportExternalAgentWithOpts(context.Background(), cand, id, name, sig, opts)
		s.post(func() {
			s.botImport.busy = false
			if err != nil {
				s.botImport.err = describe(err)
				return
			}
			s.botImport.confirmPage = &pg
			s.botImport.confirmTicks = defaultPageTicks(pg)
			s.botImport.confirmErr = ""
		})
	}()
}

func (s *Shell) confirmExternalBotImport() {
	st := &s.botImport
	if s.App == nil || st.confirmPage == nil || st.busy {
		return
	}
	pg := *st.confirmPage
	picked := map[string]bool{}
	for k, v := range st.confirmTicks {
		picked[k] = v
	}
	st.busy, st.confirmErr = true, ""
	go func() {
		b, err := s.App.ConfirmBotImport(context.Background(), pg.Draft, pg.Stamp, picked)
		s.post(func() {
			s.botImport.busy = false
			if err != nil {
				s.botImport.confirmErr = describe(err)
				return
			}
			s.botImport = botImportUI{}
			s.notice = "「" + b.SoulName + "」已导入并加进助手。"
			s.openBot(app.Contact{ID: b.ID, Home: b.Home, Name: b.SoulName})
		})
	}()
}

func (s *Shell) discardExternalBotConfirm(closeDialog bool) {
	st := &s.botImport
	draft := ""
	if st.confirmPage != nil {
		draft = st.confirmPage.Draft
	}
	st.confirmPage = nil
	st.confirmTicks = nil
	st.confirmErr = ""
	if closeDialog {
		st.open = false
	}
	if draft != "" && s.App != nil {
		go func() { _ = s.App.DeclineBotImport(draft) }()
	}
}

func defaultPageTicks(pg bots.Page) map[string]bool {
	ticks := map[string]bool{}
	for _, it := range pg.Items {
		if it.Tick != "" && it.Checked {
			ticks[it.Tick] = true
		}
	}
	return ticks
}

// botImportDialog renders the modal for importing an external agent (OpenClaw,
// Hermes, Claude Code, SOUL.md/AGENTS.md, or .alcovebot) as an Alcove bot.
func (s *Shell) botImportDialog(c *ui.Context, pal *palette) {
	st := &s.botImport
	if !st.open {
		return
	}
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("bot-import").Width(640).MaxWidthPercent(94).MaxHeightPercent(88).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label("导入外部 Agent 配置")
		if st.confirmPage != nil {
			s.botImportConfirmBody(c, pal)
		} else {
			s.botImportPickBody(c, pal)
		}
	})
	if !open {
		s.discardExternalBotConfirm(true)
	}
}

func (s *Shell) botImportPickBody(c *ui.Context, pal *palette) {
	st := &s.botImport
	t := c.Theme()
	ui.Column(c).Padding(16, 20, 12).Gap(8).Children(func() {
		ui.Text(c, "导入外部 Agent 配置").FontSize(17).FontWeight(600)
		ui.Text(c, "支持 OpenClaw、Hermes、Claude Code、SOUL.md / AGENTS.md 等配置，会自动转换为 Alcove bot 供确认。").
			FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			if s.PickFolder != nil {
				if smallButton(c, btnSecondary, "选择文件夹…").Clicked() && !st.busy {
					s.pickExternalAgentFolder()
				}
			}
			if s.PickFiles != nil {
				if smallButton(c, btnSecondary, "选择配置文件…").Clicked() && !st.busy {
					s.pickExternalAgentFile()
				}
			}
			pasteLabel := "粘贴配置"
			if st.pasting {
				pasteLabel = "收起粘贴"
			}
			if smallButton(c, btnSecondary, pasteLabel).Clicked() && !st.busy {
				st.pasting = !st.pasting
				st.err = ""
			}
			if smallButton(c, btnSecondary, "重新扫描本机").Clicked() && !st.busy && !st.scanning {
				s.scanExternalAgents()
			}
			if st.scanning || st.busy {
				ui.Spinner(c)
			}
		})
	})

	ui.Scroll(c).MaxHeight(440).Children(func() {
		ui.Column(c).Padding(0, 20, 16).Gap(12).Children(func() {
			if st.pasting {
				cardBox(c, pal, cardPlain).Gap(8).Padding(12, 12).Children(func() {
					ui.Text(c, "粘贴 OpenClaw JSON、Hermes config.yaml、Claude Code agent 或 SOUL.md").
						FontSize(12).TextColor(t.TextMuted)
					areaField(c, pal, &st.pasteText, btnM, !st.busy).Label("外部 Agent 配置内容").Lines(6, 10)
					ui.Row(c).Justify(ui.End).Children(func() {
						if usableButton(c, btnPrimary, "解析配置", !st.busy && strings.TrimSpace(st.pasteText) != "").Clicked() && !st.busy {
							s.parsePastedAgentConfig()
						}
					})
				})
			}

			if st.err != "" {
				errorNote(c, st.err)
			}

			if len(st.candidates) == 0 && !st.scanning && !st.pasting {
				well(c, pal).Padding(16, 16).Children(func() {
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, "未在常见目录发现外部 Agent 配置").FontSize(13).FontWeight(600)
						ui.Text(c, "已自动检查 ~/.openclaw、~/.hermes 和 ~/.claude/agents。你可以点上方「选择文件夹…」「选择配置文件…」或直接「粘贴配置」。").
							FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
					})
				})
				return
			}

			if len(st.candidates) > 0 {
				ui.Column(c).Gap(8).Children(func() {
					ui.Text(c, fmt.Sprintf("发现 %d 个可导入配置", len(st.candidates))).FontSize(12).FontWeight(600).TextColor(t.TextMuted)
					well(c, pal).Clip().Children(func() {
						ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
							for i, cand := range st.candidates {
								selected := i == st.selected
								r := ui.Row(c).Key(i).Padding(8, 12).Gap(8).AlignItems(ui.Center).
									BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(cand.Name)
								if selected {
									r.Background(pal.selected)
								} else if r.Hovered() {
									r.Background(pal.hover)
								}
								r.Children(func() {
									tag(c, pal, cand.KindLabel)
									ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Text(c, cand.Name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…")
										sub := cand.SourcePath
										if sub == "" {
											sub = cand.Signature
										}
										if sub != "" {
											ui.Text(c, sub).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
										}
									})
									if cand.ModelHint != "" {
										ui.Text(c, cand.ModelHint).FontSize(11).TextColor(pal.subtle).SingleLine()
									}
								})
								if r.Clicked() {
									s.selectBotImportCandidate(i)
								}
							}
						})
					})
				})
			}

			if st.selected >= 0 && st.selected < len(st.candidates) {
				cand := st.candidates[st.selected]
				cardBox(c, pal, cardPlain).Gap(8).Padding(12, 12).Children(func() {
					ui.Text(c, "导入设置").FontSize(12.5).FontWeight(600)
					ui.Row(c).Gap(8).Children(func() {
						ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
							ui.Text(c, "名字").FontSize(11.5).TextColor(t.TextMuted)
							textField(c, pal, &st.name, btnM, !st.busy).Placeholder("显示在侧栏的名字")
						})
						ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
							ui.Text(c, "Bot ID").FontSize(11.5).TextColor(t.TextMuted)
							textField(c, pal, &st.id, btnM, !st.busy).Placeholder("小写字母、数字和连字符")
						})
					})
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, "一句话介绍").FontSize(11.5).TextColor(t.TextMuted)
						textField(c, pal, &st.signature, btnM, !st.busy).Placeholder("可选，显示在联系人介绍里")
					})
					if len(cand.Tools) > 0 || len(cand.Skills) > 0 || len(cand.Schedules) > 0 {
						var meta []string
						if len(cand.Tools) > 0 {
							meta = append(meta, "工具："+strings.Join(cand.Tools, "、"))
						}
						if len(cand.Skills) > 0 {
							meta = append(meta, fmt.Sprintf("技能：%s（%d 个）", strings.Join(cand.Skills, "、"), len(cand.Skills)))
						}
						if len(cand.Schedules) > 0 {
							var titles []string
							for _, sc := range cand.Schedules {
								titles = append(titles, sc.Card)
							}
							meta = append(meta, fmt.Sprintf("定时：%s（%d 条）", strings.Join(titles, "、"), len(cand.Schedules)))
						}
						ui.Text(c, strings.Join(meta, " · ")).FontSize(11.5).TextColor(t.TextMuted).LineHeight(1.4)
					}
					if cand.MemoryCount > 0 {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							toggle(c, &st.inheritMemory)
							ui.Text(c, fmt.Sprintf("完整继承原有记忆（%d 个文件，自动过滤疑似凭据）", cand.MemoryCount)).FontSize(12).TextColor(t.Text)
						})
					}
					if len(cand.ChannelLabels) > 0 {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							toggle(c, &st.inheritChannels)
							ui.Text(c, fmt.Sprintf("继承绑定通道与凭据（%s，安全存入钥匙串）", strings.Join(cand.ChannelLabels, "、"))).FontSize(12).TextColor(t.Text)
						})
					}
					for _, note := range cand.Notes {
						ui.Text(c, "• "+note).FontSize(11.5).TextColor(pal.subtle).LineHeight(1.4)
					}
					if cand.SoulPreview != "" {
						preview := cand.SoulPreview
						if rs := []rune(preview); len(rs) > 360 {
							preview = string(rs[:360]) + "…"
						}
						well(c, pal).Padding(8, 12).Children(func() {
							ui.Column(c).Gap(4).Children(func() {
								ui.Text(c, "SOUL.md 预览").FontSize(11).FontWeight(600).TextColor(t.TextMuted)
								ui.Text(c, preview).FontSize(11.5).TextColor(t.TextMuted).LineHeight(1.45)
							})
						})
					}
				})
			}
		})
	})

	ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		if usableButton(c, btnSecondary, "取消", !st.busy).Clicked() && !st.busy {
			st.open = false
		}
		canNext := !st.busy && st.selected >= 0 && st.selected < len(st.candidates) && strings.TrimSpace(st.name) != "" && strings.TrimSpace(st.id) != ""
		if usableButton(c, btnPrimary, "下一步：检查权限", canNext).Clicked() && canNext {
			s.stageSelectedExternalAgent()
		}
	})
}

func (s *Shell) botImportConfirmBody(c *ui.Context, pal *palette) {
	st := &s.botImport
	pg := *st.confirmPage
	t := c.Theme()
	ui.Column(c).Padding(16, 20, 12).Gap(4).Children(func() {
		ui.Text(c, "加为联系人？").FontSize(17).FontWeight(600)
		if pg.Origin != "" {
			ui.Text(c, "来源："+pg.Origin).FontSize(12).TextColor(t.TextMuted)
		}
	})

	ui.Scroll(c).MaxHeight(440).Children(func() {
		ui.Column(c).Padding(0, 20, 16).Gap(12).Children(func() {
			face := app.Contact{ID: pg.ID, Name: pg.Name, Avatar: pg.Avatar}
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				s.botFace(c, face, 44)
				ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, pg.Name).FontSize(16).FontWeight(650)
					if pg.Signature != "" {
						ui.Text(c, pg.Signature).FontSize(12.5).TextColor(t.TextMuted)
					}
				})
			})
			well(c, pal).Clip().Children(func() {
				ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
					for i, it := range pg.Items {
						ui.Row(c).Key(i).Padding(8, 12).Gap(12).AlignItems(ui.Start).
							BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
							ui.Text(c, it.Label).FontSize(12.5).TextColor(t.TextMuted).Width(120).Shrink(0)
							ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
								ui.Text(c, it.Value).FontSize(12.5).Selectable()
								if it.Tick != "" {
									on := st.confirmTicks[it.Tick]
									ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
										if toggle(c, &on).Changed() {
											if st.confirmTicks == nil {
												st.confirmTicks = map[string]bool{}
											}
											st.confirmTicks[it.Tick] = on
										}
										ui.Text(c, "允许它不问就做").FontSize(12).TextColor(t.TextMuted)
									})
								}
							})
						})
					}
				})
			})
			for _, w := range pg.Check.Warnings {
				ui.Text(c, "注意："+w).FontSize(12).TextColor(pal.waiting)
			}
			for _, e := range pg.Check.Errors {
				ui.Text(c, e).FontSize(12).TextColor(t.Danger)
			}
			if st.confirmErr != "" {
				errorNote(c, st.confirmErr)
			}
		})
	})

	ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		if st.busy {
			ui.Spinner(c)
		}
		if len(st.candidates) > 0 {
			if usableButton(c, btnSecondary, "返回", !st.busy).Clicked() && !st.busy {
				s.discardExternalBotConfirm(false)
			}
		}
		if usableButton(c, btnSecondary, "取消", !st.busy).Clicked() && !st.busy {
			s.discardExternalBotConfirm(true)
		}
		canAdd := !st.busy && pg.Check.OK
		if usableButton(c, btnPrimary, "加为联系人", canAdd).Clicked() && canAdd {
			s.confirmExternalBotImport()
		}
	})
}
