package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

func TestMakerLocalDelivery(t *testing.T) {
	a, _ := newTask41App(t)
	const script = "scripts/material_pdf.py"
	st := bots.DraftState{ID: "copyright", Stage: bots.StageCoding, Workspace: t.TempDir(), Coded: []string{script}, Check: &bots.CheckResult{Errors: []string{"old result"}}}
	if err := a.Workshop.SaveState(st); err != nil {
		t.Fatal(err)
	}
	status := func() map[string]any {
		t.Helper()
		out, err := a.makeStatus(st.ID)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), "private-script-content") {
			t.Fatalf("status: %s, %v", raw, err)
		}
		return out.(map[string]any)
	}
	if got := status(); got["missingScripts"] == nil || got["readyToCollect"] != nil {
		t.Fatal(got)
	}
	if err := os.Mkdir(filepath.Join(st.Workspace, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.Workspace, script), []byte("private-script-content"), 0600); err != nil {
		t.Fatal(err)
	}
	got := status()
	ready, _ := got["readyToCollect"].([]string)
	if !slices.Equal(ready, st.Coded) || got["missingScripts"] != nil || !strings.Contains(got["next"].(string), "op=generate id=copyright") {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(a.Workshop.Dir(st.ID), script)); !os.IsNotExist(err) {
		t.Fatalf("status changed draft: %v", err)
	}
	// Leave examples empty so generation collects the delivery but never
	// launches a model trial.
	if err := a.Workshop.WriteSpec(bots.Def{ID: st.ID, Name: "Test"}, "spec", "soul", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.makeGenerate(t.Context(), "maker", makeParams{ID: st.ID}); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(a.Workshop.Dir(st.ID), script)); err != nil || string(raw) != "private-script-content" {
		t.Fatalf("generate failed to collect local script: %v", err)
	}
	if got := status(); got["readyToCollect"] != nil || got["missingScripts"] != nil {
		t.Fatal(got)
	}
	st.Stage = bots.StageConfirmed
	if err := a.Workshop.SaveState(st); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.Workspace, script), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := status(); got["readyToCollect"] == nil {
		t.Fatal(got)
	}
	st.Stage = bots.StageSpec
	if err := a.Workshop.SaveState(st); err != nil {
		t.Fatal(err)
	}
	if got := status(); got["next"] != nil {
		t.Fatal(got)
	}
}

func TestMakerDeliveryPaths(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "other"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "tool"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "scripts")); err != nil {
		t.Skip(err)
	}
	if files := codedScripts(dir, []string{"scripts/tool", "other", "scripts/../other"}); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestMakerSkillOnlyPlugin(t *testing.T) {
	p := host.Installed{Name: "@precinct/pstack", SkillDirs: []string{"skills"}}
	info := describeMakerPlugin(p, []Skill{
		{Name: "bro", Scope: SkillPlugin, Plugin: p.Name, Enabled: true},
		{Name: "off", Scope: SkillPlugin, Plugin: p.Name},
		{Name: "other", Scope: SkillPlugin, Plugin: "another", Enabled: true},
	})
	if !info.SkillsOnly || info.ToolPrefix != "" || !slices.Equal(info.Skills, []string{"bro"}) {
		t.Fatal(info)
	}
	p.Sidecar = "main.js"
	if info := describeMakerPlugin(p, nil); info.SkillsOnly || info.ToolPrefix != "precinct_pstack_*" {
		t.Fatal(info)
	}
}
