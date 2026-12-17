package issues

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// CLIRunner executes an external CLI binary (gh, glab, git) and returns stdout/stderr.
// Nil uses defaultExecRunner.
type CLIRunner func(ctx context.Context, bin string, env []string, dir string, args ...string) (stdout, stderr string, err error)

func runCLI(ctx context.Context, runner CLIRunner, bin string, env []string, dir string, args ...string) (string, string, error) {
	if runner != nil {
		return runner(ctx, bin, env, dir, args...)
	}
	return defaultExecRunner(ctx, bin, env, dir, args...)
}

func defaultExecRunner(ctx context.Context, bin string, env []string, dir string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(append(os.Environ(), env...), "NO_COLOR=1", "GH_PROMPT_DISABLED=1", "GLAB_CHECK_UPDATE=0")
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func hostFromURL(raw string, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fallback
	}
	h := u.Hostname()
	if strings.EqualFold(h, "api.github.com") {
		return "github.com"
	}
	return h
}

// ResolveGHToken obtains an auth token from the user's logged-in gh CLI for baseURL.
func ResolveGHToken(ctx context.Context, creds Credentials, baseURL string, runner CLIRunner) (string, error) {
	if t := strings.TrimSpace(creds.Token); t != "" {
		return t, nil
	}
	if !creds.UseCLI {
		return "", errors.New("未配置 GitHub 令牌，请在「来源设置」中填写令牌或切换为 gh 登录")
	}
	bin := creds.CLIPath
	if bin == "" {
		var err error
		bin, err = exec.LookPath("gh")
		if err != nil {
			return "", errors.New("未找到 gh 命令，请先安装 GitHub CLI 或改为填写令牌")
		}
	}
	host := hostFromURL(baseURL, "github.com")
	args := []string{"auth", "token"}
	if host != "" && host != "github.com" {
		args = append(args, "--hostname", host)
	}
	stdout, stderr, err := runCLI(ctx, runner, bin, creds.CLIEnv, creds.WorkDir, args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("无法从 gh 读取登录凭据（请先运行 gh auth login）：%s", msg)
	}
	tok := strings.TrimSpace(stdout)
	if tok == "" {
		return "", errors.New("gh 未返回有效令牌，请先运行 gh auth login")
	}
	return tok, nil
}

// ResolveGLabToken obtains an auth token from the user's logged-in glab CLI for baseURL.
func ResolveGLabToken(ctx context.Context, creds Credentials, baseURL string, runner CLIRunner) (string, error) {
	if t := strings.TrimSpace(creds.Token); t != "" {
		return t, nil
	}
	if !creds.UseCLI {
		return "", errors.New("未配置 GitLab 令牌，请在「来源设置」中填写令牌或切换为 glab 登录")
	}
	if envTok := strings.TrimSpace(os.Getenv("GITLAB_TOKEN")); envTok != "" {
		return envTok, nil
	}
	bin := creds.CLIPath
	if bin == "" {
		var err error
		bin, err = exec.LookPath("glab")
		if err != nil {
			return "", errors.New("未找到 glab 命令，请先安装 GitLab CLI 或改为填写令牌")
		}
	}
	host := hostFromURL(baseURL, "gitlab.com")
	args := []string{"config", "get", "token"}
	if host != "" {
		args = append(args, "--host", host)
	}
	stdout, stderr, err := runCLI(ctx, runner, bin, creds.CLIEnv, creds.WorkDir, args...)
	if err == nil {
		if tok := strings.TrimSpace(stdout); tok != "" && !strings.EqualFold(tok, "null") {
			return tok, nil
		}
	}
	// Fallback: glab auth status --show-token
	statusArgs := []string{"auth", "status", "--show-token"}
	if host != "" {
		statusArgs = append(statusArgs, "--hostname", host)
	}
	out2, err2Out, err2 := runCLI(ctx, runner, bin, creds.CLIEnv, creds.WorkDir, statusArgs...)
	combined := out2 + "\n" + err2Out
	if tok := extractTokenFromGlabStatus(combined); tok != "" {
		return tok, nil
	}
	msg := strings.TrimSpace(stderr)
	if msg == "" && err2 != nil {
		msg = strings.TrimSpace(err2Out)
	}
	if msg == "" {
		msg = "请先运行 glab auth login"
	}
	return "", fmt.Errorf("无法从 glab 读取登录凭据：%s", msg)
}

func extractTokenFromGlabStatus(text string) string {
	for _, line := range strings.Split(text, "\n") {
		low := strings.ToLower(line)
		if idx := strings.Index(low, "token:"); idx >= 0 {
			val := strings.TrimSpace(line[idx+len("token:"):])
			if fields := strings.Fields(val); len(fields) > 0 {
				tok := strings.Trim(fields[0], `"'`)
				if tok != "" && !strings.HasPrefix(tok, "*") {
					return tok
				}
			}
		}
	}
	return ""
}

// ProbeCLI checks whether gh or glab is installed and logged in.
func ProbeCLI(ctx context.Context, provider Provider, binPath string, env []string, host string, runner CLIRunner) CLIStatus {
	st := CLIStatus{Provider: provider, Host: host}
	switch provider {
	case ProviderGitHub:
		st.Tool = "gh"
		if st.Host == "" {
			st.Host = "github.com"
		}
	case ProviderGitLab:
		st.Tool = "glab"
		if st.Host == "" {
			st.Host = "gitlab.com"
		}
	default:
		return st
	}
	bin := binPath
	if bin == "" && runner == nil {
		p, err := exec.LookPath(st.Tool)
		if err != nil {
			st.Error = fmt.Sprintf("未安装 %s", st.Tool)
			return st
		}
		bin = p
	}
	if bin == "" {
		bin = st.Tool
	}
	st.Installed = true

	var args []string
	if provider == ProviderGitHub {
		args = []string{"auth", "status", "--hostname", st.Host}
	} else {
		args = []string{"auth", "status", "--hostname", st.Host}
	}
	stdout, stderr, err := runCLI(ctx, runner, bin, env, "", args...)
	combined := stdout + "\n" + stderr
	if err != nil {
		st.Error = firstNonEmptyLine(stderr, stdout, err.Error())
		return st
	}
	st.LoggedIn = true
	st.Account = parseLoggedInAccount(combined)
	return st
}

func parseLoggedInAccount(text string) string {
	for _, line := range strings.Split(text, "\n") {
		low := strings.ToLower(line)
		for _, marker := range []string{"logged in to ", "account "} {
			if idx := strings.Index(low, marker); idx >= 0 {
				rest := line[idx:]
				if asIdx := strings.Index(strings.ToLower(rest), " as "); asIdx >= 0 {
					fields := strings.Fields(rest[asIdx+4:])
					if len(fields) > 0 {
						return strings.Trim(fields[0], "().,;:\"'")
					}
				}
				if accIdx := strings.Index(strings.ToLower(rest), "account "); accIdx >= 0 {
					fields := strings.Fields(rest[accIdx+8:])
					if len(fields) > 0 {
						return strings.Trim(fields[0], "().,;:\"'")
					}
				}
			}
		}
	}
	return ""
}

func firstNonEmptyLine(parts ...string) string {
	for _, p := range parts {
		for _, line := range strings.Split(p, "\n") {
			if s := strings.TrimSpace(line); s != "" {
				return s
			}
		}
	}
	return ""
}
