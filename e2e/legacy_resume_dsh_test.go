//go:build e2e && dsh

// Failure modes: shipped plugins do not install, uninstall breaks Index or
// leaves dsh runnable, a legacy transcript becomes editable without dsh,
// bundled reinstall does not restore the original task, or resume starts a
// new session, loses prior messages, or keeps the old bridge tarball links.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

const dshBridgeName = "@precinct/alcove-bridge"

type legacyDSHSeed struct {
	WorkspaceID   string `json:"workspaceId"`
	TaskID        string `json:"taskId"`
	SessionID     string `json:"sessionId"`
	Prompt        string `json:"prompt"`
	Reply         string `json:"reply"`
	BridgeVersion string `json:"bridgeVersion"`
}

func TestPreinstallRemoveDSH(t *testing.T) {
	dsh := dshInput(t, "ALCOVE_E2E_DSH_PLUGIN")
	pi := dshInput(t, "ALCOVE_E2E_PI_PLUGIN")
	codex := dshInput(t, "ALCOVE_E2E_CODEX_PLUGIN")
	command := dshInput(t, "ALCOVE_E2E_DSH_COMMAND")
	work, seed := copyLegacyDSHSeed(t)
	sh, a := legacyDSHApp(t, work, []string{pi, codex, dsh})
	configureLocalDSH(t, a, command)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	mustDSH(t, a.Start(ctx))
	waitDSHPlugin(t, a)
	want := []string{"@precinct/pi", "@precinct/codex", dshPluginName}
	mustDSH(t, waitFor(func() bool {
		var offered []string
		err := fsutil.ReadJSON(filepath.Join(a.Layout.Plugins(), "preinstalled.json"), &offered)
		mustDSH(t, err)
		for _, name := range want {
			if !slices.Contains(offered, name) {
				return false
			}
		}
		return true
	}, 30*time.Second))
	installed := installedRuntimePlugins(t, a)
	for _, name := range want {
		if _, ok := installed[name]; !ok {
			t.Fatalf("bundled %s was not installed", name)
		}
	}

	mustDSH(t, a.UninstallPlugin(ctx, dshPluginName))
	installed = installedRuntimePlugins(t, a)
	if _, ok := installed[dshPluginName]; ok {
		t.Fatal("uninstall left the dsh plugin installed")
	}
	if _, ok := a.Runtimes.Provider("dsh"); ok {
		t.Fatal("uninstall left dsh registered")
	}
	for _, name := range want[:2] {
		if _, ok := installed[name]; !ok {
			t.Fatalf("uninstalling dsh removed %s", name)
		}
	}

	const indexPrompt, indexReply = "Start a new Index task.", "New Index task completed."
	const restoredPrompt, restoredReply = "Continue after reinstall.", "Reinstalled dsh continued the task."
	var restoredHistory atomic.Bool
	model, err := fakemodel.Start(0)
	mustDSH(t, err)
	defer model.Close()
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		switch {
		case strings.Contains(string(body), indexPrompt):
			return nil, indexReply
		case strings.Contains(string(body), restoredPrompt):
			if legacyHistoryInRequest(body, seed, restoredPrompt) {
				restoredHistory.Store(true)
			}
			return nil, restoredReply
		default:
			return nil, "Unexpected prompt"
		}
	}
	setLegacyDSHModel(t, a, model.URL)
	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 900)
	tt.Frame()
	sendDSHTestMessage(t, tt, indexPrompt)
	awaitDSHView(t, tt, "new Index task reply", func() bool { return tt.HasText(indexReply) })
	list, err := a.Tasks.List(seed.WorkspaceID)
	mustDSH(t, err)
	if len(list) != 2 || !slices.ContainsFunc(list, func(task tasks.Task) bool {
		return task.ID != seed.TaskID && task.Runtime == "index"
	}) {
		t.Fatalf("expected one new Index task beside the legacy task: %+v", list)
	}

	openLegacyDSHTask(t, tt, a, seed)
	awaitDSHView(t, tt, "read-only legacy task", func() bool {
		return tt.HasText(seed.Reply) && tt.HasText("需要更新旧版 内置执行者 才能继续") &&
			tt.HasText("重新安装")
	})
	requests := len(model.Requests())
	mustDSH(t, tt.Click("消息"))
	tt.Frame()
	if tt.Focused("消息") {
		t.Fatal("legacy composer accepted focus with dsh uninstalled")
	}
	tt.Type("must stay read-only")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tt.HasText("must stay read-only") || len(model.Requests()) != requests {
		t.Fatal("read-only composer accepted input or sent a model request")
	}

	mustDSH(t, tt.Click("重新安装"))
	waitDSHPlugin(t, a)
	awaitDSHView(t, tt, "restored legacy composer", func() bool {
		return tt.HasText(seed.Reply) && !tt.HasText("需要更新旧版 内置执行者 才能继续") && !tt.HasText("正在准备")
	})
	sendDSHTestMessage(t, tt, restoredPrompt)
	awaitLegacyDSHTranscript(t, tt, a, seed, restoredPrompt, restoredReply)
	if !restoredHistory.Load() {
		t.Fatal("the original dsh exchange did not survive uninstall and reinstall")
	}
}

func TestLegacyDSHResume(t *testing.T) {
	dshInput(t, "ALCOVE_E2E_DSH_PLUGIN")
	dshInput(t, "ALCOVE_E2E_DSH_COMMAND")
	work, seed := copyLegacyDSHSeed(t)
	sh, a := legacyDSHApp(t, work, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	mustDSH(t, a.Start(ctx))
	needDSHPlugin(t, a)

	ws, err := a.Workspaces.Find(seed.WorkspaceID)
	mustDSH(t, err)
	profile := filepath.Join(a.Layout.LegacyDSHHome(), "profiles", ws.Profile)
	bridge := filepath.Join(profile, "node_modules", filepath.FromSlash(dshBridgeName))
	if v := legacyBridgeVersion(t, bridge); v != seed.BridgeVersion {
		t.Fatalf("seed bridge = %q, want %q", v, seed.BridgeVersion)
	}
	logPattern := filepath.Join(a.Layout.LegacyDSHHome(), "sessions", "*", "*", "session*.jsonl*")
	logs, err := filepath.Glob(logPattern)
	mustDSH(t, err)
	if len(logs) != 1 || filepath.Base(filepath.Dir(logs[0])) != seed.SessionID {
		t.Fatalf("expected a single dsh session log for %s, got %v", seed.SessionID, logs)
	}
	originalLog := logs[0]
	before, err := os.ReadFile(originalLog)
	mustDSH(t, err)
	if len(before) == 0 {
		t.Fatal("the seeded dsh session log is empty")
	}

	const nextPrompt, nextReply = "Continue the saved legacy dsh exchange.", "Resumed dsh turn completed."
	var modelSawHistory atomic.Bool
	model, err := fakemodel.Start(0)
	mustDSH(t, err)
	defer model.Close()
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		if legacyHistoryInRequest(body, seed, nextPrompt) {
			modelSawHistory.Store(true)
		}
		return nil, nextReply
	}
	setLegacyDSHModel(t, a, model.URL)
	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 900)
	tt.Frame()
	openLegacyDSHTask(t, tt, a, seed)
	awaitDSHView(t, tt, "seeded transcript", func() bool { return tt.HasText(seed.Reply) })
	sendDSHTestMessage(t, tt, nextPrompt)
	awaitLegacyDSHTranscript(t, tt, a, seed, nextPrompt, nextReply)
	if !modelSawHistory.Load() {
		t.Fatal("the dsh model request did not contain the previous user message and reply before the new prompt")
	}
	list, err := a.Tasks.List(seed.WorkspaceID)
	mustDSH(t, err)
	if len(list) != 1 || list[0].ID != seed.SessionID || list[0].Runtime != "" {
		t.Fatalf("resume did not retain the original task and empty runtime: %+v", list)
	}
	if err := waitFor(func() bool {
		after, err := os.ReadFile(originalLog)
		return err == nil && len(after) > 0 && !bytes.Equal(before, after)
	}, 10*time.Second); err != nil {
		t.Fatalf("dsh did not persist the resumed turn to the original session log: %v", err)
	}
	logs, err = filepath.Glob(logPattern)
	mustDSH(t, err)
	if !slices.Equal(logs, []string{originalLog}) {
		t.Fatalf("resume wrote a different session log: %v", logs)
	}

	rec, ok := installedRuntimePlugins(t, a)[dshPluginName]
	if !ok {
		t.Fatal("dsh plugin disappeared after resume")
	}
	shipped := filepath.Join(a.Plugins.PackageDir(rec), "bridge")
	if want, got := legacyBridgeVersion(t, shipped), legacyBridgeVersion(t, bridge); got != want || got == seed.BridgeVersion {
		t.Fatalf("workspace bridge = %q, seed bridge = %q, shipped bridge = %q", got, seed.BridgeVersion, want)
	}
	var pkg struct{ Dependencies map[string]string }
	mustDSH(t, fsutil.ReadJSON(filepath.Join(profile, "package.json"), &pkg))
	ref, ok := strings.CutPrefix(pkg.Dependencies[dshBridgeName], "file:")
	if !ok || ref == "" {
		t.Fatal("profile manifest has no file dependency on the new bridge")
	}
	ref = filepath.FromSlash(ref)
	if !filepath.IsAbs(ref) {
		ref = filepath.Join(profile, ref)
	}
	actual, err := filepath.EvalSymlinks(ref)
	mustDSH(t, err)
	expected, err := filepath.EvalSymlinks(shipped)
	mustDSH(t, err)
	if actual != expected {
		t.Fatal("profile manifest does not reference the bundled bridge directory")
	}
	relative, err := filepath.Rel(profile, shipped)
	mustDSH(t, err)
	for _, name := range []string{"pnpm-lock.yaml", "node_modules/.pnpm/lock.yaml"} {
		body, err := os.ReadFile(filepath.Join(profile, filepath.FromSlash(name)))
		mustDSH(t, err)
		lock := string(body)
		if strings.Contains(lock, "alcove-bridge.tgz") ||
			(!strings.Contains(lock, "file:"+filepath.ToSlash(shipped)) &&
				!strings.Contains(lock, "file:"+filepath.ToSlash(relative))) {
			t.Fatalf("%s did not replace the old tarball with the shipped bridge", name)
		}
	}
}

func copyLegacyDSHSeed(t *testing.T) (string, legacyDSHSeed) {
	t.Helper()
	source := dshInput(t, "ALCOVE_E2E_LEGACY_SEED")
	work := shortTemp(t)
	var seed legacyDSHSeed
	mustDSH(t, fsutil.ReadJSON(filepath.Join(source, "manifest.json"), &seed))
	if seed.WorkspaceID == "" || seed.TaskID == "" || seed.TaskID != seed.SessionID ||
		seed.Prompt == "" || seed.Reply == "" || seed.BridgeVersion == "" {
		t.Fatal("incomplete or inconsistent TestSeedLegacyDSH manifest")
	}
	data := filepath.Join(work, "data")
	mustDSH(t, os.CopyFS(data, os.DirFS(filepath.Join(source, "data"))))
	// Keep pnpm's relative links inside the copied tree.
	mustDSH(t, filepath.WalkDir(data, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Type()&os.ModeSymlink == 0 {
			return err
		}
		link, err := os.Readlink(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(data, filepath.Join(filepath.Dir(path), link))
		if err != nil || filepath.IsAbs(link) || !filepath.IsLocal(rel) {
			return fmt.Errorf("seed symlink escapes the copied data: %s", path)
		}
		return nil
	}))
	// The seed's device key lived in the generator's in-memory secret store; on a
	// real machine it stays in the keychain. Let this host mint a fresh one.
	idPath := filepath.Join(data, "identity.json")
	var id map[string]any
	if err := fsutil.ReadJSON(idPath, &id); err == nil {
		delete(id, "publicKey")
		mustDSH(t, fsutil.WriteJSON(idPath, id, 0o600))
	}
	// dsh uses the workspace's original absolute path to locate its project.
	path := filepath.Join(work, "data", "workspaces.json")
	var records []workspace.Workspace
	mustDSH(t, fsutil.ReadJSON(path, &records))
	if len(records) != 1 || records[0].ID != seed.WorkspaceID || records[0].Profile != workspace.ProfileName(seed.WorkspaceID) {
		t.Fatal("seed workspace does not match its manifest and legacy profile")
	}
	dir, err := filepath.EvalSymlinks(filepath.Join(source, "workspace"))
	mustDSH(t, err)
	if records[0].Dir != dir {
		t.Fatalf("seed workspace moved: original %q, current %q", records[0].Dir, dir)
	}
	return work, seed
}

func legacyDSHApp(t *testing.T, work string, preinstall []string) (*shell.Shell, *app.App) {
	t.Helper()
	sh := shell.New(nil)
	a := testApp(t, work, app.Config{
		AllowUnsigned: true, Preinstall: preinstall, MeshListenAddr: "-",
		// As in cmd/alcove: the shell answers, draws plugin UI and hosts panes.
		Answerer: sh, SidecarUI: sh, Inbox: sh.Inbox, Browser: sh, Pane: sh,
		PluginsChanged: sh.PluginsChanged, RuntimesChanged: sh.RuntimesChanged,
	})
	sh.App = a
	a.OnEvent, a.OnRuntimeExit, a.OnSidecarState = sh.OnEvent, sh.OnExit, sh.OnSidecarState
	t.Cleanup(a.Close)
	return sh, a
}

func setLegacyDSHModel(t *testing.T, a *app.App, base string) {
	t.Helper()
	cred, err := a.Creds.Add("local fake model", "deepseek-official", base, "e2e-placeholder", "deepseek-v4-flash")
	mustDSH(t, err)
	settings, err := a.Settings()
	mustDSH(t, err)
	settings.DefaultCredential = cred.ID
	mustDSH(t, a.SaveSettings(settings))
}

func openLegacyDSHTask(t *testing.T, tt *ui.Tester, a *app.App, seed legacyDSHSeed) {
	t.Helper()
	task, ok := a.Tasks.Get(seed.WorkspaceID, seed.TaskID)
	if !ok || task.Runtime != "" {
		t.Fatal("missing legacy task with an empty runtime")
	}
	// The sidebar's tasks are folded: the task is opened from 看板, whose row
	// shows it beside the list first.
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	mustDSH(t, tt.Click(task.Title))
	tt.Frame()
	mustDSH(t, tt.Click("打开"))
	tt.Frame()
}

func sendDSHTestMessage(t *testing.T, tt *ui.Tester, prompt string) {
	t.Helper()
	mustDSH(t, tt.Click("消息"))
	tt.Type(prompt)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
}

func awaitDSHView(t *testing.T, tt *ui.Tester, description string, ready func() bool) {
	t.Helper()
	if err := waitFor(func() bool {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		return ready()
	}, 45*time.Second); err != nil {
		t.Fatalf("%s: %v; UI: %v", description, err, tt.Texts())
	}
}

func awaitLegacyDSHTranscript(t *testing.T, tt *ui.Tester, a *app.App, seed legacyDSHSeed, prompt, reply string) {
	t.Helper()
	want := []events.Entry{
		{Kind: events.User, Text: seed.Prompt}, {Kind: events.Assistant, Text: seed.Reply},
		{Kind: events.User, Text: prompt}, {Kind: events.Assistant, Text: reply},
	}
	awaitDSHView(t, tt, "old and new turns in the original saved transcript", func() bool {
		var snap events.Snapshot
		if err := a.Tasks.LoadTranscript(seed.WorkspaceID, seed.SessionID, &snap); err != nil {
			return false
		}
		i := 0
		for _, entry := range snap.Entries {
			if entry.Kind == want[i].Kind && entry.Text == want[i].Text {
				i++
				if i == len(want) {
					return tt.HasText(reply)
				}
			}
		}
		return false
	})
}

func legacyBridgeVersion(t *testing.T, dir string) string {
	t.Helper()
	var pkg struct{ Version string }
	mustDSH(t, fsutil.ReadJSON(filepath.Join(dir, "package.json"), &pkg))
	if pkg.Version == "" {
		t.Fatalf("bridge package has no version at %s", dir)
	}
	return pkg.Version
}

func legacyHistoryInRequest(body []byte, seed legacyDSHSeed, nextPrompt string) bool {
	var request struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
	}
	if json.Unmarshal(body, &request) != nil {
		return false
	}
	want := []struct{ role, text string }{{"user", seed.Prompt}, {"assistant", seed.Reply}, {"user", nextPrompt}}
	i := 0
	for _, m := range request.Messages {
		if m.Role != want[i].role {
			continue
		}
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			var blocks []struct{ Type, Text string }
			if json.Unmarshal(m.Content, &blocks) != nil {
				continue
			}
			for _, block := range blocks {
				if block.Type == "text" {
					text += block.Text
				}
			}
		}
		if strings.Contains(text, want[i].text) {
			i++
			if i == len(want) {
				return true
			}
		}
	}
	return false
}
