package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// Private discussions, patrols and group replies run with no house persona:
// members already get their own persona in the prompt.
func TestGroupReplyHasNoHousePersona(t *testing.T) {
	work := t.TempDir()
	bin := filepath.Join(work, "fakeruntime")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeruntime")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakeruntime: %v\n%s", err, out)
	}
	dump := filepath.Join(work, "env")
	t.Setenv("FAKE_RUNTIME_ENV_DUMP", dump)
	t.Setenv("FAKE_RUNTIME_STATUS", "1")
	t.Setenv("FAKE_RUNTIME_BUSY_MS", "20")
	t.Setenv("FAKE_RUNTIME_REPLIES", `[["群聊","收到"]]`)
	a, err := New(Config{DataDir: filepath.Join(work, "data"), Secrets: &memSecrets{m: map[string][]byte{}}, Node: bin, IndexBin: filepath.Join(work, "index.js"), MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err = a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", ""); err != nil {
		t.Fatal(err)
	}
	b, err := a.NewContact(bots.DirectoryBot{Name: "写手", Soul: "写文档"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.groupReply(t.Context(), b, "你是群聊成员 写手。", "群聊你好")
	if err != nil || got != "收到" {
		t.Fatalf("reply %q: %v", got, err)
	}
	raw, err := os.ReadFile(dump)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, SoulFileEnv+"="); ok && v != "" {
			t.Fatalf("group reply got a house persona: %q", line)
		}
	}
}
