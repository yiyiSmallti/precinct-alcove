//go:build !windows

package sidecar

// 不变量测试用的假边车：测试二进制在 INV_FAKE_SC=1 时扮演边车。
//   INV_SC_NAME            hello 回应里的 name
//   INV_SC_HELLO_DELAY_MS  hello 回应前等待
//   INV_SC_HOOK            onHook 的回应：rewrite、deny、bad、slow 或 empty
//   INV_SC_EXIT_AFTER_MS   hello 回应之后这么久自行退出（模拟崩溃）

import (
	"bufio"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// The property tests (handshake_prop_test.go) run their own fake sidecar.
	if s := os.Getenv("ALCOVE_PROP_FAKE_SIDECAR"); s != "" {
		propFakeSidecar(s)
		os.Exit(0)
	}
	if os.Getenv("INV_FAKE_SC") == "1" {
		fakeSidecar()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func scMS(k string) time.Duration {
	n, _ := strconv.Atoi(os.Getenv(k))
	return time.Duration(n) * time.Millisecond
}

func fakeSidecar() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
			continue
		}
		var res any = map[string]any{}
		if m.Method == "hello" {
			time.Sleep(scMS("INV_SC_HELLO_DELAY_MS"))
			res = map[string]any{"name": os.Getenv("INV_SC_NAME"), "version": "1.0.0"}
		}
		if m.Method == "onHook" {
			switch os.Getenv("INV_SC_HOOK") {
			case "rewrite":
				res = map[string]any{"decision": "continue", "payload": map[string]string{"text": "改过"}}
			case "deny":
				res = map[string]any{"decision": "deny", "reason": "不行"}
			case "bad":
				res = map[string]any{"decision": "maybe"}
			case "slow":
				time.Sleep(time.Second)
			}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
		os.Stdout.Write(append(b, '\n'))
		if m.Method == "hello" {
			if d := scMS("INV_SC_EXIT_AFTER_MS"); d > 0 {
				go func() { time.Sleep(d); os.Exit(3) }()
			}
		}
		if m.Method == "shutdown" {
			os.Exit(0)
		}
	}
}

// fakeSpec returns a Spec that runs the fake sidecar; env goes to the Manager.
func fakeSpec(name string) Spec {
	return Spec{Name: name, Version: "1.0.0", Exe: os.Args[0], Args: []string{"-test.run=^$"}, Dir: os.TempDir()}
}

func fakeManager(name string, env ...string) *Manager {
	return &Manager{
		Env:          append([]string{"INV_FAKE_SC=1", "INV_SC_NAME=" + name, "GORACE=atexit_sleep_ms=0"}, env...),
		HelloTimeout: 5 * time.Second,
		StopTimeout:  2 * time.Second,
		Backoff:      10 * time.Millisecond,
	}
}
