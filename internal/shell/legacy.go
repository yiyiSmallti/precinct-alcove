package shell

import (
	"context"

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
		return legacyDSHPreparingTitle + "，" + legacyDSHPreparingNote
	}
	return legacyDSHGoneTitle + "。" + legacyDSHGoneNote
}

// What a task with no executor says, in the two parts the one card shows:
// what happened, and one sentence about it.
const (
	legacyDSHPreparingTitle = "这个任务用的执行环境正在准备"
	legacyDSHPreparingNote  = "之前的记录可以先看，就绪后就能接着做。"
	legacyDSHGoneTitle      = "这个任务用的执行环境已经不在了"
	legacyDSHGoneNote       = "重新装回来就能接着做这个任务。"
)

// legacyTaskNotice is the one card a task with no executor shows: what
// happened, and the one thing to do about it. The box below it is disabled
// and says nothing more.
func (s *Shell) legacyTaskNotice(c *ui.Context, pal *palette, v *wsView) {
	t := c.Theme()
	sp := statusCardSpec{
		Icon: icTerminal,
		Ink:  pal.waiting.Mix(t.Text, 0.2),
		Tint: pal.waiting,
	}
	switch s.legacyDSHState() {
	case legacyPreparing:
		sp.Title, sp.Note = legacyDSHPreparingTitle, "之前的记录可以先看，就绪后就能接着做。"
	case legacyUnavailable:
		sp.Title, sp.Note = legacyDSHGoneTitle, "重新装回来就能接着做这个任务。"
		switch {
		case s.isRemote():
			sp.Note = "请在这台设备上重新安装。"
		case s.legacyInstalling:
			sp.Main, sp.MainUsable = "正在重新安装…", false
		default:
			sp.Main, sp.MainUsable = "重新安装", true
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
				s.legacyInstallErr = "重新安装失败：" + describeInstall(err)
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
