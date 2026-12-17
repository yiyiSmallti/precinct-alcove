package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/cli"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

// cliUI is what 设置 › 通用 › 命令行与编排 knows, read in the background.
// Guarded by Shell.mu.
type cliUI struct {
	cliRead, cliBusy bool
	cliState         cli.InstallStatus
	cliHosts         []cliSkillHost
	cliErr, cliDone  string
	cliLimits        app.Orchestration
}

type cliSkillHost struct {
	cli.SkillHost
	states []cli.SkillState
}

// worst is the state that says what the host's button does.
func (h cliSkillHost) worst() string {
	count := map[string]int{}
	for _, st := range h.states {
		count[st.State]++
	}
	switch {
	case count["different"] > 0:
		return "different"
	case count["outdated"] > 0:
		return "outdated"
	case count[cli.NotInstalled] > 0:
		return cli.NotInstalled
	}
	return cli.Installed
}

// cliSetup is where the command and the skills go; a test points it at a
// folder of its own.
var cliSetup = func() (*cli.Installer, []cli.SkillHost, error) {
	// The user's data directory, also when this window is only the client
	// of a resident host and has one of its own.
	data, err := paths.DataDir()
	if err != nil {
		return nil, nil, err
	}
	in, err := cli.SystemInstaller(data, os.Getenv("PATH"))
	if err != nil {
		return nil, nil, err
	}
	return in, cli.SkillHosts(in.Home, data), nil
}

// readCLI looks at what is installed, after change when there is one.
func (s *Shell) readCLI(done string, change func(*cli.Installer) error) {
	s.cliRead, s.cliBusy, s.cliErr, s.cliDone = true, true, "", ""
	go func() {
		in, all, err := cliSetup()
		var st cli.InstallStatus
		var hosts []cliSkillHost
		if err == nil && change != nil {
			err = change(in)
		}
		if in != nil {
			now, readErr := in.Status()
			if st = now; err == nil {
				err = readErr
			}
			for _, h := range all {
				if !h.Here(in.PATH) {
					continue
				}
				host := cliSkillHost{SkillHost: h}
				for _, name := range cli.SkillNames {
					host.states = append(host.states, cli.CheckSkill(h, name))
				}
				hosts = append(hosts, host)
			}
		}
		limits := s.App.Orchestration()
		s.post(func() {
			s.cliBusy, s.cliState, s.cliHosts, s.cliLimits = false, st, hosts, limits
			if err != nil {
				s.cliErr = describe(err)
			} else {
				s.cliDone = done
			}
		})
	}()
}

func (s *Shell) cliSettings(c *ui.Context, pal *palette) {
	s.collapsibleGroup(c, pal, "other:cli", tx("命令行与编排"), "", false, func() {
		if !s.cliRead {
			s.readCLI("", nil)
		}
		s.cliCommandRow(c, pal)
		for _, h := range s.cliHosts {
			s.cliSkillRow(c, pal, h)
		}
		if s.cliErr != "" {
			ui.Text(c, s.cliErr).FontSize(12).TextColor(c.Theme().Danger).Padding(12, 16).Selectable()
		} else if s.cliDone != "" {
			ui.Text(c, s.cliDone).FontSize(12).TextColor(pal.subtle).Padding(12, 16).Selectable()
		}
		if s.showsHost() || s.cliLimits.Workers == 0 {
			return // the resident host's own, or not read yet
		}
		s.orchestrationLimit(c, pal, tx("同时工作的执行者"), tx("超过的排队，前面的做完再开始"), &s.cliLimits.Workers, []int{1, 2, 3, 4, 6, 8, 12, 16, 24})
		s.orchestrationLimit(c, pal, tx("执行者嵌套层数"), tx("主控派的是第 1 层，设为 1 执行者就不能再派"), &s.cliLimits.Depth, []int{1, 2, 3, 4, 5, 6})
		settingToggle(c, pal, tx("做完后自动关闭终端"), tx("做完后自动关闭终端"), tx("执行者做完约 2 分钟后关掉它的终端，对话会保留。在独立工作树里的一直留着。"), !s.cliLimits.KeepWorkers, func(on bool) {
			s.cliLimits.KeepWorkers = !on
			s.saveOrchestration()
		})
		settingToggle(c, pal, tx("主控可以替执行者审批"), tx("主控可以替执行者审批"), tx("派任务的 Agent 可以允许执行者的单次操作，不再等你点。每次都会通知你理由。只在信任它们时打开。"), s.cliLimits.Approve, func(on bool) {
			s.cliLimits.Approve = on
			s.saveOrchestration()
		})
	})
}

// cliRow is a prefRow whose hint names files: it goes under the button,
// where there is room for a path.
func cliRow(c *ui.Context, pal *palette, label, hint string, control func()) {
	prefRow(c, pal, label, "", func() {
		ui.Column(c).Gap(8).AlignItems(ui.Start).Children(func() {
			control()
			ui.Text(c, shortHomePaths(hint)).FontSize(12).TextColor(pal.subtle)
		})
	})
}

func (s *Shell) cliCommandRow(c *ui.Context, pal *palette) {
	st := s.cliState
	hint := tx("在任何终端里用 alcove 管理任务、终端和编排。")
	switch {
	case st.State == cli.Conflict:
		hint = fmt.Sprintf(tx("%s 是别的程序，Alcove 不会覆盖它"), st.Path)
	case st.State == cli.Stale:
		hint = fmt.Sprintf(tx("%s 指向另一份 Alcove"), st.Path)
	case st.State == cli.Installed && !st.OnPath:
		hint = fmt.Sprintf(tx("已装到 %s，但这个文件夹不在 PATH 里"), st.Path)
	case st.State == cli.Installed:
		hint = fmt.Sprintf(tx("已装到 %s"), st.Path)
	case s.danger.waiting("cli:install"):
		hint = fmt.Sprintf(tx("会写入 %s"), st.Path)
		if st.Edits != "" {
			hint += fmt.Sprintf(tx("，并把它的文件夹加进 %s（先备份）"), st.Edits)
		}
	}
	cliRow(c, pal, tx("alcove 命令"), hint, func() {
		ui.Row(c).Gap(8).Children(func() {
			if st.State == cli.NotInstalled || st.State == cli.Stale || st.State == cli.Installed && !st.OnPath {
				label := map[string]string{cli.NotInstalled: tx("安装到 PATH"), cli.Stale: tx("改用这一份"), cli.Installed: tx("加进 PATH")}[st.State]
				if s.danger.waiting("cli:install") {
					label = tx("确认安装")
				}
				if smallUsableButton(c, btnSecondary, label, !s.cliBusy).Key("cli-install").Clicked() && s.danger.press("cli:install") {
					s.readCLI(tx("装好了。新开一个终端，运行 alcove status 试试。"), func(in *cli.Installer) error { _, err := in.Install(); return err })
				}
			}
			if st.State == cli.Installed || st.State == cli.Stale {
				label := tx("卸载")
				if s.danger.waiting("cli:uninstall") {
					label = tx("确认卸载")
				}
				if smallUsableButton(c, btnDanger, label, !s.cliBusy).Key("cli-uninstall").Clicked() && s.danger.press("cli:uninstall") {
					s.readCLI(tx("alcove 命令已卸载。"), func(in *cli.Installer) error { _, err := in.Uninstall(); return err })
				}
			}
		})
	})
}

func (s *Shell) cliSkillRow(c *ui.Context, pal *palette, h cliSkillHost) {
	state, key := h.worst(), "cli:skill:"+h.ID
	sep := tx("、")
	hint, label := tx("已装好 alcove-cli 和 orchestration"), ""
	switch state {
	case cli.NotInstalled:
		hint, label = tx("教它用 alcove 命令，以及怎样派发和协调别的 agent"), tx("安装技能")
	case "outdated":
		hint, label = tx("装过，但内容是旧版本"), tx("更新技能")
	case "different":
		var mine []string
		for _, st := range h.states {
			if st.State == "different" {
				mine = append(mine, filepath.Dir(st.Path))
			}
		}
		hint, label = tx("这里已有你自己的同名技能：")+strings.Join(mine, sep), tx("替换")
		if s.danger.waiting(key) {
			hint, label = tx("原来的会移到 Alcove 的备份文件夹：")+strings.Join(mine, sep), tx("确认替换")
		}
	}
	cliRow(c, pal, h.Title, hint, func() {
		if label == "" {
			ui.Text(c, tx("已安装")).FontSize(12).TextColor(pal.subtle)
			return
		}
		if !smallUsableButton(c, btnSecondary, label, !s.cliBusy).Key(key).Label(h.Title + " " + label).Clicked() {
			return
		}
		// Only the user's own files need a second press.
		replace := state == "different"
		if replace && !s.danger.press(key) {
			return
		}
		s.readCLI(fmt.Sprintf(tx("%s 的技能装好了，它下次启动时生效。"), h.Title), func(in *cli.Installer) error {
			for _, name := range cli.SkillNames {
				if _, err := cli.InstallSkill(h.SkillHost, name, in.Backups, replace); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func (s *Shell) orchestrationLimit(c *ui.Context, pal *palette, label, hint string, value *int, choices []int) {
	prefRow(c, pal, label, hint, func() {
		smallButton(c, btnSecondary, strconv.Itoa(*value)).Label(fmt.Sprintf(tx("%s上限"), label)).PopoverMenuButton(func(m *ui.Menu) {
			for _, n := range choices {
				if m.Item(strconv.Itoa(n)).Radio(n == *value).Chosen() && *value != n {
					*value = n
					s.saveOrchestration()
				}
			}
		})
	})
}

// saveOrchestration saves them where the window's own copy of the settings
// has them too: what it saves next must not undo this.
func (s *Shell) saveOrchestration() {
	limits := s.cliLimits
	s.updateDeviceSettings(func(st *app.Settings) { st.Orchestration = limits })
}
