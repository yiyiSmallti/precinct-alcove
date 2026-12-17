package hostlink

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

// OpenSSH invokes the executable again for each password, PIN, MFA step or
// hardware key notice. Its stdin is reserved for the host protocol. Secrets
// only travel over the authenticated loopback connection and SSH's own pipe.
//
// Mode is OpenSSH's SSH_ASKPASS_PROMPT: "confirm" for a yes or no, "none" for
// a notice such as touching a key, "" for a secret. HostKey is ours: the
// first contact's fingerprint question, answered yes or no.
type Prompt struct {
	Text string
	Mode string
}

const HostKey = "hostkey"

type Ask func(context.Context, Prompt) (string, bool)
type challenge struct {
	Token string
	Prompt
}

const helperAddr = "ALCOVE_HOST_ASKPASS_ADDR"
const helperToken = "ALCOVE_HOST_ASKPASS_TOKEN"

func RunAskpass() (bool, error) {
	addr := os.Getenv(helperAddr)
	if addr == "" {
		return false, nil
	}
	if len(os.Args) != 2 || !strings.HasPrefix(addr, "127.0.0.1:") {
		return true, errors.New("无效的 SSH 提示")
	}
	c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
	if err != nil {
		return true, err
	}
	defer c.Close()
	return true, answer(c, challenge{os.Getenv(helperToken), Prompt{os.Args[1], os.Getenv("SSH_ASKPASS_PROMPT")}}, os.Stdout)
}

func answer(c net.Conn, req challenge, out io.Writer) error {
	c.SetDeadline(time.Now().Add(125 * time.Second))
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return err
	}
	var value string
	if err := json.NewDecoder(io.LimitReader(c, 16384)).Decode(&value); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, value)
	return err
}

// askpassEnv is the environment for an ssh that asks through a helper. Before
// OpenSSH 8.4 (Windows 10 ships 8.1) there is no SSH_ASKPASS_REQUIRE: ssh only
// runs the helper when it has no terminal and DISPLAY is set. The value is
// never used, as the link turns X11 forwarding off.
func askpassEnv() []string {
	env := os.Environ()
	if os.Getenv("DISPLAY") == "" {
		env = append(env, "DISPLAY=:0")
	}
	return env
}

func askpass(ctx context.Context, cmd *exec.Cmd, ask Ask) error {
	if ask == nil {
		return nil
	}
	if os.Getenv("SSH_ASKPASS") != "" {
		// The user's own helper; a window has no terminal to fall back on.
		cmd.Env = askpassEnv()
		if os.Getenv("SSH_ASKPASS_REQUIRE") == "" {
			cmd.Env = append(cmd.Env, "SSH_ASKPASS_REQUIRE=force")
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	var secret [32]byte
	rand.Read(secret[:])
	token := hex.EncodeToString(secret[:])
	cmd.Env = append(askpassEnv(), "SSH_ASKPASS="+exe, "SSH_ASKPASS_REQUIRE=force", helperAddr+"="+ln.Addr().String(), helperToken+"="+token)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				var req challenge
				if json.NewDecoder(io.LimitReader(c, 16384)).Decode(&req) != nil || subtle.ConstantTimeCompare([]byte(req.Token), []byte(token)) != 1 {
					return
				}
				c.SetDeadline(time.Now().Add(125 * time.Second))
				if req.Mode == "" && strings.Contains(req.Text, "(yes/no") {
					req.Mode = HostKey
				}
				promptCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
				defer cancel()
				if value, ok := ask(promptCtx, req.Prompt); ok {
					json.NewEncoder(c).Encode(value)
				}
			}()
		}
	}()
	return nil
}
