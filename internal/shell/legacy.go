package shell

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

type legacyRuntimeState uint8

const (
	legacyUnavailable legacyRuntimeState = iota
	legacyPreparing
	legacyReady
)

const legacyDSHPlugin = "@precinct/dsh"

func (s *Shell) legacyDSHState() legacyRuntimeState {
	for _, rec := range s.plugins {
		if rec.Name != legacyDSHPlugin {
			continue
		}
		if rec.Incomplete || rec.Sidecar == "" {
			return legacyUnavailable
		}
		st := s.sidecars[rec.Name]
		if st.State == sidecar.Stopped || st.State == sidecar.Crashed {
			return legacyUnavailable
		}
		for _, rt := range s.runtimeList() {
			if rt.Kind == "dsh" && rt.Plugin == legacyDSHPlugin && rt.Ready {
				return legacyReady
			}
		}
		return legacyPreparing
	}
	return legacyUnavailable
}

// legacyDSHMessage is what a task whose own executor is not there says, in
// words a user can act on: the environment is gone, or it is coming back.
func (s *Shell) legacyDSHMessage() string {
	if s.legacyDSHState() == legacyPreparing {
		return s.legacyEnvName() + " " + tx(legacyDSHPreparingTitle) + "，" + tx(legacyDSHPreparingNote)
	}
	return s.legacyEnvName() + " " + tx(s.legacyDSHGone()) + "。" + tx(legacyDSHGoneNote)
}

// What a task with no executor says, in the two parts the one card shows:
// what happened, and one sentence about it. The runtime is named, so the
// button says what it reinstalls.
const (
	legacyDSHPreparingTitle = "正在准备"
	legacyDSHPreparingNote  = "之前的记录可以先看，就绪后就能接着做。"
	legacyDSHGoneNote       = "重新安装后，这个任务就能接着做；其他任务不受影响。"
)

// legacyDSHGone is which of the two ways the older executor is gone, as the
// card's title says it: its plugin is not here or never finished installing
// (没装好), or it is here and its process stopped (已停止). One cause, the one
// the records show, never both in one title.
func (s *Shell) legacyDSHGone() string {
	for _, rec := range s.plugins {
		if rec.Name != legacyDSHPlugin || rec.Incomplete || rec.Sidecar == "" {
			continue
		}
		if st := s.sidecars[rec.Name]; st.State == sidecar.Stopped || st.State == sidecar.Crashed {
			return "已停止"
		}
	}
	return tx("没装好")
}

// legacyEnvName is the runtime a legacy task runs on, as the card names it:
// the older Index, a plugin of its own, so that a card saying it is gone is
// not read as Index herself being gone while the sidebar says she is fine.
func (s *Shell) legacyEnvName() string {
	return tx("旧版 ") + s.runtimeTitle("dsh")
}

// legacyTaskNotice is the one card a task with no executor shows: what
// happened, why, and the one thing to do about it. A turn that also failed
// is folded in here rather than repeated as a second error above, so a screen
// shows one blocking reason and one way out. The box below it is disabled and
// says why.
func (s *Shell) legacyTaskNotice(c *ui.Context, pal *palette, v *wsView, last *failure) {
	t := c.Theme()
	name := s.legacyEnvName()
	// Nothing failed: the task waits for its executor to be updated. The
	// card, its mark and the header's chip (wordNeedsUpdate) all say it in
	// the one neutral ink, so no part of it reads as 出错.
	sp := statusCardSpec{Icon: icReload}
	switch s.legacyDSHState() {
	case legacyPreparing:
		// On its way back: nothing is wrong, so no warning ink and nothing
		// to do but wait.
		sp = statusCardSpec{Icon: icClock, Ink: t.TextMuted, Title: name + " " + tx(legacyDSHPreparingTitle), Note: tx(legacyDSHPreparingNote)}
	case legacyUnavailable:
		// The title names what is to be updated, in the header's word;
		// the note says how, so the button stays one verb.
		sp.Title = fmt.Sprintf(tx("需要更新%s 才能继续"), name)
		if s.legacyDSHGone() == "已停止" {
			sp.Title = tx("这个任务用的") + name + tx(" 已停止")
		}
		sp.Note = tx(legacyDSHGoneNote)
		if last != nil {
			// The card speaks for the one thing that blocks: the executor.
			// The turn that did not finish first keeps its own words behind
			// 详情, so the title and the note never name two reasons.
			sp.Raw = last.Reason
			if last.Raw != "" {
				sp.Raw += "\n" + last.Raw
			}
		}
		switch {
		case s.isRemote():
			sp.Note = tx("请在这台设备上重新安装 ") + name + "。"
		case s.legacyInstalling:
			sp.Main, sp.MainUsable = tx("正在重新安装…"), false
		default:
			sp.Main, sp.MainUsable = tx("重新安装"), true
			sp.MainOn = s.reinstallLegacyDSH
		}
	}
	if err := s.legacyInstallErr; err != "" {
		sp.Raw = err
	}
	s.statusCard(c, pal, "env:"+v.ws.ID, sp)
}

func (s *Shell) reinstallLegacyDSH() {
	s.legacyInstalling, s.legacyInstallErr = true, ""
	go func() {
		_, err := s.App.ReinstallBundledPlugin(context.Background(), legacyDSHPlugin)
		s.reloadPlugins()
		s.post(func() {
			s.legacyInstalling = false
			if err != nil {
				s.legacyInstallErr = tx("重新安装失败：") + describeInstall(err)
			}
		})
	}()
}

// legacyState is the legacy install's progress kept on Shell.
type legacyState struct {
	legacyInstalling bool
	legacyInstallErr string
}

// taskEnv is what a task's own executor is, as the task page says it: ready,
// on its way, or gone.
type taskEnv uint8

const (
	envReady taskEnv = iota
	envComing
	envGone
)

// envOf is the task's executor, judged on its own: a task runs on the
// executor it started with, whatever the default is now.
func (s *Shell) envOf(tk *taskView) taskEnv {
	if tk == nil || tk.meta.RuntimeKind() != "dsh" {
		return envReady
	}
	switch s.legacyDSHState() {
	case legacyReady:
		return envReady
	case legacyPreparing:
		return envComing
	}
	return envGone
}

// envBlocks reports whether the task's own executor is what stops it: the one
// state that speaks instead of the composer. A turn the user stopped is not
// that: it says 你停下了这一轮 with 继续, and the executor, if it is gone,
// answers when the user asks it to go on.
func (s *Shell) envBlocks(tk *taskView) bool {
	return s.envOf(tk) != envReady && !stoppedByUser(endedShort(tk.session))
}
