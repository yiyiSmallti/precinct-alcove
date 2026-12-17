package agents

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// LoginEnv is every variable the user's login shell exports, as KEY=value.
// On Windows a program already starts with the user's variables.
func LoginEnv(ctx context.Context) ([]string, error) {
	if runtime.GOOS == "windows" {
		return os.Environ(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"-l"}
	sh := termsess.LoginShell()
	switch filepath.Base(sh) {
	case "zsh", "bash", "fish":
		args = append(args, "-i") // .zshrc, as LoginPATH reads it
	}
	// A profile can print anything, and a value can hold line breaks:
	// markers around a NUL-separated list tell them apart.
	const marker = "__ALCOVE_ENV__"
	cmd := exec.CommandContext(ctx, sh, append(args, "-c", "printf '"+marker+"'; /usr/bin/env -0; printf '"+marker+"'")...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parseLoginEnv(out, marker)
}

func parseLoginEnv(out []byte, marker string) ([]string, error) {
	_, rest, found := bytes.Cut(out, []byte(marker))
	list, _, whole := bytes.Cut(rest, []byte(marker))
	if !found || !whole {
		return nil, errors.New("登录 Shell 没有返回环境变量")
	}
	var env []string
	for _, kv := range strings.Split(string(list), "\x00") {
		if i := strings.IndexByte(kv, '='); i > 0 {
			env = append(env, kv)
		}
	}
	return env, nil
}
