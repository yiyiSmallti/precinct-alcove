package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestFakeCodexServer is the child of the tests below: an app server that
// starts on the machine login and reports which token each request runs on.
func TestFakeCodexServer(t *testing.T) {
	mode := os.Getenv("ALCOVE_TEST_FAKE_CODEX")
	if mode == "" {
		t.Skip("helper process")
	}
	token := "machine"
	in := bufio.NewReader(os.Stdin)
	write := func(v any) {
		b, _ := json.Marshal(v)
		os.Stdout.Write(append(b, '\n'))
	}
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			os.Exit(0)
		}
		var f struct {
			ID     json.RawMessage
			Method string
			Params map[string]any
			Error  any
		}
		_ = json.Unmarshal(line, &f)
		switch f.Method {
		case "initialize":
			write(map[string]any{"method": "early/notice"})
			write(map[string]any{"id": f.ID, "result": map[string]any{"userAgent": "fake"}})
		case "account/login/start":
			// Give frames sent too early the chance to overtake the sign-in.
			time.Sleep(50 * time.Millisecond)
			if mode == "exit" {
				os.Exit(0)
			}
			if mode == "reject" {
				write(map[string]any{"id": f.ID, "error": map[string]any{"code": -1, "message": "bad " + f.Params["accessToken"].(string)}})
				continue
			}
			if f.Params["type"] == "chatgptAuthTokens" {
				token = f.Params["accessToken"].(string) + "@" + f.Params["chatgptAccountId"].(string)
			}
			write(map[string]any{"id": f.ID, "result": map[string]any{"type": "chatgptAuthTokens"}})
		case "thread/resume":
			write(map[string]any{"id": f.ID, "result": map[string]any{"token": token, "thread": f.Params["threadId"]}})
		case "echo":
			write(map[string]any{"id": f.ID, "result": f.Params["text"]})
		case "expire":
			write(map[string]any{"id": 7, "method": codexRefreshAsked, "params": map[string]any{"reason": "unauthorized"}})
		case "":
			write(map[string]any{"method": "refresh/answered", "params": map[string]any{"id": f.ID, "failed": f.Error != nil}})
		}
	}
}

type codexSession struct {
	in   io.WriteCloser
	out  *bufio.Reader
	done chan error
}

func startFakeCodex(t *testing.T, mode string) codexSession {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestFakeCodexServer$")
	cmd.Env = append(os.Environ(), "ALCOVE_TEST_FAKE_CODEX="+mode)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := codexSession{in: inW, out: bufio.NewReader(outR), done: make(chan error, 1)}
	go func() {
		err := runCodexAccountServer(cmd, inR, outW, "org", "saved-token")
		_ = outW.Close()
		s.done <- err
	}()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	return s
}

// send runs beside the reader: a frame the session holds back blocks it.
func (s codexSession) send(frames ...string) {
	_, _ = io.WriteString(s.in, strings.Join(frames, "\n")+"\n")
}

func (s codexSession) line(t *testing.T) string {
	t.Helper()
	b, err := s.out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCodexAccountSignsInBeforeAnyRequest(t *testing.T) {
	s := startFakeCodex(t, "ok")
	// An impatient client must still not reach the machine login.
	go s.send(`{"id":1,"method":"initialize","params":{}}`, `{"method":"initialized"}`, `{"id":2,"method":"thread/resume","params":{"threadId":"old"}}`)
	if got := s.line(t); !strings.Contains(got, "early/notice") {
		t.Fatal("notification lost", got)
	}
	if got := s.line(t); !strings.Contains(got, `"id":1`) || !strings.Contains(got, "userAgent") {
		t.Fatal("initialize reply", got)
	}
	if got := s.line(t); !strings.Contains(got, `"token":"saved-token@org"`) || !strings.Contains(got, `"thread":"old"`) {
		t.Fatal("old thread did not run on the saved account", got)
	}
	large := strings.Repeat("图", 1<<19)
	go s.send(`{"id":3,"method":"echo","params":{"text":"` + large + `"}}`)
	if got := s.line(t); !strings.Contains(got, large) {
		t.Fatal("large frame truncated", len(got))
	}
	go s.send(`{"method":"expire"}`)
	if got := s.line(t); !strings.Contains(got, "refresh/answered") || !strings.Contains(got, `"failed":true`) || !strings.Contains(got, `"id":7`) {
		t.Fatal("token refresh request was not answered", got)
	}
	_ = s.in.Close()
	select {
	case err := <-s.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("app server outlived the adapter")
	}
}

func TestCodexAccountRejectedFailsInitialize(t *testing.T) {
	for _, mode := range []string{"reject", "exit"} {
		s := startFakeCodex(t, mode)
		go s.send(`{"id":1,"method":"initialize","params":{}}`)
		rest, _ := io.ReadAll(s.out)
		if bytes.Contains(rest, []byte("userAgent")) || bytes.Contains(rest, []byte("saved-token")) {
			t.Fatal(mode, "initialize succeeded or exposed the token", string(rest))
		}
		if mode == "reject" && (!bytes.Contains(rest, []byte(`"id":1`)) || !bytes.Contains(rest, []byte("Codex 没有接受所选账号"))) {
			t.Fatal("rejection not reported to the adapter", string(rest))
		}
		if err := <-s.done; err == nil || strings.Contains(err.Error(), "saved-token") {
			t.Fatal(mode, err)
		}
	}
}
