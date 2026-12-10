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

func (s *Shell) legacyDSHMessage() string {
	if s.legacyDSHState() == legacyPreparing {
		return "旧版运行时正在准备，转录可读；就绪后可继续原任务。"
	}
	return "旧版运行时未安装或已停用，此任务只读。重新安装后可继续原任务，也可以新建任务。"
}

func (s *Shell) legacyTaskNotice(c *ui.Context, pal *palette, v *wsView) {
	cardBox(c, pal, cardPlain).Gap(8).Padding(12, 14).Children(func() {
		ui.Text(c, s.legacyDSHMessage()).FontSize(12.5).Selectable()
		if err := s.legacyInstallErr; err != "" {
			errorNote(c, err)
		}
		ui.Row(c).Gap(8).Wrap().Children(func() {
			if s.legacyDSHState() == legacyUnavailable {
				if s.isRemote() {
					ui.Text(c, "请在此任务所在设备上重新安装旧版运行时。").FontSize(12)
				} else {
					label := "重新安装旧版运行时"
					if s.legacyInstalling {
						label = "正在重新安装…"
					}
					if usableButton(c, btnSecondary, label, !s.legacyInstalling).Clicked() && !s.legacyInstalling {
						s.reinstallLegacyDSH()
					}
				}
			}
			if button(c, btnSecondary, "新建任务").Clicked() {
				s.newTask(v.ws.ID)
			}
		})
	})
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
