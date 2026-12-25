package shell

import (
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// View builds the window: the sidebar on the window's ground (the system's
// material, Liquid Glass on the Mac and Mica on Windows, or 石 where there
// is none), from the window's top to its bottom, and the page chosen there on
// paper beside it, edge to edge.
func (s *Shell) View(c *ui.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncWindowMaterial(s.settings.Appearance)
	defer s.flushDrafts()
	defer s.emulatorFrame()()
	s.viewing, fadeBlocks = true, nil
	asked := focusInput
	defer func() {
		s.viewing = false
		if focusInput == asked {
			focusInput = nil // its box does not show
		}
	}()
	pal := s.extensionTheme(c)
	s.faces.indexMoodOK = false
	if s.sharedReply == nil || s.sharedReply.Theme != pal.md.Theme {
		s.sharedReply = &markdown.Options{Theme: pal.md.Theme, OnLink: pal.md.OnLink, Code: s.replyBlocks(pal, nil, false)}
	}
	s.sharedReply.Block = pal.md.Block
	pal.reply, pal.voice = s.sharedReply, s
	s.lastDark = c.Theme().Dark
	s.slipTarget = s.firstSlip()
	if s.vault == nil || s.vault.owner != nil {
		s.shortcuts(c)
	} else {
		s.vault.visible = false
	}
	s.voiceFrame(c, s.vault == nil)
	s.slipTarget = s.firstSlip()
	root := ui.Box(c).Fill()
	if !pal.vibrant {
		root.Background(pal.canvas)
	}
	root.Children(func() {
		ui.Column(c).Fill().Children(func() {
			// A page taller than the window scrolls instead of pushing the bar out.
			s.linkPage(ui.Column(c).Grow(1).Basis(0).MinHeight(0)).Children(func() { s.extensionWindow(c, pal) })
		})
		s.linkCard(c, pal)
		s.undoToast(c, pal)
		s.taskAlertToast(c, pal)
		s.voiceToast(c, pal)
		s.planDialog(c, pal)
		s.botImportDialog(c, pal)
		s.paletteView(c, pal)
		s.workspaceFoldersDialog(c, pal)
		s.spaceDialog(c, pal)
		s.worktreeDialog(c, pal)
		s.teamFolderDialog(c, pal)
		s.guidanceOverlays(c, pal)
		s.botManagementDialog(c, pal)
		s.botRemovalDialog(c, pal)
		s.cardViewerDialog(c, pal)
		s.remoteChangeDialog(c, pal)
		s.askDialog(c, pal)
		s.fileDialogs(c, pal)
		// A different conversation must never inherit an unfinished password field.
		if f := s.vault; f != nil && f.owner == nil && !f.visible {
			s.closeVault(false)
		}
	})
}

// window is the sidebar and the chosen page side by side, a hairline between
// them, each as tall as the window: the Mac's own sidebar. The status bar is
// the page's foot.
func (s *Shell) window(c *ui.Context, pal *palette, row ui.Element) {
	if s.page != PageSettings {
		s.fromSettings = s.page
		s.project.leave()
	}
	row.AlignItems(ui.Stretch).Children(func() {
		sum := s.waitingSummary("")
		s.setDockBadge(sum.n, false)
		side := func(key string, w float32) ui.Element {
			return ui.Column(c).Key(key).Width(w).Shrink(0).Background(pal.sidebar).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline)
		}
		pal.headRoom = 0
		switch {
		case s.sidebarShown(c):
			side("sidebar", s.sidebarWidth()).Children(func() { s.sidebar(c, pal, sum) })
		case s.sidebarRailed(c):
			side("rail", railWidth(c)).Children(func() { s.sidebarRail(c, pal, sum) })
			pal.headRoom = max(0, switchLeft(c)+headBtn+8-railWidth(c))
		case s.settingsInFront():
			side("settings-directory", settingsDirW).Children(func() { s.settingsDirectory(c, pal) })
		case c.TitleBar().Left > 0:
			pal.headRoom = c.TitleBar().Left + TrafficLightX
		}
		// The page keeps its place in the tree, and with it its scrolling and
		// the caret, as the sidebar comes and goes.
		ui.Column(c).Key("page").Grow(1).Basis(0).MinWidth(0).Background(pal.content).Children(func() {
			ui.Row(c).Key("sheets").Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() { s.pageInFront(c, pal) })
			s.cliBar(c, pal)
		})
		if s.page != PageSettings {
			// Over both, so that it stands still as the sidebar folds.
			ui.Box(c).Key("side-switch-place").Absolute().Left(switchLeft(c)).Top((barHeight(c) - headBtn) / 2).Children(func() {
				s.sidebarSwitch(c, pal, sum)
			})
		}
	})
}

// pageInFront is the page chosen.
func (s *Shell) pageInFront(c *ui.Context, pal *palette) {
	if g := s.gitReview; g != nil && !s.isRemote() {
		s.onSheet(c, pal, func() { s.gitOverlay(c, pal, g) })
		return
	}
	if d := s.diff; d != nil {
		s.onSheet(c, pal, func() { s.diffOverlay(c, pal, d) })
		return
	}
	if s.gitHistoryCurrent() {
		s.onSheet(c, pal, func() { s.gitHistoryOverlay(c, pal) })
		return
	}
	switch {
	case strings.HasPrefix(s.page, pageWS):
		if v := s.view(strings.TrimPrefix(s.page, pageWS)); v != nil {
			s.workspaceView(c, pal, v)
			return
		}
		s.onSheet(c, pal, func() { s.welcomeView(c) })
	case s.page == PageWaiting:
		s.onSheet(c, pal, func() { s.waitingView(c, pal) })
	case s.page == PageActivity:
		s.onSheet(c, pal, func() { s.activityView(c, pal) })
	case s.page == PageTasks:
		s.onSheet(c, pal, func() { s.tasksView(c, pal) })
	case s.page == pageSkills:
		s.onSheet(c, pal, func() { s.skillsView(c, pal) })
	case s.page == pageMCP:
		s.onSheet(c, pal, func() { s.mcpView(c, pal) })
	case s.page == PageAutomations:
		s.onSheet(c, pal, func() { s.automationsView(c, pal) })
	case s.page == PageIssues:
		s.onSheet(c, pal, func() { s.issuesView(c, pal) })
	case s.page == PageCloister:
		s.onSheet(c, pal, func() { s.cloisterView(c, pal) })
	case s.page == PageArtifacts:
		s.onSheet(c, pal, func() { s.artifactsView(c, pal) })
	case s.page == extensionTools:
		s.onSheet(c, pal, func() { s.extensionToolsView(c, pal) })
	case strings.HasPrefix(s.page, extensionPage):
		s.onSheet(c, pal, func() { s.extensionPanel(c, pal) })
	case strings.HasPrefix(s.page, extensionWeb):
		s.onSheet(c, pal, func() { s.webPageView(c, pal) })
	case s.page == PagePlugins:
		s.onSheet(c, pal, func() { s.pluginsPageView(c, pal) })
	case strings.HasPrefix(s.page, pagePlugin):
		s.onSheet(c, pal, func() { s.pluginView(c, pal, strings.TrimPrefix(s.page, pagePlugin)) })
	case strings.HasPrefix(s.page, pageView):
		plugin, id, _ := strings.Cut(strings.TrimPrefix(s.page, pageView), "#")
		s.onSheet(c, pal, func() { s.pluginPageView(c, pal, plugin, id) })
	case s.page == pageBotImport:
		s.onSheet(c, pal, func() { s.botImportView(c, pal) })
	case strings.HasPrefix(s.page, pageBot):
		s.onSheet(c, pal, func() { s.botView(c, pal) })
	case strings.HasPrefix(s.page, pageRoom):
		s.onSheet(c, pal, func() { s.roomView(c, pal) })
	case strings.HasPrefix(s.page, pageInbox):
		name := strings.TrimPrefix(s.page, pageInbox)
		s.onSheet(c, pal, func() { s.inboxView(c, pal, name) })
	case s.page == "":
		// Alcove is starting: what opens first is not known yet (openFirst).
		s.onSheet(c, pal, func() {
			ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() { ui.Spinner(c) })
		})
	default:
		s.onSheet(c, pal, func() { s.settingsView(c, pal) })
	}
}

// onSheet lays a page on the window's paper, under the window's notice when there is
// one.
func (s *Shell) onSheet(c *ui.Context, pal *palette, page func()) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Clip().Children(func() {
		ui.Column(c).Shrink(0).Padding(0, 0, 0, pal.headRoom).Children(func() {
			s.remoteBanner(c, pal)
			s.noticeBar(c, pal)
			s.statusHookBanner(c, pal)
			s.contextualTipBanner(c, pal)
		})
		page()
	})
}

// noticeBar is the window's one-line notice, an error most often, over the
// page until closed.
func (s *Shell) noticeBar(c *ui.Context, pal *palette) {
	if s.notice == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Padding(8, 12, 8, 16).Gap(8).AlignItems(ui.Center).Background(t.Danger.Alpha(0.08)).BorderWidth(0, 0, 1, 0).BorderColor(t.Danger.Alpha(0.16)).Children(func() {
		ui.Icon(c, icAlert).Size(15, 15).TextColor(t.Danger)
		ui.Text(c, s.notice).FontSize(13).TextColor(t.Danger).Grow(1).Selectable()
		if smallButton(c, btnSecondary, tx("关闭")).Clicked() {
			s.notice = ""
		}
	})
}

// welcomeView is the first page when there is no workspace yet, or while
// the folder of tasks outside a project is being prepared.
func (s *Shell) welcomeView(c *ui.Context) {
	ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if s.preparing {
			emptyState(c, tx("正在准备"), tx("第一次启动要在 ~/Alcove 准备放会话的文件夹，需要一两分钟。"), nil)
			return
		}
		emptyState(c, tx("先添加一个项目"), tx("项目是你电脑上的一个文件夹，Alcove 的任务都在里面执行。"), func() {
			if button(c, btnPrimary, tx("添加项目…")).Clicked() {
				s.createWorkspace()
			}
		})
	})
}

// hostOf is the host of an address, or the address when it has none.
func hostOf(addr string) string {
	if u, err := url.Parse(addr); err == nil && u.Host != "" {
		return u.Host
	}
	return addr
}

// otherSettings is the 通用 settings tab: core preferences up front, with
// assistant identity and advanced/diagnostic options collapsed.
func (s *Shell) otherSettings(c *ui.Context, pal *palette) {
	s.permissionSettings(c, pal)
	s.botMemorySettings(c, pal)
	s.joinOrganizationSettings(c, pal)
	s.foldGroup(c, pal, tx("任务与自动化"), func() {
		s.schedulerSettings(c, pal)
		s.cliSettings(c, pal)
		if s.App != nil {
			s.automationDefaults(c, pal)
		}
		s.projectSecretsSettings(c, pal)
	})
	s.backgroundView(c, pal)
	s.updatesView(c, pal)
	s.foldGroup(c, pal, tx("对话与记录"), func() {
		s.soulFold(c, pal)
		s.voiceSettings(c, pal)
		s.chatLinkSettings(c, pal)
		if s.App != nil && !s.isRemote() {
			s.historySettings(c, pal)
			s.artifactSettings(c, pal)
		}
	})
	s.foldGroup(c, pal, tx("文件与编辑器"), func() {
		s.editorSettings(c, pal)
		s.editorExtraSettings(c, pal)
		s.openWithSettings(c, pal)
	})
	emulator, computer := s.emulatorHere(), s.computerSettingsShown()
	if s.App != nil && (emulator || computer) {
		s.foldGroup(c, pal, tx("模拟器与电脑操作"), func() {
			if emulator {
				s.emulatorSettings(c, pal)
			}
			if computer {
				s.computerSettings(c, pal)
			}
		})
	}
	s.foldGroup(c, pal, tx("维护与帮助"), func() {
		s.guidanceSettings(c, pal)
		s.advancedSettings(c, pal)
		s.uninstallSettings(c, pal)
	})
}

// soulFold is who the main Bot is, on the 通用 page.
func (s *Shell) soulFold(c *ui.Context, pal *palette) {
	soulSummary := tx("内置默认")
	if s.soul.Custom {
		soulSummary = tx("已自定义")
	}
	s.collapsibleGroup(c, pal, "other:soul", s.agentName()+tx(" · 身份与气质"), soulSummary, false, func() {
		s.soulRows(c, pal)
	})
}

// advancedSettings is the proxy, the diagnostics and the default folder.
func (s *Shell) advancedSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	proxySummary := tx("代理：跟随系统")
	switch s.settings.NetworkProxy.Mode {
	case "manual":
		proxySummary = tx("代理：手动")
	case "off":
		proxySummary = tx("代理：关闭")
	}
	s.collapsibleGroup(c, pal, "other:advanced", tx("高级与诊断"), proxySummary, s.diagBusy || s.diagStatus != "" || s.updates.sourceErr != "", func() {
		s.networkProxyRows(c, pal)
		prefRow(c, pal, tx("诊断包"), "", func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if usableButton(c, btnSecondary, tx("导出诊断包…"), !s.diagBusy).Clicked() && !s.diagBusy {
						s.exportDiagnostics()
					}
					if s.diagBusy {
						ui.Spinner(c)
					}
				})
				if s.diagStatus != "" {
					ui.Text(c, s.diagStatus).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
			})
		})
		if def := s.App.DefaultScratchDir(); def != "" {
			prefRow(c, pal, tx("默认文件夹"), "", func() {
				dir := s.settings.ScratchDir
				if dir == "" {
					dir = def
				}
				ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, wsKinds[wsDefault].icon).Size(14, 14).TextColor(t.TextMuted)
						ui.Text(c, shortDir(dir)).FontSize(13).SingleLine().MinWidth(0).Selectable()
					})
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if usableButton(c, btnSecondary, tx("更改…"), !s.scratchBusy).Clicked() && !s.scratchBusy {
							s.pickScratchDir()
						}
						if s.settings.ScratchDir != "" && usableButton(c, btnSecondary, tx("恢复默认"), !s.scratchBusy).Clicked() && !s.scratchBusy {
							s.setScratchDir("")
						}
						if s.scratchBusy {
							ui.Spinner(c)
						}
					})
				})
			})
		}
		s.updateSourceRow(c, pal)
		s.layerRows(c, pal)
	})
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Cut on a rune boundary.
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}
