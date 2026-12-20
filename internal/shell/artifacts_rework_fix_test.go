package shell

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestArtifactDeletePublishedCanDeleteLocalOnlyAfterSecondConfirm(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	deletes := 0
	s.App.Artifacts.HTTPClient = shell41Doer(func(r *http.Request) (*http.Response, error) {
		switch r.Method {
		case http.MethodPost:
			return shell41Response(r, http.StatusCreated, `{"id":"g-local","html_url":"https://gist.example.test/g-local"}`), nil
		case http.MethodDelete:
			deletes++
			return shell41Response(r, http.StatusInternalServerError, `{"message":"old credentials"}`), nil
		}
		return shell41Response(r, http.StatusMethodNotAllowed, ""), nil
	})
	if err := s.App.SaveArtifactPublishConfig(artifacts.PublishConfig{
		Target: artifacts.TargetGist, Gist: artifacts.GistConfig{APIBaseURL: "https://gist.example.test"},
	}, "", "gist-token-value"); err != nil {
		t.Fatal(err)
	}
	a, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", SourceKey: "del-local", Title: "线上保留报告", Kind: artifacts.KindHTML, Content: []byte("<p>x</p>"),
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
	if !tt.HasText("只删本地，线上保留") {
		t.Fatalf("local-only delete path not offered in first confirmation; texts: %v", tt.Texts())
	}
	if err := tt.Click("确认撤回并删除"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !s.artifacts.deleteBusy && s.artifacts.deleteErr != "" })
	tt.Frame()
	if !tt.HasText("只删本地，线上保留") {
		t.Fatalf("local-only delete path not offered after failed retract; texts: %v", tt.Texts())
	}
	if err := tt.Click("只删本地，线上保留"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("线上地址仍可访问") || !tt.HasText("确认只删本地") {
		t.Fatalf("second confirmation does not explain online URL remains; texts: %v", tt.Texts())
	}
	if _, ok, _ := s.App.GetArtifact(a.ID); !ok {
		t.Fatal("artifact was deleted before second confirmation")
	}
	if err := tt.Click("确认只删本地"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		list, _ := s.App.ListArtifacts()
		return len(list) == 0 && !s.artifacts.deleteBusy
	})
	if deletes != 1 {
		t.Errorf("remote delete requests = %d, want 1 (local-only delete must not retract)", deletes)
	}
}

func TestRecoveredTranscriptNotArchivedUntilSecretsResolved(t *testing.T) {
	t.Setenv("ALCOVE_ARCHIVE_TEST_SECRET", "kpxdrm-qwmzbn-7742")
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	v := taskPage(t, s, t.TempDir())
	if err := s.App.SaveProjectSecret(v.ws.ID, projectsecrets.Entry{
		Name: "HOST_SECRET", Provider: projectsecrets.ProviderHostEnv, EnvVarName: "ALCOVE_ARCHIVE_TEST_SECRET", Required: true,
	}, ""); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(v.ws.Dir, "claude-secret.jsonl")
	lines := "{\"type\":\"user\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"看这个页面\"}]}}\n" +
		"{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"```html\\n<html><body><p>kpxdrm-qwmzbn-7742</p></body></html>\\n```\"}]}}\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	const sid = "term-secret-gate"
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: sid, Runtime: tasks.RuntimeTerminal, Title: "旧终端任务",
		Terminal: &tasks.Terminal{Program: termsess.Claude, Transcript: transcript, Exited: true}})
	s.attachTerminal(v, tk)
	s.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		loaded := tk.term != nil && tk.term.conv != nil && len(tk.term.conv.Entries) > 0
		s.mu.Unlock()
		if loaded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("recovered transcript did not load")
		}
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	tt.Frame()
	if list, _ := s.App.ListArtifacts(); len(list) != 0 {
		t.Fatalf("old transcript was archived before project secrets were resolved: %+v", list)
	}
	// Resolving the workspace's secrets (for a new launch) enables archiving,
	// and the archived content masks the resolved value.
	if _, err := s.App.ResolveProjectSecrets(context.Background(), v.ws.ID, projectsecrets.StageRuntime, false); err != nil {
		t.Fatal(err)
	}
	s.archiveTaskOutputs(v, tk)
	list := waitShellArtifacts(t, tt, s, func(list []artifacts.Artifact) bool {
		for _, a := range list {
			if a.TaskID == sid && a.Kind == artifacts.KindHTML {
				return true
			}
		}
		return false
	})
	var archived artifacts.Artifact
	for _, a := range list {
		if a.TaskID == sid && a.Kind == artifacts.KindHTML {
			archived = a
		}
	}
	body, err := s.App.ArtifactVersionContent(archived.ID, 1)
	if err != nil || strings.Contains(string(body), "kpxdrm-qwmzbn-7742") || !strings.Contains(string(body), "«secret:HOST_SECRET»") {
		t.Fatalf("archived content = %q err=%v", body, err)
	}
}

func TestCollectArtifactBlocksMoreThan64(t *testing.T) {
	entries := make([]*events.Entry, 0, 70)
	for i := 0; i < 70; i++ {
		entries = append(entries, &events.Entry{
			Kind: events.Assistant,
			UID:  fmt.Sprintf("entry-%d", i),
			Text: fmt.Sprintf("```html\n<html><body><h1>页面 %d</h1></body></html>\n```", i),
		})
	}
	blocks := collectArtifactBlocks(entries, "many", "fallback")
	if len(blocks) != 70 {
		t.Fatalf("collectArtifactBlocks got %d blocks, want all 70", len(blocks))
	}
}
