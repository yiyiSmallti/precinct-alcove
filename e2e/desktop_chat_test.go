//go:build darwin && e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Finder can hide npm's bin directory from both discovery and the Node
// shebang of a local Pi. A task record alone does not prove a turn ran.
func TestFinderDailyPi(t *testing.T) {
	archive := os.Getenv("ALCOVE_E2E_PI_PLUGIN")
	pi, err := exec.LookPath("pi")
	if archive == "" || os.Getenv("ALCOVE_E2E_NODE") == "" || err != nil {
		t.Skip("set ALCOVE_E2E_NODE and ALCOVE_E2E_PI_PLUGIN and install pi to check local execution")
	}
	ctx, work := t.Context(), shortTemp(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Only the interactive startup file adds the npm commands.
	bin := filepath.Join(work, "bin")
	must(os.Mkdir(bin, 0700))
	for name, src := range map[string]string{"node": os.Getenv("ALCOVE_E2E_NODE"), "pi": pi, "claude": "/usr/bin/true", "codex": "/usr/bin/true"} {
		must(os.Symlink(src, filepath.Join(bin, name)))
	}
	must(os.WriteFile(filepath.Join(work, ".zshrc"), []byte("export PATH=\"$ZDOTDIR/bin:$PATH\"\n"), 0600))
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", work)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	must(agents.RestoreDesktopPATH())
	for _, name := range []string{"claude", "codex"} {
		if agents.LookPath(name, os.Getenv("PATH")) != filepath.Join(bin, name) || termsess.Find(ctx, name) == "" {
			t.Fatalf("not discovered or unavailable for launch: %s", name)
		}
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	model, err := fakeopenai.Start()
	must(err)
	defer model.Close()
	model.Turn = func(msgs []fakeopenai.Message) *fakeopenai.ToolCall {
		for _, m := range msgs {
			if m.Role == "tool" {
				return nil
			}
		}
		return &fakeopenai.ToolCall{Name: "write", Args: map[string]any{"path": "daily-result.txt", "content": "pi-ran"}}
	}
	var id string
	a := testApp(t, work, app.Config{TrustedKeys: []ed25519.PublicKey{pub},
		ConfirmTask: func(context.Context, string, sidecar.TaskRequest) (string, bool) { return id, true }})
	defer a.Close()
	// Exercise the installed CLI, without requesting a managed download.
	a.Sidecars.Services.UI = &recorder{ui: map[string]sidecar.Contribution{}}
	must(a.Start(ctx))
	dir := filepath.Join(work, "project")
	must(os.Mkdir(dir, 0700))
	ws, err := a.Workspaces.Create("Finder", dir)
	must(err)
	id = ws.ID
	cred, err := a.Creds.AddCustom("local", model.URL+"/v1", "openai-completions", "fixture", "e2e-chat-model")
	must(err)
	st, err := a.Settings()
	must(err)
	st.DefaultCredential, st.DefaultRuntime = cred.ID, "pi"
	must(a.SaveSettings(st))
	must(installSigned(ctx, a, priv, archive, work))
	must(a.Sidecars.UIAction(ctx, "@precinct/pi", "runtime", "submit", []byte(`{"values":{"source":"local","command_path":""}}`)))
	must(waitFor(func() bool { _, ok := a.Runtimes.Provider("pi"); return ok }, 10*time.Second))
	start, err := a.Sidecars.Services.StartTask(ctx, "@precinct/daily", sidecar.TaskRequest{ID: "finder-pi", Title: "Finder", Origin: "daily", Prompt: "FINDER-DAILY"})
	must(err)
	if !start.Accepted {
		t.Fatal(start.Reason)
	}
	must(waitFor(func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "daily-result.txt"))
		return string(b) == "pi-ran" && len(model.Bodies()) >= 2
	}, 20*time.Second))
	grants := grantsOf(t, a)
	if !strings.Contains(model.Bodies()[0], "FINDER-DAILY") || len(grants) != 1 || grants[0].Runtime != "pi" || grants[0].Unstarted {
		t.Fatal("daily task did not reach Pi with the expected prompt and running grant")
	}
	t.Log("Finder PATH → daily task → Pi → model → write daily-result.txt → model, unstarted=false")
}

// The assistant has a separate inbox transport. An image without text
// must reach the sidecar before its temporary file is released.
func TestIndexInboxPaste(t *testing.T) {
	ctx, work := t.Context(), shortTemp(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	model, err := fakeopenai.Start()
	must(err)
	defer model.Close()
	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	sh := shell.New(nil)
	a := testApp(t, work, app.Config{TrustedKeys: []ed25519.PublicKey{pub}, ScratchDir: filepath.Join(work, "scratch"), SidecarUI: sh, Inbox: sh.Inbox})
	defer a.Close()
	sh.App = a
	must(a.Start(ctx))
	cred, err := a.Creds.AddCustom("local", model.URL+"/v1", "openai-completions", "fixture", "e2e-chat-model")
	must(err)
	must(a.SaveSettings(app.Settings{DefaultCredential: cred.ID}))
	must(installSigned(ctx, a, priv, dailyArchive(t), work))
	must(waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 15*time.Second))
	sh.Load()
	sh.OpenInbox(dailyPlugin)
	tt := ui.NewTester(sh.View, 1280, 900)
	tt.Frame()
	must(tt.Click("消息"))
	var img bytes.Buffer
	must(png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 16, 16))))
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, img.Bytes()))))
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	must(waitFor(func() bool {
		tt.Frame()
		files, _ := filepath.Glob(filepath.Join(a.Layout.Root, "bot", "attachments", "*", "*.png"))
		if len(files) != 1 {
			return false
		}
		got, err := os.ReadFile(files[0])
		return err == nil && bytes.Equal(got, img.Bytes()) && strings.Contains(strings.Join(model.Bodies(), "\n"), filepath.Base(files[0]))
	}, 20*time.Second))
	t.Log("Index inbox → paste → Enter → Daily copied PNG byte-for-byte → model received attachment path")
}
