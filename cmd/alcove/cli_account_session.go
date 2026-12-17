package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
)

const (
	codexLoginID      = "alcove-account-login"
	codexRefreshAsked = "account/chatgptAuthTokens/refresh"
)

type codexFrame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// runCodexAccountServer runs the app server on the selected account, passing
// the adapter's frames through.
func runCodexAccountServer(cmd *exec.Cmd, in io.Reader, out io.Writer, account, token string) error {
	if account == "" || token == "" {
		return errors.New("缺少账号信息")
	}
	childIn, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	childOut, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	s := codexAccountSession{out: out, childIn: childIn, account: account, token: token, ready: make(chan struct{})}
	go s.forwardInput(in)
	err = s.forwardOutput(childOut)
	_ = childIn.Close()
	if err != nil {
		_ = cmd.Process.Kill()
	}
	if waitErr := cmd.Wait(); err == nil {
		err = waitErr
	}
	return err
}

// codexAccountSession signs one app server in with client-supplied tokens,
// which Codex keeps in memory only, before the adapter can use it. The
// adapter's initialize is answered after the sign-in, and its later frames
// wait for that, so no request ever runs on the machine login instead.
type codexAccountSession struct {
	out     io.Writer
	childIn io.WriteCloser
	account string
	token   string
	ready   chan struct{}

	mu     sync.Mutex // guards writes to childIn and initID
	initID json.RawMessage
}

func (s *codexAccountSession) send(line []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.childIn.Write(line)
	return err
}

func (s *codexAccountSession) forwardInput(in io.Reader) {
	defer s.childIn.Close()
	r := bufio.NewReaderSize(in, 64<<10)
	initialized := false
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var f codexFrame
			if !initialized && json.Unmarshal(line, &f) == nil && f.Method == "initialize" && len(f.ID) > 0 {
				initialized = true
				s.mu.Lock()
				s.initID = f.ID
				s.mu.Unlock()
			}
			if s.send(line) != nil {
				return
			}
			if initialized && f.Method == "initialize" {
				<-s.ready
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *codexAccountSession) forwardOutput(childOut io.Reader) error {
	r := bufio.NewReaderSize(childOut, 64<<10)
	var initReply []byte // withheld until the account is signed in
	signedIn := false
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			forward := true
			switch {
			case !signedIn:
				var f codexFrame
				if json.Unmarshal(line, &f) != nil || f.Method != "" || len(f.ID) == 0 {
					break
				}
				s.mu.Lock()
				initID := s.initID
				s.mu.Unlock()
				switch {
				case initReply == nil && bytes.Equal(f.ID, initID):
					if f.Error != nil {
						_, _ = s.out.Write(line)
						return errors.New("Codex 初始化失败")
					}
					initReply, forward = line, false
					if err := s.signIn(); err != nil {
						return err
					}
				case initReply != nil && string(f.ID) == `"`+codexLoginID+`"`:
					if f.Error != nil {
						return s.rejected(initID, f.Error.Message)
					}
					line, signedIn = initReply, true
				}
			case bytes.Contains(line, []byte(codexRefreshAsked)):
				// The adapter cannot answer this. Alcove renews the token
				// itself and starts the next turn with it.
				var f codexFrame
				if json.Unmarshal(line, &f) == nil && f.Method == codexRefreshAsked && len(f.ID) > 0 {
					forward = false
					if err := s.send(codexError(f.ID, "所选账号的访问令牌已失效")); err != nil {
						return err
					}
				}
			}
			if forward {
				if _, err := s.out.Write(line); err != nil {
					return err
				}
				if signedIn && initReply != nil {
					initReply = nil
					close(s.ready)
				}
			}
		}
		if errors.Is(err, io.EOF) {
			if !signedIn && s.started() {
				return errors.New("Codex 在登录所选账号前退出")
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *codexAccountSession) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initID != nil
}

func (s *codexAccountSession) signIn() error {
	b, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": codexLoginID, "method": "account/login/start",
		"params": map[string]string{"type": "chatgptAuthTokens", "accessToken": s.token, "chatgptAccountId": s.account},
	})
	if err != nil {
		return err
	}
	return s.send(append(b, '\n'))
}

// rejected fails the adapter's initialize. Failing there, before any thread
// is opened, keeps the adapter from replacing the task's thread with a new one.
func (s *codexAccountSession) rejected(initID json.RawMessage, reason string) error {
	reason = strings.ReplaceAll(reason, s.token, "…")
	message := "Codex 没有接受所选账号，请更新 Codex、重新登录该账号，或切回本机：" + reason
	if _, err := s.out.Write(codexError(initID, message)); err != nil {
		return err
	}
	return errors.New(message)
}

func codexError(id json.RawMessage, message string) []byte {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": message},
	})
	return append(b, '\n')
}
