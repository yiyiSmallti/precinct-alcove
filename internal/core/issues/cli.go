package issues

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// CLIRunner executes an external CLI binary (gh, glab, git) and returns stdout/stderr.
// env is the whole environment, nil this process's own. A nil runner uses defaultExecRunner.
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
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(slices.Clip(env), "NO_COLOR=1", "GH_PROMPT_DISABLED=1", "GLAB_CHECK_UPDATE=0")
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
	h := strings.ToLower(u.Host)
	if h == "api.github.com" || h == "www.github.com" {
		return "github.com"
	}
	// GitHub Enterprise Cloud serves its API at api.<tenant>.ghe.com, while gh
	// knows the tenant by <tenant>.ghe.com.
	if strings.HasPrefix(h, "api.") && strings.HasSuffix(h, ".ghe.com") {
		return strings.TrimPrefix(h, "api.")
	}
	return h
}

// cliEnv is environ for asking tool about host, without the tokens it holds
// for another host: gh and glab answer with those for any host they are asked
// about, and the token would then be sent to the wrong service.
func cliEnv(environ []string, tool, host string) []string {
	get := func(name string) string {
		for _, kv := range environ {
			if k, v, _ := strings.Cut(kv, "="); k == name {
				return v
			}
		}
		return ""
	}
	var drop []string
	switch tool {
	case "gh":
		// GH_TOKEN is github.com's, or the ghe.com tenant's GH_HOST names; gh
		// itself would hand it to any tenant. The enterprise ones are for the
		// server GH_HOST names.
		if !strings.EqualFold(get("GH_HOST"), host) {
			drop = []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
			if host != "github.com" {
				drop = append(drop, "GH_TOKEN", "GITHUB_TOKEN")
			}
		}
	case "glab":
		own := "gitlab.com"
		for _, name := range []string{"GITLAB_HOST", "GITLAB_URI", "GL_HOST"} {
			if v := get(name); v != "" {
				own = hostFromURL(v, own)
				break
			}
		}
		if !strings.EqualFold(own, host) {
			drop = []string{"GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN"}
		}
	}
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(drop, k) {
			out = append(out, kv)
		}
	}
	return out
}

// ResolveGHToken obtains an auth token from the user's logged-in gh CLI for baseURL.
func ResolveGHToken(ctx context.Context, creds Credentials, baseURL string, runner CLIRunner) (string, error) {
	if !creds.UseCLI {
		if t := strings.TrimSpace(creds.Token); t != "" {
			return t, nil
		}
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
	stdout, stderr, err := runCLI(ctx, runner, bin, cliEnv(os.Environ(), "gh", host), creds.WorkDir, "auth", "token", "--hostname", host)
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
	if !creds.UseCLI {
		if t := strings.TrimSpace(creds.Token); t != "" {
			return t, nil
		}
		return "", errors.New("未配置 GitLab 令牌，请在「来源设置」中填写令牌或切换为 glab 登录")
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
	env := cliEnv(os.Environ(), "glab", host)
	stdout, stderr, err := runCLI(ctx, runner, bin, env, creds.WorkDir, "config", "get", "token", "--host", host)
	if err == nil {
		if tok := strings.TrimSpace(stdout); tok != "" && !strings.EqualFold(tok, "null") {
			return tok, nil
		}
	}
	// A token glab keeps in the system's keyring is not in its config.
	out2, err2Out, err2 := runCLI(ctx, runner, bin, env, creds.WorkDir, "auth", "status", "--show-token", "--hostname", host)
	combined := out2 + "\n" + err2Out
	if tok := extractTokenFromGlabStatus(combined); err2 == nil && tok != "" {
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
func ProbeCLI(ctx context.Context, provider Provider, binPath string, host string, runner CLIRunner) CLIStatus {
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

	stdout, stderr, err := runCLI(ctx, runner, bin, cliEnv(os.Environ(), st.Tool, st.Host), "", "auth", "status", "--hostname", st.Host)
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
