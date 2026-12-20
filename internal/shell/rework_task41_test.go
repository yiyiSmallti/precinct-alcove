package shell

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type shell41Doer func(*http.Request) (*http.Response, error)

func (f shell41Doer) Do(r *http.Request) (*http.Response, error) { return f(r) }

func shell41Response(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}
}

func TestArtifactConfigCancelKeepsLoadedTarget(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	a, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", SourceKey: "cfg", Title: "报告", Kind: artifacts.KindHTML, Content: []byte("<p>x</p>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.App.SaveArtifactPublishConfig(artifacts.PublishConfig{
		Target: artifacts.TargetGist, Gist: artifacts.GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "gist-token-value"); err != nil {
		t.Fatal(err)
	}
	s.openArtifacts()
	tt.Frame()
	until(t, tt, s, func() bool { return s.artifacts.loaded && s.artifacts.cfgLoaded })
	tt.Frame()
	until(t, tt, s, func() bool { return s.artifacts.sel == a.ID })
	tt.Frame()
	if err := tt.Click("发布设置"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.artifacts.cfgOpen })
	tt.Frame()
	if !tt.HasText("发布设置") || !tt.HasText("GitHub Token") {
		t.Fatalf("config dialog not on saved target; texts: %v", tt.Texts())
	}
	// Choose another target in the dialog (draft only), then cancel.
	if err := tt.Click("GitHub Gist"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("S3 兼容存储"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	draftBeforeCancel := s.artifacts.cfgDraft.Target
	s.artifacts.s3Secret = "draft-secret-value"
	s.mu.Unlock()
	if draftBeforeCancel != artifacts.TargetS3 {
		t.Fatalf("dialog edit did not change draft target, got %q", draftBeforeCancel)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !s.artifacts.cfgOpen })
	tt.Frame()
	s.mu.Lock()
	gotTarget := s.artifacts.cfg.Target
	draftTarget := s.artifacts.cfgDraft.Target
	draftSecret := s.artifacts.s3Secret
	s.mu.Unlock()
	if gotTarget != artifacts.TargetGist {
		t.Fatalf("cancel changed loaded publish target to %q", gotTarget)
	}
	if draftTarget != artifacts.TargetGist || draftSecret != "" {
		t.Errorf("cancel left draft target=%q secret=%q", draftTarget, draftSecret)
	}
	if !tt.HasText("发布到 GitHub Gist") {
		t.Errorf("publish action changed after cancel; texts: %v", tt.Texts())
	}
}

func TestArtifactDeletePublishedAsksAndRetractsRemote(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	deletes := 0
	s.App.Artifacts.HTTPClient = shell41Doer(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return shell41Response(r, http.StatusCreated, `{"id":"g-del","html_url":"https://gist.example.test/g-del"}`), nil
		}
		if r.Method == http.MethodDelete {
			deletes++
			return shell41Response(r, http.StatusNoContent, ""), nil
		}
		return shell41Response(r, http.StatusMethodNotAllowed, ""), nil
	})
	if err := s.App.SaveArtifactPublishConfig(artifacts.PublishConfig{
		Target: artifacts.TargetGist, Gist: artifacts.GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "gist-token-value"); err != nil {
		t.Fatal(err)
	}
	a, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", SourceKey: "del-pub", Title: "已发布报告", Kind: artifacts.KindHTML, Content: []byte("<p>x</p>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.App.PublishArtifact(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	s.openArtifacts()
	tt.Frame()
	until(t, tt, s, func() bool { return s.artifacts.loaded && s.artifacts.cfgLoaded })
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认撤回并删除") || !tt.HasText("未撤回的远端发布") {
		t.Fatalf("delete confirmation does not warn about remote copy; texts: %v", tt.Texts())
	}
	if err := tt.Click("确认撤回并删除"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		list, _ := s.App.ListArtifacts()
		return len(list) == 0 && !s.artifacts.deleteBusy
	})
	if deletes != 1 {
		t.Errorf("remote delete requests = %d, want 1", deletes)
	}
}

func TestCollectArtifactBlocksUsesPersistedUID(t *testing.T) {
	// Entry.Key can change when a conversation is restored; UID is the
	// source key component that survives restarts.
	entries := []*events.Entry{{
		Kind: events.Assistant, Key: "renumbered-1", UID: "stable-uid",
		Text: "```html\n<p>hello</p>\n```",
	}}
	blocks := collectArtifactBlocks(entries, "task1", "fallback")
	if len(blocks) != 1 || blocks[0].sourceKey != "task:task1:block:stable-uid:0:html" {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func TestArchiveTaskOutputsDeletedArtifactDoesNotReturn(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	root := t.TempDir()
	v := taskPage(t, s, root)
	openPage(s, v, "chat-del")
	tk := v.tasks["chat-del"]
	if tk == nil {
		t.Fatal("task view missing")
	}
	r := &ev{sid: "chat-del"}
	r.status(s, "running")
	r.user(s, "生成页面")
	r.say(s, 1, 1, "```html\n<html><body><h1>删除测试</h1></body></html>\n```")
	tt.Frame()
	r.status(s, "idle")
	tt.Frame()
	list := waitShellArtifacts(t, tt, s, func(list []artifacts.Artifact) bool { return len(list) >= 1 })
	if len(list) != 1 {
		t.Fatalf("artifacts = %+v", list)
	}
	if err := s.App.DeleteArtifact(list[0].ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	tt.Frame()
	// Re-scanning the same transcript must hit the tombstone.
	s.archiveTaskOutputs(v, tk)
	time.Sleep(150 * time.Millisecond)
	tt.Frame()
	if after, _ := s.App.ListArtifacts(); len(after) != 0 {
		t.Fatalf("deleted artifact came back after re-scan: %+v", after)
	}
}

func TestTerminalTranscriptOutputsAreArchived(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	v := taskPage(t, s, t.TempDir())
	transcript := filepath.Join(v.ws.Dir, "claude-session.jsonl")
	lines := "{\"type\":\"user\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"生成一个页面\"}]}}\n" +
		"{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"```html\\n<html><body><h1>终端页面</h1></body></html>\\n```\"}]}}\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	const sid = "term-art"
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: sid, Runtime: tasks.RuntimeTerminal, Title: "终端任务",
		Terminal: &tasks.Terminal{Program: termsess.Claude, Transcript: transcript, Exited: true}})
	s.attachTerminal(v, tk)
	s.mu.Unlock()
	tt.Frame()
	list := waitShellArtifacts(t, tt, s, func(list []artifacts.Artifact) bool {
		for _, a := range list {
			if a.TaskID == sid && a.Kind == artifacts.KindHTML && strings.Contains(a.Title, "终端页面") {
				return true
			}
		}
		return false
	})
	_ = list
}
