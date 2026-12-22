package shell

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

const (
	usageTasks = iota
	usageAccounts
	usageCosts
	usageProcesses
	usageBar
)

type cliStatus struct {
	cfg                                  cliusage.Config
	page, group, limit                   int
	confirm                              string
	saving, refreshing                   bool
	addProvider, label, token, accountID string
	renaming, renameText                 string
	updating                             string // account whose token is being replaced
	login                                *cliLoginUI
	readings                             map[string]cliusage.Reading
	nextQuery                            time.Time
	quotaWake                            *time.Timer
	recoveries                           map[*taskView]*quotaRetry
	report                               cliusage.Report
	prices                               cliusage.Prices
	scanned, scanning                    bool
	priceModel                           string
	priceFields                          [5]string
	processes                            []app.RuntimeUsage
	termSamples                          map[string]app.Sample
	sampling                             bool
	sampled                              time.Time
}

func (s *Shell) loadCLI() {
	if s.App == nil || s.App.CLI == nil {
		return
	}
	cfg, err := s.App.CLI.Read()
	if err != nil {
		s.notice = tx("读取用量设置失败：") + describe(err)
		return
	}
	s.cli.cfg = cfg
	s.App.Power.Set(cfg.Awake == 1)
}

func (s *Shell) cliChange(change func() error) {
	s.cliChangeWith("", change)
}

func (s *Shell) cliChangeWith(done string, change func() error) {
	u := &s.cli
	if u.saving {
		return
	}
	u.saving = true
	u.confirm = ""
	go func() {
		err := change()
		cfg, readErr := s.App.CLI.Read()
		s.post(func() {
			u.saving = false
			// New opaque tokens leave the metadata as it was.
			refresh := done != "" && err == nil || !slices.Equal(u.cfg.Accounts, cfg.Accounts) || !maps.Equal(u.cfg.Active, cfg.Active) || u.cfg.AutoSwitch != cfg.AutoSwitch
			if readErr == nil {
				u.cfg = cfg
				if !s.quitting.Load() {
					s.App.Power.Set(cfg.Awake == 1)
				}
			}
			if err == nil {
				err = readErr
			}
			if err != nil {
				s.notice = tx("用量设置未更新：") + describe(err)
				return
			}
			if done != "" {
				s.notice = done
			}
			if refresh {
				u.nextQuery = time.Time{}
				s.checkQuota()
			} else if !u.refreshing {
				s.withLocalState(s.resolveQuota)
			}
		})
	}()
}

func (s *Shell) saveCLI(p cliusage.Config) {
	p.Hidden = maps.Clone(p.Hidden)
	s.cliChange(func() error { return s.App.CLI.Preferences(p) })
}

func (s *Shell) cliOpen(page int) {
	s.page, s.prefs.tab, s.cli.page = PageSettings, tabUsage, page
	s.cli.confirm = ""
}

func (s *Shell) usageTabs(c *ui.Context, pal *palette) bool {
	u := &s.cli
	if s.App == nil || s.App.CLI == nil {
		return false
	}
	// Where the tabs take two lines the button stays by the first, rather than
	// between them.
	ui.Row(c).Gap(16).AlignItems(ui.Start).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(24).Wrap().FocusGroup(ui.Horizontal).Children(func() {
			for i, label := range []string{"任务用量", "账号与额度", "CLI 费用", "资源管理器", "状态栏"} {
				if viewTab(c, pal, "cli-page-"+label, tx(label), u.page == i) {
					s.cliOpen(i)
				}
			}
		})
		if u.page == usageAccounts && smallUsableButton(c, btnSecondary, tx("刷新额度"), !u.refreshing).Margin(4, 0, 0).Clicked() {
			u.nextQuery = time.Time{}
			s.checkQuota()
		}
	})
	switch u.page {
	case usageAccounts:
		s.accountPage(c, pal)
	case usageCosts:
		s.costPage(c, pal)
	case usageProcesses:
		s.processPage(c, pal)
	case usageBar:
		s.barPage(c, pal)
	default:
		return false
	}
	return true
}

var barItems = []string{"额度", "端口", "远程", "任务数", "防睡眠"}

func (s *Shell) barPage(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, tx("底部状态栏"), func() {
		for _, label := range barItems {
			prefRow(c, pal, tx(label), "", func() {
				cfg := s.cli.cfg
				on := !cfg.Hidden[label]
				if toggle(c, &on).Label(fmt.Sprintf(tx("显示%s"), tx(label))).Disabled(s.cli.saving).Changed() {
					cfg.Hidden = maps.Clone(cfg.Hidden)
					if cfg.Hidden == nil {
						cfg.Hidden = map[string]bool{}
					}
					cfg.Hidden[label] = !on
					s.saveCLI(cfg)
				}
			})
		}
	})
	if !s.isRemote() {
		settingsGroup(c, pal, tx("提示缓存"), func() { s.cacheTimerRow(c, pal) })
	}
	settingsGroup(c, pal, tx("本机防睡眠"), func() {
		prefRow(c, pal, tx("防睡眠"), "", func() {
			cur := s.awakeMode()
			if segmentPick(c, pal, "cli-sleep", tx("防睡眠"), &cur, tx("未开启"), tx("任务运行时"), tx("始终")) {
				s.selectAwake(cur)
			}
		})
	})
}

func (s *Shell) awakeMode() int {
	if s.cli.cfg.Awake == 1 {
		return 2
	}
	if s.KeepAwake() {
		return 1
	}
	return 0
}
func (s *Shell) selectAwake(mode int) {
	if s.cli.saving {
		return
	}
	cfg := s.cli.cfg
	if mode == 2 {
		cfg.Awake = 1
	} else {
		cfg.Awake = 0
		if s.KeepAwake() != (mode == 1) {
			s.setKeepAwake(mode == 1)
		}
	}
	if cfg.Awake != s.cli.cfg.Awake {
		s.saveCLI(cfg)
	}
}

func (s *Shell) cliBar(c *ui.Context, pal *palette) {
	if s.App == nil || s.App.CLI == nil {
		return
	}
	u := &s.cli
	accounts := s.page == PageSettings && s.prefs.tab == tabUsage && u.page == usageAccounts
	if !accounts {
		u.token = ""
		u.addProvider, u.updating = "", ""
		u.renaming, u.renameText = "", ""
	}
	hidden := u.cfg.Hidden
	// Nobody looks at the quota once it is hidden: reading the machine's
	// login for it every few minutes must stop too.
	if !hidden["额度"] || accounts || u.cfg.AutoSwitch || len(u.recoveries) > 0 {
		s.checkQuota()
	}
	var ports []string
	if !hidden["端口"] && s.StatusPorts != nil {
		ports = s.StatusPorts()
	}
	cache, caching := s.cacheBarLabel()
	if hidden["额度"] && hidden["任务数"] && hidden["远程"] && hidden["防睡眠"] && len(ports) == 0 && !caching {
		return
	}
	ui.Row(c).Key("status-bar").Height(footH).Shrink(0).Padding(0, 12).Gap(4).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		if !hidden["额度"] {
			label, tip := s.quotaSummary()
			if smallButton(c, btnGhost, label).Label(tx("账号与额度")).Tooltip(tip).Clicked() {
				s.cliOpen(usageAccounts)
			}
		}
		if len(ports) > 0 {
			ui.Text(c, txn("端口 %d", len(ports))).FontSize(12).TextColor(pal.subtle).Tooltip(strings.Join(ports, "\n"))
		}
		if caching {
			ui.Text(c, cache).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).Tooltip(tx("Claude 的提示缓存还能用多久，过期后下一条消息会多用额度"))
			if left, _ := s.cacheLeft(); left > 0 {
				c.After(time.Second)
			}
		}
		ui.Spacer(c)
		// The sidebar's foot names this device already: the bar speaks up
		// only when the window shows another one.
		if !hidden["远程"] && s.isRemote() {
			label := fmt.Sprintf(tx("远程 · %s"), s.remote.activeName)
			if smallButton(c, btnGhost, label).MaxWidth(144).Tooltip(tx("设备与远程连接")).Clicked() {
				s.page, s.prefs.tab = PageSettings, tabDevices
			}
		}
		if !hidden["任务数"] {
			n := 0
			s.withLocalState(func() {
				for _, v := range s.views {
					for _, tk := range v.tasks {
						if tk.starting || tk.term != nil && tk.term.term != nil || tk.session != nil && tk.session.Running() {
							n++
						}
					}
				}
			})
			if n > 0 && smallButton(c, btnGhost, txn("任务 %d", n)).Tooltip(tx("本机运行中的任务和终端 · 打开资源管理器")).Clicked() {
				s.cliOpen(usageProcesses)
			}
		}
		if !hidden["防睡眠"] {
			mode := s.awakeMode()
			smallButton(c, btnGhost, []string{tx("防睡眠关"), tx("防睡眠自动"), tx("防睡眠开")}[mode]).Tooltip(tx("本机防睡眠")).PopoverMenuButton(func(m *ui.Menu) {
				for i, label := range []string{"关闭", "仅任务运行时", "始终防睡眠"} {
					if m.Item(tx(label)).Radio(mode == i).Chosen() {
						s.selectAwake(i)
					}
				}
			})
		}
	})
}

func quotaPeak(r cliusage.Reading) (float64, bool) {
	peak := -1.0
	for _, w := range r.Windows {
		if !w.Scoped {
			peak = max(peak, w.Used)
		}
	}
	return peak, peak >= 0
}

func (s *Shell) quotaSummary() (string, string) {
	var labels, tips []string
	for _, provider := range []string{cliusage.Claude, cliusage.Codex} {
		labelName := tx("跟随本机")
		var r cliusage.Reading
		a, ok := s.cli.cfg.Find(provider, s.cli.cfg.Active[provider])
		if ok {
			labelName = a.Label
			r = s.cli.readings[a.ID]
		} else {
			sys := cliusage.SystemAccount(provider)
			r, ok = s.cli.readings[sys.ID]
			if !ok {
				continue
			}
		}
		peak, hasPeak := quotaPeak(r)
		label := provider + " —"
		if hasPeak {
			label = fmt.Sprintf("%s %.0f%%", provider, peak)
			if s.deviceSettings().Interface.UsageLeft {
				label = fmt.Sprintf(tx("%s 剩 %.0f%%"), provider, max(0, 100-peak))
			}
		}
		labels = append(labels, label)
		tips = append(tips, provider+" · "+labelName+"\n"+s.quotaText(r))
	}
	for _, a := range s.cli.cfg.Accounts {
		if a.Provider == cliusage.Claude || a.Provider == cliusage.Codex {
			continue
		}
		tips = append(tips, a.Provider+" · "+a.Label+"\n"+s.quotaText(s.cli.readings[a.ID]))
	}
	if len(labels) == 0 && len(tips) > 0 {
		labels = append(labels, tx("额度"))
	}
	if len(labels) == 0 {
		return tx("额度"), tx("管理本机 Claude 和 Codex 账号")
	}
	return strings.Join(labels, "  "), strings.Join(tips, "\n")
}

// Other settings pages save the cached settings as a whole.
func (s *Shell) cacheKeepAwake(on bool) {
	s.updates.keepAwake.Store(on)
	if !s.isRemote() {
		s.settings.KeepAwake = on
	} else if s.remote.local != nil {
		s.remote.local.settings.KeepAwake = on
	}
}
