package shell

import (
	"context"
	"encoding/json"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"path/filepath"
	"strings"
	"testing"
)

type localBackupCalls struct {
	fakeCalls
	s *Shell
}

func (f *localBackupCalls) UIAction(ctx context.Context, plugin, id, action string, payload json.RawMessage) error {
	f.fakeCalls.UIAction(ctx, plugin, id, action, payload)
	return f.s.App.Workspaces.SetOwner(strings.TrimPrefix(action, "backup_local:"), cloisterPluginName)
}

func TestTeamFolderConfirmation(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	calls := &localBackupCalls{s: s}
	w, err := s.App.CreateWorkspace(t.Context(), "已有项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s.Load()
	s.mu.Lock()
	s.sidecarCalls = calls
	s.PickFolder = func() (string, error) { return dir, nil }
	s.focus(w.ID)
	s.mu.Unlock()
	register := func(raw string) {
		if err := s.Register(cloisterPluginName, sidecar.Contribution{ID: "cloister", Type: "settings_page", Raw: json.RawMessage(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	register(`{"localBackupOrg":"team-demo"}`)
	choose := func() {
		tt.Frame()
		boardClick(t, tt, "选择目录")
		boardClick(t, tt, addOrgFolder)
		until(t, tt, s, func() bool { return s.teamFolder != nil })
		tt.Frame()
	}
	choose()
	if !tt.HasText("确认关联并备份") || !tt.HasText(orgBackupOnly()) || !tt.HasText("打开组织设置") {
		t.Fatalf("missing consent: %v", tt.Texts())
	}
	boardClick(t, tt, "取消")
	if got, _ := s.App.Workspaces.ByDir(dir); got != nil {
		t.Fatal("cancel created a workspace")
	}
	choose()
	register(`{"localBackupOrg":"another-team"}`)
	boardClick(t, tt, "确认关联并备份")
	if got, _ := s.App.Workspaces.ByDir(dir); got != nil {
		t.Fatal("changed org accepted")
	}
	register(`{"localBackupOrg":"team-demo"}`)
	choose()
	boardClick(t, tt, "确认关联并备份")
	until(t, tt, s, func() bool { return s.teamFolder == nil })
	saved, err := s.App.Workspaces.ByDir(dir)
	if err != nil || saved == nil || saved.OwnerName() != cloisterPluginName {
		t.Fatal("not linked", err)
	}
	_, actions := calls.got()
	real, _ := filepath.EvalSymlinks(dir)
	if len(actions) != 1 || !strings.Contains(actions[0], "backup_local:"+saved.ID) || !strings.Contains(actions[0], "team-demo") || saved.Dir != real {
		t.Fatalf("bad actions %v", actions)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scope != scopeOrg || s.page != pageWS+saved.ID {
		t.Fatalf("new task not in selected org workspace: %s %s", s.page, s.notice)
	}
}

func TestTeamFolderNoReplicaFallback(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PickFolder = func() (string, error) { t.Error("opened picker on unsupported plugin"); return "", nil }
	s.pickTeamFolder()
	if s.notice == "" || s.teamFolder != nil {
		t.Fatal("old plugin should require an update")
	}
}
