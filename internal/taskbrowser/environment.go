package taskbrowser

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func workerEnvironment(ctx context.Context, home string) ([]string, error) {
	env := []string{"HOME=" + home, "TMPDIR=" + home, "LANG=en_US.UTF-8", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	if runtime.GOOS != "darwin" {
		return env, nil
	}
	// Even in headless mode Edge's OneAuth asks macOS to create a login
	// keychain when HOME is empty. Give each worker a disposable one in
	// its private home, removed with the browser profile on exit.
	env = append(env, "CFFIXED_USER_HOME="+home)
	dir := filepath.Join(home, "Library", "Keychains")
	if err := os.Mkdir(filepath.Dir(dir), 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	security := func(cwd, commands string) (string, error) {
		cmd := exec.CommandContext(ctx, "/usr/bin/security", "-i")
		cmd.Dir, cmd.Env = cwd, env
		cmd.Stdin = strings.NewReader(commands)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	// Keep the random secret off argv. Both commands explicitly target
	// the new file, including the lock settings for long-running tasks.
	out, err := security(dir, "create-keychain -p "+rand.Text()+" ./login.keychain\nset-keychain-settings ./login.keychain-db\n")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || out != "" {
		return nil, errors.New("无法创建隔离截图的临时钥匙串")
	}
	// A fresh process must see exactly this file as both the default
	// and the sole user search entry. Never fall back to the real home.
	out, err = security(home, "default-keychain -d user\nlist-keychains -d user\n")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	root, rootErr := filepath.EvalSymlinks(dir)
	want := `"` + filepath.Join(root, "login.keychain-db") + `"`
	first, rest, _ := strings.Cut(out, "\n")
	if err != nil || rootErr != nil || first != want || strings.TrimSpace(rest) != want {
		return nil, errors.New("无法确认隔离截图使用独立的临时钥匙串")
	}
	return env, nil
}
