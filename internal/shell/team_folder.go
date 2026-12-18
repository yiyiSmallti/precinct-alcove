package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// A folder is not registered until the person has confirmed its path and
// destination. Never fall back to the managed-replica action on older hosts.
type teamFolderChoice struct {
	dir, org, device, existing string
	busy                       bool
}

func (s *Shell) backupOrg() string {
	if s.isRemote() && !s.showsHost() {
		return ""
	}
	ct, ok := s.contribs[cloisterPluginName+"#cloister"]
	if !ok {
		return ""
	}
	var capability struct {
		Org string `json:"localBackupOrg"`
	}
	if json.Unmarshal(ct.Raw, &capability) != nil {
		return ""
	}
	return capability.Org
}

// orgBackupOnly tells an organization backup folder from an organization
// workspace, wherever one is added.
func orgBackupOnly() string {
	return tx("只备份到组织，不能接日常助手派来的任务，也不能派到云端；要让文件夹接任务，请在组织设置的「组织工作区」里把它设为组织工作区。")
}

// orgSettingsPage is the organization plugin's own settings page (where
// a folder is made an organization workspace, and where one joins), ""
// when the plugin is not installed or shows none.
func (s *Shell) orgSettingsPage() string {
	if s.settingsPage(cloisterPluginName, "cloister") != nil {
		return pageView + cloisterPluginName + "#cloister"
	}
	if _, ok := s.installed(cloisterPluginName); ok {
		return pagePlugin + cloisterPluginName
	}
	return ""
}

// openOrgSettings opens the organization plugin's settings.
func (s *Shell) openOrgSettings() {
	if p := s.orgSettingsPage(); p != "" {
		s.page = p
	}
}

func (s *Shell) pickTeamFolder() {
	if s.teamFolder != nil {
		return
	}
	org := s.backupOrg()
	if org == "" || s.PickFolder == nil {
		s.notice = tx("请先在本机安装组织插件并加入组织，等组织管理员批准这台设备后再添加组织备份文件夹。")
		return
	}
	pick, device := s.PickFolder, s.remote.activeID
	go func() {
		dir, err := pick()
		if err == nil && dir == "" {
			return
		}
		if err == nil {
			dir, err = filepath.EvalSymlinks(dir)
		}
		var info os.FileInfo
		if err == nil {
			info, err = os.Stat(dir)
		}
		s.post(func() {
			if err != nil {
				s.notice = tx("无法选择本地目录：") + describe(err)
				return
			}
			if !info.IsDir() || !filepath.IsAbs(dir) {
				s.notice = tx("请选择本地文件夹")
				return
			}
			if s.remote.activeID != device || s.backupOrg() != org {
				s.notice = tx("组织或设备已切换，请重新选择")
				return
			}
			choice := &teamFolderChoice{dir: dir, org: org, device: device}
			for _, w := range s.workspaces {
				if !workspace.SamePath(dir, w.Dir) {
					continue
				}
				if w.ID == s.scratchID || w.OwnerName() != workspace.Personal {
					s.notice = tx("请选择专用的本地目录，不能使用默认文件夹或已有的组织文件夹")
					return
				}
				choice.existing = w.ID
			}
			s.teamFolder = choice
		})
	}()
}

func (s *Shell) teamFolderDialog(c *ui.Context, pal *palette) {
	f := s.teamFolder
	if f == nil {
		return
	}
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("team-folder").Width(496).MaxWidthPercent(92).Padding(20).Gap(12).Radius(radL).Background(pal.content).Border(1, pal.hairline)
		heading(c, tx("添加组织备份文件夹"), headingCard)
		ui.Text(c, f.dir).FontSize(13).Selectable().Tooltip(f.dir)
		ui.Text(c, tx("使用组织模型和权限，文件留在本机。首次确认、任务结束和关闭工作区时备份到组织，组织那边不会改动这个文件夹；退出组织后本地文件保留。")).FontSize(13)
		ui.Text(c, orgBackupOnly()).FontSize(13).TextColor(pal.waiting)
		ui.Text(c, tx("数据分级为内部。跳过符号链接、超过 16 MiB 的文件、.git 和 .env 等敏感文件。请先检查目录中是否还有不适合上传的内容。")).FontSize(12).TextColor(c.Theme().TextMuted)
		if f.existing != "" {
			ui.Text(c, tx("这个个人文件夹会改为组织备份文件夹，正在运行的执行者会停止。")).FontSize(12).TextColor(c.Theme().Danger)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if f.busy {
				ui.Spinner(c)
				ui.Text(c, tx("正在关联并备份…")).FontSize(12)
			} else if s.orgSettingsPage() != "" && button(c, btnGhost, tx("打开组织设置")).Clicked() {
				// To make it an organization workspace instead.
				s.openOrgSettings()
				open = false
			}
			ui.Spacer(c)
			if button(c, btnSecondary, tx("取消")).Disabled(f.busy).Clicked() && !f.busy {
				open = false
			}
			if button(c, btnPrimary, tx("确认关联并备份")).Disabled(f.busy).Clicked() && !f.busy {
				s.confirmTeamFolder(f)
			}
		})
	})
	if !open && !f.busy {
		s.teamFolder = nil
	}
}

func (s *Shell) confirmTeamFolder(f *teamFolderChoice) {
	if f.org == "" || s.backupOrg() != f.org || f.device != s.remote.activeID {
		s.teamFolder = nil
		s.notice = tx("组织或设备已切换，请重新选择")
		return
	}
	f.busy = true
	calls, rc := s.calls(), s.remote.activeClient
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		id := f.existing
		var err error
		if f.device != "" && rc == nil {
			err = errors.New("本机服务不可用")
		}
		if err == nil && id == "" {
			var w workspace.Workspace
			if rc != nil {
				err = rc.Call(ctx, mesh.MethodWorkspaceCreate, mesh.WorkspaceCreateRequest{Dir: f.dir}, &w)
			} else {
				var created *workspace.Workspace
				created, err = s.App.CreateWorkspace(ctx, "", f.dir)
				if err == nil {
					w = *created
				}
			}
			if err == nil && !workspace.SamePath(w.Dir, f.dir) {
				err = errors.New("目录路径已改变，请重新选择")
			}
			id = w.ID
		}
		if err == nil {
			payload, _ := json.Marshal(map[string]any{"values": map[string]string{"dir": f.dir, "org": f.org}})
			err = calls.UIAction(ctx, cloisterPluginName, "cloister", "backup_local:"+id, payload)
		}
		var snap mesh.Snapshot
		var refreshed bool
		if rc == nil && f.device == "" {
			s.reload()
		} else if rc != nil {
			refreshed = rc.Call(ctx, mesh.MethodSnapshot, nil, &snap) == nil
		}
		s.post(func() {
			s.teamFolder = nil
			if s.remote.activeID != f.device {
				return
			}
			if refreshed && s.remote.activeClient == rc {
				s.applyRemoteSnapshotLocked(rc, &snap)
			}
			if err != nil {
				s.notice = fmt.Sprintf(tx("关联或备份没有完成，请在组织设置里查看这个文件夹的状态。%s"), describe(err))
				return
			}
			w := s.find(id)
			if w == nil || w.OwnerName() != cloisterPluginName || s.backupOrg() != f.org {
				s.notice = tx("尚未确认工作区的组织归属，请刷新后查看")
				return
			}
			s.notice = ""
			s.scope = scopeOrg
			s.newTask(id)
		})
	}()
}
