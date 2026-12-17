package issues

import (
	"context"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

// ParseGitRemote inspects a git remote URL (https or scp-like ssh) and infers
// its provider, host, API/web base URL, and repository target (owner/repo or group/project).
func ParseGitRemote(raw string) (provider Provider, host, baseURL, target string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", "", false
	}
	var scheme, h, path string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", "", "", "", false
		}
		scheme, h, path = u.Scheme, u.Host, u.Path
		if scheme == "ssh" || scheme == "git" {
			scheme = "https"
		}
	} else if colon := strings.IndexByte(raw, ':'); colon > 0 && !strings.Contains(raw[:colon], "/") {
		// git@github.com:owner/repo.git
		left := raw[:colon]
		if at := strings.LastIndexByte(left, '@'); at >= 0 {
			left = left[at+1:]
		}
		scheme, h, path = "https", left, "/"+raw[colon+1:]
	} else {
		return "", "", "", "", false
	}
	path = strings.Trim(strings.TrimSuffix(strings.TrimSpace(path), ".git"), "/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[0] == "" || parts[len(parts)-1] == "" {
		return "", "", "", "", false
	}

	lowHost := strings.ToLower(h)
	switch {
	case lowHost == "github.com" || strings.HasSuffix(lowHost, ".github.com"):
		return ProviderGitHub, h, "https://api.github.com", parts[len(parts)-2] + "/" + parts[len(parts)-1], true
	case strings.Contains(lowHost, "gitlab"):
		return ProviderGitLab, h, scheme + "://" + h, path, true
	case strings.Contains(lowHost, "gitea") || strings.Contains(lowHost, "forgejo") || strings.Contains(lowHost, "codeberg"):
		return ProviderGitea, h, scheme + "://" + h, parts[len(parts)-2] + "/" + parts[len(parts)-1], true
	default:
		// Self-hosted git server: default to Gitea-compatible unless user picks GitLab/GHE.
		return ProviderGitea, h, scheme + "://" + h, parts[len(parts)-2] + "/" + parts[len(parts)-1], true
	}
}

// DetectGitRemote reads git remote origin URL of dir without prompting.
func DetectGitRemote(ctx context.Context, dir string) (provider Provider, host, baseURL, target string, ok bool) {
	if strings.TrimSpace(dir) == "" {
		return "", "", "", "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin")
	out, err := cmd.Output()
	if err != nil {
		return "", "", "", "", false
	}
	return ParseGitRemote(string(out))
}
