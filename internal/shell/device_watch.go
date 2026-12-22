package shell

import (
	"fmt"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

// News about this computer and the user's other devices, each with a switch
// of its own in 设置 › 通知, all off until turned on.

const (
	watchFirst = 30 * time.Second
	watchEvery = 10 * time.Minute
	// watchAgain is how long one of these stays said.
	watchAgain = 24 * time.Hour

	diskLowBytes   = 10 << 30
	chatLargeBytes = 2 << 30
	manyHiddenTabs = 10
	tabHiddenAfter = time.Hour

	// A device that drops and comes right back is no news, nor are those
	// found while Alcove starts.
	peerSettles = 10 * time.Second
	peerQuiet   = time.Minute
)

// deviceWatch is guarded by Shell.mu.
type deviceWatch struct {
	armed bool
	said  map[string]time.Time

	// What the checks read; nil for the real ones.
	disk func() (free, total uint64)
	chat func() int64

	started  time.Time
	settling bool
	online   map[string]bool // devices as last said
}

func (s *Shell) watchesDevice(cfg app.ResolvedNotificationSettings) bool {
	return s.App != nil && cfg.Enabled && (cfg.DiskLow || cfg.ChatLarge && s.hostID == "" || cfg.HiddenTabs)
}

// armDeviceWatch has the next look come by itself while the user wants any
// of its news.
func (s *Shell) armDeviceWatch(after time.Duration) {
	w := &s.watch
	if w.armed || s.quitting.Load() || !s.watchesDevice(s.notificationSettings()) {
		return
	}
	w.armed = true
	time.AfterFunc(after, func() {
		s.post(func() {
			w.armed = false
			s.checkDevice()
			s.armDeviceWatch(watchEvery)
		})
	})
}

func (s *Shell) checkDevice() {
	cfg := s.notificationSettings()
	if s.quitting.Load() || !s.watchesDevice(cfg) {
		return
	}
	if cfg.HiddenTabs {
		if n := s.hiddenTabs(); n >= manyHiddenTabs {
			s.deviceNews("tabs", tx("后台浏览器标签过多"), fmt.Sprintf(tx("有 %d 个浏览器标签超过一小时没看，仍占着内存，可以关掉一些。"), n), nil)
		}
	}
	disk, chat := s.watch.disk, s.watch.chat
	if disk == nil {
		disk = s.App.DiskSpace
	}
	if chat == nil {
		chat = s.App.ChatHistoryBytes
	}
	wantDisk, wantChat := cfg.DiskLow && s.newsDue("disk"), cfg.ChatLarge && s.hostID == "" && s.newsDue("chat")
	if !wantDisk && !wantChat {
		return
	}
	s.saves.pending.Add(1) // a window that closes waits for the reading
	go func() {
		defer s.saves.pending.Done()
		var free, total uint64
		var size int64
		if wantDisk {
			free, total = disk()
		}
		if wantChat {
			size = chat()
		}
		s.post(func() {
			if total > 0 && free < min(diskLowBytes, total/20) {
				s.deviceNews("disk", tx("磁盘快满了"), fmt.Sprintf(tx("只剩 %s 可用。空间用完后任务和聊天记录可能保存不了。"), speech.FormatSize(int64(free))), nil)
			}
			if size >= chatLargeBytes {
				s.deviceNews("chat", tx("聊天记录占用较大"), fmt.Sprintf(tx("聊天记录已占用 %s，可以删掉不需要的旧任务。"), speech.FormatSize(size)), nil)
			}
		})
	}()
}

func (s *Shell) newsDue(key string) bool {
	at, ok := s.watch.said[key]
	return !ok || s.nowTime().Sub(at) >= watchAgain
}

// deviceNews shows one of these, unless it was shown in the last day. One
// held back while the user looks at Alcove comes with a later check.
func (s *Shell) deviceNews(key, title, body string, click func()) {
	if !s.newsDue(key) || !s.sendDeviceNews(key, title, body, click) {
		return
	}
	if s.watch.said == nil {
		s.watch.said = map[string]time.Time{}
	}
	s.watch.said[key] = s.nowTime()
}

func (s *Shell) sendDeviceNews(key, title, body string, click func()) bool {
	d := s.desktopDelivery()
	if ok, _ := shouldDeliverDesktopNotification(d.cfg, notifCategoryDevice, s.Active != nil && s.Active()); !ok || d.show == nil {
		return false
	}
	d.dispatch(DesktopNotification{ID: "device:" + key, Title: title, Body: body, Group: "alcove:device", OnClick: click})
	return true
}

// hiddenTabs counts the open pages nobody looked at for a while.
func (s *Shell) hiddenTabs() (n int) {
	count := func(t *browserTab) {
		if t != nil && t.shown.IsZero() {
			t.shown = s.nowTime() // opened behind what the user looks at
		}
		if t != nil && t.view != nil && t.window == nil && s.nowTime().Sub(t.shown) >= tabHiddenAfter {
			n++
		}
	}
	for _, t := range s.browsers {
		count(t)
	}
	for _, t := range s.extraWeb {
		count(t)
	}
	return n
}

// peersChanged tells of the user's devices that came or went, once their
// state has held for a moment.
func (s *Shell) peersChanged() {
	w := &s.watch
	if w.started.IsZero() {
		w.started = s.nowTime()
	}
	if w.settling || s.quitting.Load() || len(s.peerChanges()) == 0 {
		return
	}
	w.settling = true
	time.AfterFunc(peerSettles, func() {
		s.post(func() {
			w.settling = false
			s.settlePeers()
		})
	})
}

func (s *Shell) peerChanges() map[string]mesh.PeerStatus {
	out := map[string]mesh.PeerStatus{}
	for _, p := range s.remote.peers {
		if p.Transport != mesh.TransportLocal && peerOnline(p) != s.watch.online[p.Peer.DeviceID] {
			out[p.Peer.DeviceID] = p
		}
	}
	return out
}

func peerOnline(p mesh.PeerStatus) bool { return p.Connected || p.Inbound }

func (s *Shell) settlePeers() {
	w := &s.watch
	if w.online == nil {
		w.online = map[string]bool{}
	}
	quiet := s.nowTime().Sub(w.started) < peerQuiet || s.hostID != "" || !s.notificationSettings().DeviceStatus
	for id, p := range s.peerChanges() {
		on := peerOnline(p)
		w.online[id] = on
		if quiet {
			continue
		}
		body := tx("已上线")
		if !on {
			body = tx("已离线")
		}
		s.sendDeviceNews("peer:"+id, deviceTitle(p.Peer.DeviceName), body, func() {
			s.post(func() { s.page, s.prefs.tab = PageSettings, tabDevices })
		})
	}
}
