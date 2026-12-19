package shell

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// CheckEvery is how often Alcove looks for a new version while it runs.
// Every merge to main is a release, so a day is far too long to wait.
const CheckEvery = time.Hour

// checkTick is how often the update loop wakes to see whether CheckEvery has
// passed by the wall clock. A plain time.Ticker runs on the monotonic clock,
// which stops while the Mac sleeps, so a laptop that sleeps between uses
// would only ever check at launch; this also checks soon after a wake.
var checkTick = time.Minute

// RetryAfter is how long Alcove waits to download a new version again after
// a download failed.
var RetryAfter = 30 * time.Minute

// updatesState is the 更新 section of the settings page (A5).
type updatesState struct {
	checking     bool
	gen          int             // counts checks: only the latest one's answer is used
	release      *update.Release // a newer version ready to offer, nil when up to date, delayed or not checked
	delayed      *update.Release // a newer version held back by UpdateDelayDays
	delayedUntil time.Time       // zero when its date is not known
	taken        string          // the delayed version the user took at once
	checked      time.Time
	err          string
	installing   bool
	progress     float64 // 0..1 while installing
	installed    string  // the version installed, waiting for the restart
	source       string  // the 更新源 field being edited
	sourceErr    string
	retrying     bool   // a download is to be tried again after RetryAfter
	manual       bool   // mode is not "auto": nothing downloads by itself
	channel      string // "stable" or "prerelease"
	mode         string // "auto", "notify", or "off"
	delayDays    int    // 0..90 days after release date
	// keepAwake is this device's Settings.KeepAwake, for the menu bar's
	// keeper, which reads it off the UI thread.
	keepAwake atomic.Bool
}

// StartUpdates reads whether to keep awake (ADR 0017), applies the saved update
// source, channel, mode and delay, and checks for a new version now and every
// CheckEvery unless UpdateMode is "off". Call it after Load.
func (s *Shell) StartUpdates(ctx context.Context) {
	st, _ := s.App.Settings()
	s.updates.keepAwake.Store(st.KeepAwake)
	ch := st.EffectiveUpdateChannel()
	// At once, not queued: the first look below reads the mode.
	s.now(func() {
		u := &s.updates
		u.source, u.channel, u.mode, u.delayDays = st.UpdateSource, ch, st.EffectiveUpdateMode(), st.EffectiveUpdateDelayDays()
		u.manual = u.mode != update.ModeAuto
	})
	if s.Updater == nil || !s.Updater.Enabled() {
		return
	}
	if cu, ok := s.Updater.(update.ChannelUpdater); ok {
		cu.SetPrereleases(ch == update.ChannelPrerelease)
	}
	if err := s.Updater.SetSource(st.UpdateSource); err != nil {
		log.Printf("update source %q: %v", st.UpdateSource, err)
	}
	go func() {
		t := time.NewTicker(checkTick)
		defer t.Stop()
		var next time.Time // wall clock: Round(0) drops the monotonic reading
		for {
			if now := time.Now().Round(0); !now.Before(next) {
				next = now.Add(CheckEvery)
				s.mu.Lock()
				off := s.updates.mode == update.ModeOff
				s.mu.Unlock()
				// Off: nothing is asked by itself. Turning checks on again
				// asks at once (setUpdateMode).
				if !off && s.checkUpdates(ctx) != nil {
					// Offline right after a wake, say: try again sooner.
					next = now.Add(RetryAfter)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// checkUpdates asks for a newer version (blocking; the UI calls it in a
// goroutine) with the delay the user set and, in the 自动下载 mode, downloads
// it right away: what is left to the user is the restart.
func (s *Shell) checkUpdates(ctx context.Context) error {
	var gen, days int
	var taken string
	s.now(func() {
		u := &s.updates
		u.gen++
		gen, days, taken = u.gen, u.delayDays, u.taken
		u.checking, u.err = true, ""
	})
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	ready, held, err := s.lookForUpdate(ctx, days)
	if err == nil && held != nil && held.Version == taken {
		// The user took this one already: it is the one to install.
		var rel *update.Release
		if rel, err = s.Updater.Check(ctx); rel != nil {
			ready, held = rel, nil
		}
	}
	if err != nil {
		log.Printf("check for updates: %v", err)
	}
	s.post(func() {
		u := &s.updates
		if u.gen != gen {
			return
		}
		u.checking = false
		if err != nil {
			u.err = tx("检查更新失败：") + describe(err)
			return
		}
		u.checked = s.nowT()
		if u.installing {
			return // the card shows what is being downloaded
		}
		if u.installed != "" && ready != nil && ready.Version != u.installed && !update.Newer(ready.Version, u.installed) {
			// A later version waits for the restart already.
			ready = nil
			if u.release != nil && u.release.Version == u.installed {
				ready = u.release
			}
		}
		u.release, u.delayed, u.delayedUntil = ready, held, time.Time{}
		if held != nil {
			_, u.delayedUntil = update.ReleaseDelayStatus(held, days, u.checked)
		}
		if ready != nil && !u.manual {
			s.autoInstall()
		}
	})
	return err
}

// lookForUpdate returns the version to offer and the one the delay holds
// back.
func (s *Shell) lookForUpdate(ctx context.Context, days int) (ready, held *update.Release, err error) {
	if d, ok := s.Updater.(update.DelayUpdater); ok {
		return d.CheckDelayed(ctx, days)
	}
	rel, err := s.Updater.Check(ctx)
	if err != nil || rel == nil {
		return nil, nil, err
	}
	if ok, _ := update.ReleaseDelayStatus(rel, days, s.nowT()); !ok {
		return nil, rel, nil
	}
	return rel, nil, nil
}

// takeDelayed downloads the version the delay holds back.
func (s *Shell) takeDelayed() {
	u := &s.updates
	if u.delayed == nil || u.installing || u.checking {
		return
	}
	u.taken = u.delayed.Version
	go func() {
		if s.checkUpdates(context.Background()) != nil {
			return
		}
		s.post(func() {
			if u.release != nil && u.release.Version == u.taken {
				s.autoInstall()
			}
		})
	}()
}

// autoInstall downloads the release found, unless it is downloading or
// downloaded already.
func (s *Shell) autoInstall() {
	u := &s.updates
	if u.release != nil && !u.installing && u.installed != u.release.Version {
		s.installUpdate()
	}
}

func (s *Shell) installUpdate() {
	s.updates.installing, s.updates.progress, s.updates.err = true, 0, ""
	version := s.updates.release.Version
	go func() {
		err := s.Updater.Install(context.Background(), func(done, total int64) {
			if total > 0 {
				s.post(func() { s.updates.progress = float64(done) / float64(total) })
			}
		})
		if err != nil {
			log.Printf("install update: %v", err)
		}
		s.post(func() {
			u := &s.updates
			u.installing = false
			if err != nil {
				u.err = tx("下载更新失败：") + describe(err)
				if !u.retrying && !u.manual {
					u.retrying = true
					time.AfterFunc(RetryAfter, func() {
						off := false
						s.now(func() { s.updates.retrying, off = false, s.updates.mode == update.ModeOff })
						if !off {
							s.checkUpdates(context.Background())
						}
					})
				}
				return
			}
			u.installed = version
		})
	}()
}

// KeepAwake reports whether this device keeps from sleeping while tasks
// run (Settings.KeepAwake). Safe from any goroutine.
func (s *Shell) KeepAwake() bool { return s.updates.keepAwake.Load() }

// backgroundView is the 后台运行 section of the settings page (ADR 0017).
func (s *Shell) backgroundView(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, tx("后台运行"), func() {
		prefRow(c, pal, tx("接受派来的任务"), "", func() {
			on := s.deviceSettings().AcceptRemoteTasks
			if toggle(c, &on).Label(tx("接受别的设备派来的任务")).Changed() {
				s.updateDeviceSettings(func(st *app.Settings) { st.AcceptRemoteTasks = on })
			}
		})
		s.mailPref(c, pal)
		prefRow(c, pal, tx("防止睡眠"), "", func() {
			on := s.KeepAwake() || s.cli.cfg.Awake == 1
			if toggle(c, &on).Label(tx("有任务在跑时不睡眠")).Changed() {
				if !on {
					s.selectAwake(0)
				} else {
					s.setKeepAwake(true)
				}
			}
		})
	})
}

// setKeepAwake saves this device's Settings.KeepAwake.
func (s *Shell) setKeepAwake(on bool) {
	s.cacheKeepAwake(on)
	go func() {
		s.settingsSave.Lock()
		err := s.App.SaveKeepAwake(on)
		s.settingsSave.Unlock()
		if err != nil {
			s.post(func() { s.notice = tx("保存设置失败：") + describe(err) })
		}
	}()
}

// Updates are this device's: these save its settings even while the window
// shows another one.

// setUpdateMode saves the 更新方式. ManualUpdates, which earlier versions
// read, follows it.
func (s *Shell) setUpdateMode(mode string) {
	mode = update.NormalizeMode(mode, false)
	u := &s.updates
	wasOff := u.mode == update.ModeOff
	u.mode, u.manual = mode, mode != update.ModeAuto
	s.updateDeviceSettings(func(st *app.Settings) { st.UpdateMode, st.ManualUpdates = mode, mode != update.ModeAuto })
	switch {
	case wasOff && mode != update.ModeOff:
		s.recheckUpdates()
	case mode == update.ModeAuto:
		s.autoInstall()
	}
}

// setUpdateChannel switches between the 稳定版 and 预发布 feeds.
func (s *Shell) setUpdateChannel(ch string) {
	ch = update.NormalizeChannel(ch)
	if s.updates.channel == ch {
		return
	}
	u := &s.updates
	u.channel = ch
	if !u.installing && (u.release == nil || u.release.Version != u.installed) {
		u.release = nil
	}
	u.delayed, u.delayedUntil = nil, time.Time{}
	s.updateDeviceSettings(func(st *app.Settings) { st.UpdateChannel = ch })
	if cu, ok := s.Updater.(update.ChannelUpdater); ok {
		cu.SetPrereleases(ch == update.ChannelPrerelease)
	}
	s.recheckUpdates()
}

// setUpdateDelayDays saves the 更新延迟 and looks again with it.
func (s *Shell) setUpdateDelayDays(days int) {
	days = update.NormalizeDelayDays(days)
	s.updates.delayDays = days
	s.updateDeviceSettings(func(st *app.Settings) { st.UpdateDelayDays = days })
	s.recheckUpdates()
}

func (s *Shell) recheckUpdates() {
	if s.Updater != nil && s.Updater.Enabled() {
		go s.checkUpdates(context.Background())
	}
}

func (s *Shell) saveUpdateSource() {
	src := strings.TrimSpace(s.updates.source)
	go func() {
		err := s.Updater.SetSource(src)
		if err == nil {
			err = s.editLocalSettings(func(st *app.Settings) {
				st.UpdateSource = src
			})
		}
		s.reload()
		s.post(func() {
			s.updates.sourceErr = ""
			if err != nil {
				s.updates.sourceErr = describe(err)
				return
			}
			s.updates.source = src
			s.updates.release = nil
		})
		if err == nil {
			s.checkUpdates(context.Background())
		}
	}()
}

// updatesView is the 更新 section of the settings page.
func (s *Shell) updatesView(c *ui.Context, pal *palette) {
	t := c.Theme()
	u := &s.updates
	version := s.Version
	if version == "" {
		version = tx("开发版")
	}
	canUpdate := s.Updater != nil && s.Updater.Enabled()
	settingsGroup(c, pal, tx("更新"), func() {
		if !canUpdate {
			prefRow(c, pal, tx("当前版本"), "", func() {
				ui.Text(c, version).FontSize(13).FontWeight(500)
			})
		} else {
			prefRow(c, pal, tx("当前版本"), "", func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, version).FontSize(13).FontWeight(500)
						switch {
						case u.release != nil:
							ui.Text(c, tx("有新版本 ")+u.release.Version).FontSize(12).TextColor(t.Accent)
						case u.delayed != nil:
							ui.Text(c, fmt.Sprintf(tx("新版本 %s 还在延迟期"), u.delayed.Version)).FontSize(12).TextColor(t.TextMuted)
						case !u.checked.IsZero():
							ui.Text(c, tx("已是最新")).FontSize(12).TextColor(t.TextMuted)
						}
					})
					if u.checking {
						ui.Spinner(c)
					}
					busy := u.checking || u.installing
					if usableButton(c, btnSecondary, tx("检查更新"), !busy).Clicked() && !busy {
						go s.checkUpdates(context.Background())
					}
				})
			})
			if d := u.delayed; d != nil {
				ui.Row(c).Gap(8).Padding(12, 0).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					line := fmt.Sprintf(tx("Alcove %s 没有写明发布日期，不会自动提供。"), d.Version)
					if !u.delayedUntil.IsZero() {
						line = fmt.Sprintf(tx("Alcove %s 已经发布，按你设的延迟，%s 起提供。"), d.Version, u.delayedUntil.Local().Format("2006-01-02"))
					}
					ui.Text(c, line).FontSize(12.5).TextColor(t.TextMuted).Grow(1).MinWidth(0)
					busy := u.checking || u.installing
					if smallUsableButton(c, btnSecondary, tx("立即下载"), !busy).Clicked() {
						s.takeDelayed()
					}
				})
			}
			if r := u.release; r != nil {
				ui.Column(c).Gap(8).Padding(12, 0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					title := "Alcove " + r.Version
					if !r.Date.IsZero() {
						title += " · " + r.Date.Format("2006-01-02")
					}
					ui.Text(c, title).FontWeight(600)
					if strings.TrimSpace(r.Notes) != "" {
						markdown.View(c, r.Notes, pal.md)
					}
					switch {
					case u.installed == r.Version:
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx("已下载好，重启后生效。")).Grow(1)
							if button(c, btnPrimary, tx("重启更新")).Clicked() {
								s.Updater.Relaunch()
							}
						})
					case u.installing:
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c)
							ui.Text(c, fmt.Sprintf(tx("正在下载 %d%%"), int(u.progress*100)))
						})
					default:
						// Downloads start on their own in the 自动下载 mode;
						// then, or after one failed, the user starts it here.
						label := tx("下载")
						if u.err != "" {
							label = tx("重新下载")
						}
						ui.Row(c).Children(func() {
							if button(c, btnPrimary, label).Clicked() {
								s.installUpdate()
							}
						})
					}
				})
			}
			if u.err != "" {
				ui.Text(c, u.err).FontSize(12.5).TextColor(t.Danger).Selectable().Padding(8, 0)
			}
		}

		if canUpdate {
			s.updatePolicyRows(c, pal)
		}
	})
}

func updateDelayLabel(days int) string {
	if days <= 0 {
		return tx("不延迟")
	}
	return fmt.Sprintf(tx("%d 天"), days)
}

func (s *Shell) updatePolicyRows(c *ui.Context, pal *palette) {
	st := s.deviceSettings()
	mode := st.EffectiveUpdateMode()

	prefRow(c, pal, tx("更新渠道"), "", func() {
		cur := 0
		if st.EffectiveUpdateChannel() == update.ChannelPrerelease {
			cur = 1
		}
		if segmentPick(c, pal, "update-channel", tx("更新渠道"), &cur, tx("稳定版"), tx("预发布")) {
			s.setUpdateChannel([]string{update.ChannelStable, update.ChannelPrerelease}[cur])
		}
	})

	modes := []string{update.ModeAuto, update.ModeNotify, update.ModeOff}
	hint := map[string]string{
		update.ModeAuto:   tx("在后台检查并下载，重启后生效"),
		update.ModeNotify: tx("在后台检查，有新版本时在侧栏提示"),
		update.ModeOff:    tx("不在后台检查，随时可以手动检查"),
	}[mode]
	prefRow(c, pal, tx("更新方式"), hint, func() {
		cur := max(slices.Index(modes, mode), 0)
		if segmentPick(c, pal, "update-mode", tx("更新方式"), &cur, tx("自动下载"), tx("仅提示"), tx("未开启")) {
			s.setUpdateMode(modes[cur])
		}
	})

	if mode == update.ModeOff {
		return
	}
	delayHint := ""
	if st.UpdateSource != "" {
		delayHint = tx("镜像上只有最新一版，发版频繁时可能一直等不满，要用就点「立即下载」")
	}
	prefRow(c, pal, tx("更新延迟"), delayHint, func() {
		days := st.EffectiveUpdateDelayDays()
		opts := slices.Clone(update.DelayDayOptions)
		if !slices.Contains(opts, days) {
			opts = append(opts, days) // written into the settings by hand
			slices.Sort(opts)
		}
		labels := make([]string, len(opts))
		for i, d := range opts {
			labels[i] = updateDelayLabel(d)
		}
		pick := updateDelayLabel(days)
		if ui.Select(c, &pick, labels).Label(tx("更新延迟")).Width(160).Changed() {
			s.setUpdateDelayDays(opts[slices.Index(labels, pick)])
		}
	})
}

func (s *Shell) updateSourceRow(c *ui.Context, pal *palette) {
	if s.Updater == nil || !s.Updater.Enabled() {
		return
	}
	t := c.Theme()
	u := &s.updates
	prefRow(c, pal, tx("更新源"), "", func() {
		ui.Column(c).Gap(4).Shrink(1).MinWidth(0).AlignItems(ui.End).Children(func() {
			ui.Row(c).MaxWidthPercent(100).Gap(8).Children(func() {
				in := textField(c, pal, &u.source, btnM, true).Placeholder("https://…").Width(prefFieldW).Shrink(1).MinWidth(0)
				changed := strings.TrimSpace(u.source) != s.settings.UpdateSource
				if (usableButton(c, btnSecondary, tx("保存"), changed).Clicked() || in.Submitted()) && changed {
					s.saveUpdateSource()
				}
			})
			if u.sourceErr != "" {
				ui.Text(c, u.sourceErr).FontSize(12).TextColor(t.Danger)
			}
		})
	})
}

// updateReady is the version downloaded and waiting for a restart, "" when
// there is none.
func (s *Shell) updateReady() string {
	if s.Updater == nil {
		return ""
	}
	return s.updates.installed
}

// relaunchButton is the sidebar's button for a downloaded update: shown only
// once there is one, it restarts Alcove into it. Quitting asks first when
// terminal sessions are running, as any quit does.
func (s *Shell) relaunchButton(c *ui.Context) {
	v := s.updateReady()
	if v == "" {
		s.newVersionButton(c)
		return
	}
	ui.Row(c).Padding(2, 0, 4).Children(func() {
		if button(c, btnPrimary, tx("重启更新到 ")+v).Key("relaunch-update").Grow(1).Tooltip("Alcove " + v + tx(" 已下载好，重启后生效")).Clicked() {
			s.Updater.Relaunch()
		}
	})
}

// newVersionButton says in the sidebar that there is a new version nobody
// downloads: the 仅提示 mode.
func (s *Shell) newVersionButton(c *ui.Context) {
	u := &s.updates
	if s.Updater == nil || u.mode != update.ModeNotify || u.release == nil || u.installing {
		return
	}
	ui.Row(c).Padding(2, 0, 4).Children(func() {
		if button(c, btnSecondary, tx("有新版本 ")+u.release.Version).Key("new-version").Grow(1).Clicked() {
			s.page, s.prefs.tab = PageSettings, tabOther
		}
	})
}
