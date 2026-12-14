package shell

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
	"slices"
	"testing"
	"time"
)

func TestCLIModelDiscovery(t *testing.T) {
	models := agyModels("Fetching available models...\nneon-high\tNeon (High)\nneon-low\tNeon (Low)\r\nother\tOther\n")
	if len(models) != 2 || models[0].label != "Neon" || !slices.Equal(models[0].efforts, []string{"high", "low"}) {
		t.Fatal(models)
	}
	d := &cliDraft{models: models, Options: termsess.Options{Model: "neon-high", Effort: "low"}}
	v := wsView{draftRuntime: draftTerminal + termsess.Agy, cliDrafts: map[string]*cliDraft{termsess.Agy: d}}
	l := termsess.Launch{Program: termsess.Agy, Options: v.cliOptions(termsess.Agy, "hello")}
	if !slices.Equal(l.Args(), []string{"agy", "--model", "neon-low"}) {
		t.Fatal(l.Args())
	}
	models = claudeModels(`{"response":{"request_id":"models","response":{"models":[{"value":"default"},{"value":"opus","resolvedModel":"claude-opus-5-5","supportedEffortLevels":["xhigh","unknown"]},{"value":"haiku","displayName":"Haiku"}]}}}`)
	if len(models) != 2 || models[0].label != "claude-opus-5-5" || models[0].id != "opus" || !slices.Equal(models[0].efforts, []string{"xhigh"}) || len(models[1].efforts) != 0 {
		t.Fatal(models)
	}
}

func TestRecentStarts(t *testing.T) {
	now := time.Now()
	s := Shell{index: map[string][]tasks.Task{"a": {
		{Title: "测试部署", UpdatedAt: now.Add(-time.Hour)},
		{Title: "检查文档", UpdatedAt: now.Add(-time.Minute)},
		{Title: "测试部署", UpdatedAt: now},
		{Title: "旧任务记录", UpdatedAt: now.AddDate(0, 0, -31)},
		{Title: "自动任务", Source: "plugin", UpdatedAt: now},
		{Title: "已完成任务", GTD: tasks.GTDDone, UpdatedAt: now},
	}, "b": {{Title: "其他工作区", UpdatedAt: now}}}}
	got := s.recentStarts(workspace.Workspace{ID: "a"}, now)
	if len(got) != 2 || !slices.Equal([]string{got[0].prompt, got[1].prompt}, []string{"跟进「测试部署」的进展，列出下一步", "跟进「检查文档」的进展，列出下一步"}) {
		t.Fatal(got)
	}
	if len(s.recentStarts(workspace.Workspace{ID: "empty"}, now)) != 0 {
		t.Fatal("leaked suggestions")
	}
}

func TestCLIGroupedSelection(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := openWorkspace(s, "rt1")
	tt.Frame()
	s.mu.Lock()
	v.draftRuntime = draftTerminal + termsess.Agy
	v.cliDrafts = map[string]*cliDraft{termsess.Agy: {models: agyModels("neon-high\tNeon (High)\nneon-low\tNeon (Low)\nother\tOther\n")}}
	s.mu.Unlock()
	tt.Frame()
	for _, item := range []string{"Antigravity CLI 启动设置", "选择模型", "Neon", "选择思考强度", "低 (low)"} {
		if err := tt.Click(item); err != nil {
			t.Fatalf("%s %v %v", item, err, tt.Texts())
		}
		tt.Frame()
	}
	s.mu.Lock()
	got := v.cliOptions(termsess.Agy, "hi")
	s.mu.Unlock()
	if got.Model != "neon-low" || got.Effort != "" {
		t.Fatal(got)
	}
	for _, item := range []string{"选择模型", "Other"} {
		if err := tt.Click(item); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if tt.HasText("思考强度") {
		t.Fatal("effort left visible")
	}
}

func TestDefaultFolderProjectStarts(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{{ID: "scratch", Name: "最近会话", Dir: t.TempDir()}, {ID: "p", Name: "项目", Dir: t.TempDir()}, {ID: "org", Name: "团队", Owner: "cloister", Dir: t.TempDir()}}
	s.scratchID = "scratch"
	s.focus("scratch")
	v := s.view("scratch")
	v.draft = "保留草稿"
	s.addTask(v, tasks.Task{ID: "hello", Title: "你好"})
	project := s.view("p")
	project.draft = "原项目草稿"
	s.addTask(project, tasks.Task{ID: "build", Title: "检查项目构建"})
	s.addTask(s.view("org"), tasks.Task{ID: "team", Title: "组织内部记录"})
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("团队 · 组织内部记录") || tt.HasText("或者，从这些开始") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "项目 · 检查项目构建")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.curWS != "p" || v.draft != "保留草稿" || project.draft != "原项目草稿\n\n跟进「检查项目构建」的进展，列出下一步" {
		t.Fatal(s.curWS, v.draft, project.draft)
	}
}
