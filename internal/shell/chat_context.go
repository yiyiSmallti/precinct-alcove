package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

type idlePreference struct {
	Enabled bool `json:"idleCompact"`
}

func (s *Shell) loadIdlePreference() {
	var p idlePreference
	if err := fsutil.ReadJSON(filepath.Join(s.App.Layout.Root, "chat-settings.json"), &p); err != nil {
		s.post(func() { s.notice = tx("读取空闲压缩设置失败：") + describe(err) })
		return
	}
	s.post(func() { s.chatTools.idle = p })
}

func saveIdlePreference(path string, on bool) error {
	fields := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &fields); err != nil {
			return err
		}
		if err = fsutil.WriteFile(path+".bak", data, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	fields["idleCompact"], _ = json.Marshal(on)
	return fsutil.WriteJSON(path, fields, 0600)
}

func (s *Shell) idlePreferenceRow(c *ui.Context, pal *palette) {
	if s.isRemote() {
		return
	}
	prefRow(c, pal, tx("空闲时自动压缩"), "", func() {
		on := s.chatTools.idle.Enabled
		if toggle(c, &on).Label(tx("空闲时自动压缩")).Disabled(s.settings.Compaction.Off).Changed() {
			if err := saveIdlePreference(filepath.Join(s.App.Layout.Root, "chat-settings.json"), on); err != nil {
				s.notice = tx("保存空闲压缩设置失败：") + describe(err)
				return
			}
			s.chatTools.idle.Enabled = on
			if !on {
				for _, v := range s.views {
					for _, t := range v.tasks {
						t.cancelIdleCompact()
					}
				}
			}
		}
	}).Tooltip(tx("个人 Index 会话达到 20 万 token，空闲 54 分钟后执行 /compact，可能产生模型费用。"))
}

// Index reports usage but no cache TTL. Use completion time as the start
// of the idle period and skip a delayed wake after the 58-minute boundary.
type idleCompact struct {
	timer      *time.Timer
	since      time.Time
	route, key string
}

func (s *Shell) idleRoute(v *wsView, t *taskView) string {
	if !s.chatTools.idle.Enabled || s.settings.Compaction.Off || s.isRemote() || s.hiddenWS[v.ws.ID] || !s.indexTask(v, t) ||
		v.ws.OwnerName() != workspace.Personal || t.isTerminal() || t.botTurn || t.meta.Source != "" ||
		t.session.Context < 200000 || t.session.Running() || !t.session.TurnEnded() || endedShort(t.session) != nil ||
		t.run != nil || s.workBlocked(v, t) {
		return ""
	}
	cr := s.defaultCred()
	if cr == nil {
		return ""
	}
	return cr.ID + "\x00" + credentials.ModelOf(*cr)
}

func (s *Shell) armIdleCompact(v *wsView, t *taskView) {
	t.cancelIdleCompact()
	route := s.idleRoute(v, t)
	if route == "" || t.chat.compacting {
		return
	}
	key := lastTurnKey(t.session.Entries)
	if key == "" || key == t.chat.compacted {
		return
	}
	a := &idleCompact{since: s.nowT(), route: route, key: key}
	t.chat.idle = a
	a.timer = time.AfterFunc(54*time.Minute, func() { s.post(func() { s.fireIdleCompact(v, t, a) }) })
}

func (t *taskView) cancelIdleCompact() {
	if a := t.chat.idle; a != nil {
		a.timer.Stop()
		t.chat.idle = nil
	}
}

// cancelIdleCompacts drops the timers of a workspace that is going away, so
// none of them keeps its tasks alive for the rest of the idle period.
func (v *wsView) cancelIdleCompacts() {
	for _, t := range v.tasks {
		t.cancelIdleCompact()
	}
}

// drafting reports an unsent message in either of the task's boxes. Someone
// about to reply must not find a turn they did not ask for in the way.
func (s *Shell) drafting(v *wsView, t *taskView) bool {
	if t.input != "" || len(composerAttach[&t.input]) > 0 {
		return true
	}
	in := s.previewDrafts["t:"+v.ws.ID+"/"+t.meta.ID]
	return in != nil && (*in != "" || len(composerAttach[in]) > 0)
}

// compactSent clears the compacting mark when an automatic /compact never
// ran. A compaction that did run clears it as its turn ends.
func (s *Shell) compactSent(t *taskView) func(error) {
	return func(err error) {
		if err != nil {
			s.post(func() { t.chat.compacting = false })
		}
	}
}

func (s *Shell) fireIdleCompact(v *wsView, t *taskView, a *idleCompact) {
	if t.chat.idle != a {
		return
	}
	t.cancelIdleCompact()
	elapsed := s.nowT().Sub(a.since)
	if elapsed < 54*time.Minute || elapsed > 58*time.Minute || t.starting || s.drafting(v, t) ||
		t.copyCancel != nil || t.branch != nil || s.chatRestoring(v, t) || s.space.cleaning[spaceRef(v, t)] || s.idleRoute(v, t) != a.route || lastTurnKey(t.session.Entries) != a.key {
		return
	}
	t.chat.compacted, t.chat.compacting = a.key, true
	s.sendLocalWithMode(v, t, "/compact", "", false, nil)
	if !t.starting {
		t.chat.compacting = false // refused before it started
	}
}

func (s *Shell) contextWarning(c *ui.Context, pal *palette, v *wsView, t *taskView) {
	if t == nil || t.session.Context == 0 || v.ws.OwnerName() != workspace.Personal || s.nativeModel(v, t) {
		return
	}
	cr := s.defaultCred()
	if cr == nil {
		return
	}
	_, limit := s.runModel(*cr)
	cp := s.settings.Compaction
	at := threshold(cp)
	if cp.Off {
		at = 100
	}
	used := t.session.Context
	if limit <= 0 || used*1000 < limit*at*9 {
		return
	}
	label := fmt.Sprintf(tx("上下文已用 %d%%，接近 %d%% 自动压缩点"), used*100/limit, at)
	if cp.Off {
		label = fmt.Sprintf(tx("上下文已用 %d%%，自动压缩已关闭，建议新建任务"), used*100/limit)
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(12.5).TextColor(contextColor(c, pal, float64(used)/float64(limit), cp)).MinWidth(0).Grow(1).Tooltip(label)
		if !s.isRemote() && s.indexTask(v, t) && !t.session.Running() && !t.starting && t.input == "" && len(composerAttach[&t.input]) == 0 && !s.readOnly(t) && t.meta.HeldBy == "" && t.meta.HandedTo == "" {
			if smallButton(c, btnGhost, tx("填入压缩命令")).Clicked() {
				setDraft(&t.input, "/compact")
			}
		}
	})
}
