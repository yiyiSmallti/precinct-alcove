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
	checking   bool
	release    *update.Release // a newer version, nil when up to date or not checked
	checked    time.Time
	err        string
	installing bool
	progress   float64 // 0..1 while installing
	installed  string  // the version installed, waiting for the restart
	source     string  // the 更新源 field being edited
	sourceErr  string
	retrying   bool // a download is to be tried again after RetryAfter
	manual     bool // 自动下载更新 is off (this device's Settings.ManualUpdates)
	// keepAwake is this device's Settings.KeepAwake, for the menu bar's
	// keeper, which reads it off the UI thread.
	keepAwake atomic.Bool
}

// StartUpdates reads whether to keep awake (ADR 0017), applies the saved update source and checks for a new version
// now and every CheckEvery; call it after Load. It does nothing in builds
// that cannot update themselves.
func (s *Shell) StartUpdates(ctx context.Context) {
	st, _ := s.App.Settings()
	s.updates.keepAwake.Store(st.KeepAwake)
	if s.Updater == nil || !s.Updater.Enabled() {
		return
	}
	if err := s.Updater.SetSource(st.UpdateSource); err != nil {
		log.Printf("update source %q: %v", st.UpdateSource, err)
	}
	s.post(func() { s.updates.source, s.updates.manual = st.UpdateSource, st.ManualUpdates })
	go func() {
		t := time.NewTicker(checkTick)
		defer t.Stop()
		var next time.Time // wall clock: Round(0) drops the monotonic reading
		for {
			if now := time.Now().Round(0); !now.Before(next) {
				next = now.Add(CheckEvery)
				if err := s.checkUpdates(ctx); err != nil {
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
// goroutine) and, unless the 自动下载更新 setting is off, downloads it
// right away: what is left to the user is the restart, from the sidebar or
// the 更新 settings.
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
			u.err = tx("检查更新失败：") + describe(err)
			return
		}
		u.release, u.checked = rel, time.Now()
		if rel != nil && !u.manual {
			s.autoInstall()
		}
	})
	return err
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
	settingsGroup(c, pal, tx("后台运行"), func() {
		prefRow(c, pal, tx("接受派来的任务"), "", func() {
			on := s.settings.AcceptRemoteTasks
			if toggle(c, &on).Label(tx("接受别的设备派来的任务")).Changed() {
				s.settings.AcceptRemoteTasks = on
				go func() {
					st, err := s.App.Settings()
					if err == nil {
						st.AcceptRemoteTasks = on
						err = s.App.SaveSettings(st)
					}
					if err != nil {
						s.post(func() { s.notice = tx("保存设置失败：") + describe(err) })
					}
				}()
			}
		})
		prefRow(c, pal, tx("防止睡眠"), "", func() {
			on := s.updates.keepAwake.Load()
			if toggle(c, &on).Label(tx("有任务在跑时不睡眠")).Changed() {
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
			s.post(func() { s.notice = tx("保存设置失败：") + describe(err) })
		}
	}()
}

// setAutoDownload turns 自动下载更新 on or off. Updates are this device's,
// so it saves this device's settings even while another one is controlled.
func (s *Shell) setAutoDownload(on bool) {
	s.updates.manual = !on
	// The cached settings are what other settings pages save whole; keep
	// this device's copy current, or the next theme or proxy change writes
	// the old preference back.
	if s.isRemote() {
		if s.remote.local != nil {
			s.remote.local.settings.ManualUpdates = !on
		}
	} else {
		s.settings.ManualUpdates = !on
	}
	if on {
		s.autoInstall()
	}
	go func() {
		st, err := s.App.Settings()
		if err == nil {
			st.ManualUpdates = !on
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.updates.err = tx("保存设置失败：") + describe(err) })
		}
	}()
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
		version = tx("开发版")
	}
	settingsGroup(c, pal, tx("更新"), func() {
		if s.Updater == nil || !s.Updater.Enabled() {
			prefRow(c, pal, tx("当前版本"), "", func() {
				ui.Text(c, version).FontSize(13).FontWeight(500)
			})
			return
		}
		prefRow(c, pal, tx("当前版本"), "", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
				ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, version).FontSize(13).FontWeight(500)
					switch {
					case u.release != nil:
						ui.Text(c, tx("有新版本 ")+u.release.Version).FontSize(12).TextColor(t.Accent)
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
					// Downloads start on their own unless 自动下载更新 is off;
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
			ui.Text(c, u.err).FontSize(12.5).TextColor(t.Danger).Selectable().Padding(8, 16)
		}
		prefRow(c, pal, tx("自动下载更新"), "", func() {
			on := !u.manual
			if toggle(c, &on).Label(tx("自动下载新版本")).Changed() {
				s.setAutoDownload(on)
			}
		})
	})
}

func (s *Shell) updateSourceRow(c *ui.Context, pal *palette) {
	if s.Updater == nil || !s.Updater.Enabled() {
		return
	}
	t := c.Theme()
	u := &s.updates
	prefRow(c, pal, tx("更新源"), "", func() {
		ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).Children(func() {
				in := textField(c, pal, &u.source, btnM, true).Placeholder("https://…").Grow(1)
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
		return
	}
	ui.Row(c).Padding(2, 0, 4).Children(func() {
		if button(c, btnPrimary, tx("重启更新到 ")+v).Key("relaunch-update").Grow(1).Tooltip("Alcove " + v + tx(" 已下载好，重启后生效")).Clicked() {
			s.Updater.Relaunch()
		}
	})
}
