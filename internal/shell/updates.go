package shell

import (
	"context"
	"fmt"
	"log"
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
	release      *update.Release // a newer version ready to offer, nil when up to date, delayed or not checked
	delayed      *update.Release // a newer version held back by UpdateDelayDays
	delayedUntil time.Time
	checked      time.Time
	err          string
	installing   bool
	progress     float64 // 0..1 while installing
	installed    string  // the version installed, waiting for the restart
	source       string  // the 更新源 field being edited
	sourceErr    string
	retrying     bool   // a download is to be tried again after RetryAfter
	manual       bool   // 自动下载更新 is off (mode != auto)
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
	mode := st.EffectiveUpdateMode()
	delay := st.EffectiveUpdateDelayDays()
	s.post(func() {
		s.updates.source = st.UpdateSource
		s.updates.channel = ch
		s.updates.mode = mode
		s.updates.manual = mode != update.ModeAuto
		s.updates.delayDays = delay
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
				curMode := s.updates.mode
				s.mu.Unlock()
				if curMode == update.ModeOff {
					// Background checks are paused; still wake periodically in case the user turns them back on.
				} else if err := s.checkUpdates(ctx); err != nil {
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
// goroutine) and applies the configured delay and download mode.
func (s *Shell) checkUpdates(ctx context.Context) error {
	s.post(func() { s.updates.checking, s.updates.err = true, "" })
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	rel, err := s.Updater.Check(ctx)
	cancel()
	if err != nil {
		log.Printf("check for updates: %v", err)
	}
	s.post(func() {
		u := &s.updates
		u.checking = false
		if err != nil {
			u.err = "检查更新失败：" + describe(err)
			return
		}
		now := s.nowT()
		u.checked = now
		u.applyRelease(rel, now)
		if u.release != nil && !u.manual {
			s.autoInstall()
		}
	})
	return err
}

func (u *updatesState) applyRelease(rel *update.Release, now time.Time) {
	if rel == nil {
		u.release, u.delayed, u.delayedUntil = nil, nil, time.Time{}
		return
	}
	ready, availAt := update.ReleaseDelayStatus(rel, u.delayDays, now)
	if !ready {
		u.release = nil
		u.delayed = rel
		u.delayedUntil = availAt
		return
	}
	u.release = rel
	u.delayed = nil
	u.delayedUntil = time.Time{}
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
				u.err = "下载更新失败：" + describe(err)
				if !u.retrying && !u.manual {
					u.retrying = true
					time.AfterFunc(RetryAfter, func() {
						s.post(func() { s.updates.retrying = false })
						s.checkUpdates(context.Background())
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
	settingsGroup(c, pal, "后台运行", func() {
		prefRow(c, pal, "接受派来的任务", "", func() {
			on := s.settings.AcceptRemoteTasks
			if toggle(c, &on).Label("接受别的设备派来的任务").Changed() {
				s.settings.AcceptRemoteTasks = on
				go func() {
					st, err := s.App.Settings()
					if err == nil {
						st.AcceptRemoteTasks = on
						err = s.App.SaveSettings(st)
					}
					if err != nil {
						s.post(func() { s.notice = "保存设置失败：" + describe(err) })
					}
				}()
			}
		})
		prefRow(c, pal, "防止睡眠", "", func() {
			on := s.updates.keepAwake.Load()
			if toggle(c, &on).Label("有任务在跑时不睡眠").Changed() {
				s.setKeepAwake(on)
			}
		})
	})
}

// setKeepAwake saves this device's Settings.KeepAwake.
func (s *Shell) setKeepAwake(on bool) {
	s.updates.keepAwake.Store(on)
	go func() {
		st, err := s.App.Settings()
		if err == nil {
			st.KeepAwake = on
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.notice = "保存设置失败：" + describe(err) })
		}
	}()
}

// setUpdateMode saves this device's automatic update mode ("auto", "notify", "off")
// and keeps the legacy ManualUpdates boolean aligned.
func (s *Shell) setUpdateMode(mode string) {
	mode = update.NormalizeMode(mode, false)
	manual := mode != update.ModeAuto
	s.updates.mode = mode
	s.updates.manual = manual
	if s.isRemote() {
		if s.remote.local != nil {
			s.remote.local.settings.UpdateMode = mode
			s.remote.local.settings.ManualUpdates = manual
		}
	} else {
		s.settings.UpdateMode = mode
		s.settings.ManualUpdates = manual
	}
	if mode == update.ModeAuto {
		s.autoInstall()
	}
	go func() {
		st, err := s.App.Settings()
		if err == nil {
			st.UpdateMode = mode
			st.ManualUpdates = manual
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.updates.err = "保存设置失败：" + describe(err) })
		}
	}()
}

// setUpdateChannel switches between stable and prerelease update feeds.
func (s *Shell) setUpdateChannel(ch string) {
	ch = update.NormalizeChannel(ch)
	if s.updates.channel == ch {
		return
	}
	s.updates.channel = ch
	s.updates.release, s.updates.delayed, s.updates.delayedUntil = nil, nil, time.Time{}
	if s.isRemote() {
		if s.remote.local != nil {
			s.remote.local.settings.UpdateChannel = ch
		}
	} else {
		s.settings.UpdateChannel = ch
	}
	go func() {
		if cu, ok := s.Updater.(update.ChannelUpdater); ok {
			cu.SetPrereleases(ch == update.ChannelPrerelease)
		}
		st, err := s.App.Settings()
		if err == nil {
			st.UpdateChannel = ch
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.updates.err = "保存设置失败：" + describe(err) })
			return
		}
		if s.Updater != nil && s.Updater.Enabled() {
			_ = s.checkUpdates(context.Background())
		}
	}()
}

// setUpdateDelayDays persists the update delay policy and immediately re-evaluates
// any known release against the new delay.
func (s *Shell) setUpdateDelayDays(days int) {
	days = update.NormalizeDelayDays(days)
	s.updates.delayDays = days
	if s.isRemote() {
		if s.remote.local != nil {
			s.remote.local.settings.UpdateDelayDays = days
		}
	} else {
		s.settings.UpdateDelayDays = days
	}
	known := s.updates.release
	if known == nil {
		known = s.updates.delayed
	}
	if known != nil {
		s.updates.applyRelease(known, s.nowT())
		if s.updates.release != nil && !s.updates.manual {
			s.autoInstall()
		}
	}
	go func() {
		st, err := s.App.Settings()
		if err == nil {
			st.UpdateDelayDays = days
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.updates.err = "保存设置失败：" + describe(err) })
		}
	}()
}

// setAutoDownload turns 自动下载更新 on or off (kept for internal callers).
func (s *Shell) setAutoDownload(on bool) {
	if on {
		s.setUpdateMode(update.ModeAuto)
	} else {
		s.setUpdateMode(update.ModeNotify)
	}
}

func (s *Shell) saveUpdateSource() {
	src := strings.TrimSpace(s.updates.source)
	go func() {
		err := s.Updater.SetSource(src)
		if err == nil {
			var st app.Settings
			if st, err = s.App.Settings(); err == nil {
				st.UpdateSource = src
				err = s.App.SaveSettings(st)
			}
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
		version = "开发版"
	}
	canUpdate := s.Updater != nil && s.Updater.Enabled()
	settingsGroup(c, pal, "更新", func() {
		if !canUpdate {
			prefRow(c, pal, "当前版本", "", func() {
				ui.Text(c, version).FontSize(13).FontWeight(500)
			})
		} else {
			prefRow(c, pal, "当前版本", "", func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, version).FontSize(13).FontWeight(500)
						switch {
						case u.release != nil:
							ui.Text(c, "有新版本 "+u.release.Version).FontSize(12).TextColor(t.Accent)
						case u.delayed != nil:
							ui.Text(c, fmt.Sprintf("新版本 %s 延迟至 %s", u.delayed.Version, u.delayedUntil.Local().Format("2006-01-02"))).FontSize(12).TextColor(t.TextMuted)
						case !u.checked.IsZero():
							ui.Text(c, "已是最新").FontSize(12).TextColor(t.TextMuted)
						}
					})
					if u.checking {
						ui.Spinner(c)
					}
					busy := u.checking || u.installing
					if usableButton(c, btnSecondary, "检查更新", !busy).Clicked() && !busy {
						go s.checkUpdates(context.Background())
					}
				})
			})
			if d := u.delayed; d != nil {
				ui.Row(c).Gap(8).Padding(12, 16).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					ui.Text(c, fmt.Sprintf("Alcove %s 已发布，按延迟设置将在 %s 提供更新。", d.Version, u.delayedUntil.Local().Format("2006-01-02"))).
						FontSize(12.5).TextColor(t.TextMuted).Grow(1)
					if smallButton(c, btnSecondary, "立即下载").Clicked() {
						u.release = d
						u.delayed = nil
						u.delayedUntil = time.Time{}
						s.installUpdate()
					}
				})
			}
			if r := u.release; r != nil {
				ui.Column(c).Gap(8).Padding(12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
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
							ui.Text(c, "已下载好，重启后生效。").Grow(1)
							if button(c, btnPrimary, "重启更新").Clicked() {
								s.Updater.Relaunch()
							}
						})
					case u.installing:
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c)
							ui.Text(c, fmt.Sprintf("正在下载 %d%%", int(u.progress*100)))
						})
					default:
						// Downloads start on their own unless 自动下载 is off;
						// then, or after one failed, the user starts it here.
						label := "下载"
						if u.err != "" {
							label = "重新下载"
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
				ui.Text(c, u.err).FontSize(12.5).TextColor(t.Danger).Selectable().Padding(8, 16)
			}
		}

		if canUpdate {
			s.updatePolicyRows(c, pal)
		}
	})
}

func formatUpdateDelayOption(days int) string {
	if days <= 0 {
		return "不延迟"
	}
	return fmt.Sprintf("延迟 %d 天", days)
}

func parseUpdateDelayOption(label string) int {
	for _, d := range update.DelayDayOptions {
		if formatUpdateDelayOption(d) == label {
			return d
		}
	}
	return 0
}

func (s *Shell) updatePolicyRows(c *ui.Context, pal *palette) {
	u := &s.updates
	ch := u.channel
	if ch == "" {
		ch = s.settings.EffectiveUpdateChannel()
	}
	mode := u.mode
	if mode == "" {
		mode = s.settings.EffectiveUpdateMode()
	}
	delay := u.delayDays
	if delay == 0 && s.settings.UpdateDelayDays != 0 {
		delay = s.settings.EffectiveUpdateDelayDays()
	}

	prefRow(c, pal, "更新渠道", "预发布版包含抢先特性，稳定性略低于稳定版", func() {
		chCur := 0
		if ch == update.ChannelPrerelease {
			chCur = 1
		}
		if segmentPick(c, pal, "update-channel", "更新渠道", &chCur, "稳定版", "预发布") {
			if chCur == 1 {
				s.setUpdateChannel(update.ChannelPrerelease)
			} else {
				s.setUpdateChannel(update.ChannelStable)
			}
		}
	})

	prefRow(c, pal, "更新方式", "控制自动检查与后台下载行为", func() {
		modeCur := 0
		switch mode {
		case update.ModeNotify:
			modeCur = 1
		case update.ModeOff:
			modeCur = 2
		default:
			modeCur = 0
		}
		if segmentPick(c, pal, "update-mode", "更新方式", &modeCur, "自动下载", "仅提示", "关闭") {
			switch modeCur {
			case 1:
				s.setUpdateMode(update.ModeNotify)
			case 2:
				s.setUpdateMode(update.ModeOff)
			default:
				s.setUpdateMode(update.ModeAuto)
			}
		}
	})

	if mode != update.ModeOff {
		prefRow(c, pal, "更新延迟", "新版本发布满指定天数后再推送", func() {
			opts := make([]string, len(update.DelayDayOptions))
			for i, d := range update.DelayDayOptions {
				opts[i] = formatUpdateDelayOption(d)
			}
			pick := formatUpdateDelayOption(delay)
			if ui.Select(c, &pick, opts).Label("更新延迟").Width(160).Changed() {
				s.setUpdateDelayDays(parseUpdateDelayOption(pick))
			}
		})
	}
}

func (s *Shell) updateSourceRow(c *ui.Context, pal *palette) {
	if s.Updater == nil || !s.Updater.Enabled() {
		return
	}
	t := c.Theme()
	u := &s.updates
	prefRow(c, pal, "更新源", "", func() {
		ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).Children(func() {
				in := textField(c, pal, &u.source, btnM, true).Placeholder("https://…").Grow(1)
				changed := strings.TrimSpace(u.source) != s.settings.UpdateSource
				if (usableButton(c, btnSecondary, "保存", changed).Clicked() || in.Submitted()) && changed {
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
		return
	}
	ui.Row(c).Padding(2, 0, 4).Children(func() {
		if button(c, btnPrimary, "重启更新到 "+v).Key("relaunch-update").Grow(1).Tooltip("Alcove " + v + " 已下载好，重启后生效").Clicked() {
			s.Updater.Relaunch()
		}
	})
}
