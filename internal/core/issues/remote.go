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
		scheme, h, path = strings.ToLower(u.Scheme), u.Host, u.Path
		switch scheme {
		case "http", "https":
		case "ssh", "git", "git+ssh", "ssh+git":
			// The port is ssh's, not the web's.
			scheme, h = "https", u.Hostname()
		default:
			return "", "", "", "", false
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

	h = strings.ToLower(h)
	lowHost := h
	switch {
	case lowHost == "github.com" || lowHost == "ssh.github.com" || lowHost == "www.github.com":
		return ProviderGitHub, "github.com", "https://api.github.com", parts[len(parts)-2] + "/" + parts[len(parts)-1], true
	case strings.HasSuffix(lowHost, ".ghe.com"):
		return ProviderGitHub, h, "https://api." + h, parts[len(parts)-2] + "/" + parts[len(parts)-1], true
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

// SameHost reports whether the checkout's remote is on the host src reads.
func (d DetectedRepo) SameHost(src SourceConfig) bool {
	a, b := hostFromURL(d.BaseURL, d.Host), hostFromURL(src.EffectiveBaseURL(), "")
	// A remote over ssh does not say which port the web is on.
	return a != "" && (a == b || hostOnly(a) == hostOnly(b) && (hostOnly(a) == a || hostOnly(b) == b))
}

func hostOnly(h string) string {
	if u, err := url.Parse("//" + h); err == nil {
		return u.Hostname()
	}
	return h
}

// MatchWorkspaces are the workspaces, among repos, that are checkouts of repo
// on the very service src reads: the same owner and name on another host is
// another repository.
func MatchWorkspaces(repos []DetectedRepo, src SourceConfig, repo string) []string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	var out []string
	switch src.Provider {
	case ProviderGitHub, ProviderGitLab, ProviderGitea:
	default:
		return nil
	}
	for _, d := range repos {
		if repo != "" && strings.EqualFold(d.Target, repo) && d.SameHost(src) {
			out = append(out, d.WorkspaceID)
		}
	}
	return out
}
