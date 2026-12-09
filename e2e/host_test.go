//go:build e2e && !windows

// ADR 0017 第 2 期 / ADR 0019 决定 3: Alcove without a window. `alcove --host`
// starts, prints a pairing code, a phone (the AlcoveKit probe) pairs with it
// and reads its snapshot; a second Alcove on the same data directory is
// refused; SIGUSR1 prints a new code; SIGTERM stops it. Needs
// ALCOVE_E2E_MOBILE_PROBE as TestMobileClient does.
//
// Failure modes: it waits on a credential store that needs a desktop
// session; no pairing code; the phone cannot pair or read state; two Alcoves
// share one data directory; it does not stop on SIGTERM.
package e2e

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHostWithoutWindow(t *testing.T) {
	probe := os.Getenv("ALCOVE_E2E_MOBILE_PROBE")
	if probe == "" {
		t.Skip("ALCOVE_E2E_MOBILE_PROBE is not set")
	}
	work := shortTemp(t)
	bin := filepath.Join(work, "alcove")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/alcove").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	data := filepath.Join(work, "data")
	r := &report{t: t, title: "无窗口的常驻宿主 e2e（ADR 0017 第 2 期、ADR 0019 决定 3）", file: "host.md"}
	defer r.write("alcove --host + AlcoveKit 探针 · " + time.Now().UTC().Format(time.RFC3339))

	cmd := exec.Command(bin, "--host")
	cmd.Env = append(os.Environ(), "ALCOVE_DATA_DIR="+data)
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	nextCode := func() string {
		deadline := time.After(20 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					return ""
				}
				if strings.Contains(l, "配对码") {
					return <-lines
				}
			case <-deadline:
				return ""
			}
		}
	}
	code := nextCode()
	var err error
	if code == "" {
		err = errText("no pairing code within 20 s")
	}
	r.step("启动后不需要桌面会话（密钥存在数据目录里），打印配对码", err, "")
	if err != nil {
		return
	}
	state := filepath.Join(work, "phone")
	run := func(args ...string) (map[string]any, error) {
		out, err := exec.Command(probe, append([]string{"--state", state}, args...)...).Output()
		var m map[string]any
		json.Unmarshal(out, &m)
		if err == nil && m["ok"] != true {
			err = errText(string(out))
		}
		return m, err
	}
	m, err := run("pair", code)
	if err == nil && m["role"] != "full" {
		err = errText("role " + toString(m["role"]))
	}
	r.step("手机用配对码配对，得到完全控制", err, "")
	_, err = run("snapshot")
	r.step("手机读到宿主的快照", err, "")
	second := exec.Command(bin, "--host")
	second.Env = cmd.Env
	out, serr := second.CombinedOutput()
	err = nil
	if serr == nil || !strings.Contains(string(out), "正在用这个数据目录") {
		err = errText("a second Alcove on the same data directory: " + string(out))
	}
	r.step("同一数据目录的第二个 Alcove 被拒绝", err, "")
	cmd.Process.Signal(syscall.SIGUSR1)
	err = nil
	if nextCode() == "" {
		err = errText("no new code after SIGUSR1")
	}
	r.step("SIGUSR1 打印新的配对码", err, "")
	cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(15 * time.Second):
		err = errText("still running 15 s after SIGTERM")
	}
	r.step("SIGTERM 停下宿主", err, "")
}

type errText string

func (e errText) Error() string { return string(e) }

func toString(v any) string { s, _ := v.(string); return s }
