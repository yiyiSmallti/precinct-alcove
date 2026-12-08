package app

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

// botSecretsMu guards bots/secrets.json, the names of the bot secrets kept
// in this device's credential store (the values never leave it).
var botSecretsMu sync.Mutex

func (a *App) newSandboxes() *sandbox.Manager {
	return sandbox.NewManager(sandbox.Config{
		DataDir:  a.Layout.Root,
		RunDir:   a.Layout.RunDir(),
		Secrets:  a.cfg.Secrets,
		Upstream: a.sandboxUpstream,
		InitExe:  a.cfg.SandboxInit,
	})
}

// sandboxUpstream is the user's network proxy for what a bot sandbox's
// proxy lets out, the same settings the runtimes get, HTTP and HTTPS kept
// apart.
func (a *App) sandboxUpstream(ctx context.Context) (sandbox.Upstream, error) {
	s, err := a.Settings()
	if err != nil {
		return sandbox.Upstream{}, err
	}
	read := a.cfg.ReadSystemProxy
	if read == nil {
		read = netproxy.ReadSystem
	}
	v, _, err := netproxy.Resolve(ctx, s.NetworkProxy, os.Environ(), read)
	if err != nil {
		return sandbox.Upstream{}, err
	}
	var up sandbox.Upstream
	for _, x := range []struct {
		raw string
		to  **url.URL
	}{{v.HTTP, &up.HTTP}, {v.HTTPS, &up.HTTPS}} {
		if x.raw == "" {
			continue
		}
		u, err := url.Parse(x.raw)
		if err != nil || u.Host == "" {
			return sandbox.Upstream{}, errors.New("网络代理地址无效")
		}
		*x.to = u
	}
	if up.HTTP != nil || up.HTTPS != nil {
		up.Bypass = noProxy(v.NoProxy)
	}
	return up, nil
}

// noProxy matches NO_PROXY entries: "*", a host, a domain suffix, an IP
// address or a CIDR range, each optionally with ":port".
func noProxy(list string) func(host, port string) bool {
	type entry struct{ host, port string }
	var entries []entry
	var nets []*net.IPNet
	for _, e := range strings.Split(list, ",") {
		e = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		if e == "" {
			continue
		}
		if _, n, err := net.ParseCIDR(e); err == nil {
			nets = append(nets, n)
			continue
		}
		h, p := e, ""
		if hh, pp, err := net.SplitHostPort(e); err == nil {
			h, p = hh, pp
		} else if strings.Count(e, ":") == 1 {
			h, p, _ = strings.Cut(e, ":")
		}
		entries = append(entries, entry{strings.TrimPrefix(h, "."), p})
	}
	return func(host, port string) bool {
		host = strings.ToLower(host)
		if ip := net.ParseIP(host); ip != nil {
			for _, n := range nets {
				if n.Contains(ip) {
					return true
				}
			}
		}
		for _, e := range entries {
			if e.port != "" && e.port != port {
				continue
			}
			if e.host == "*" || host == e.host || strings.HasSuffix(host, "."+e.host) {
				return true
			}
		}
		return false
	}
}

func (a *App) botSecretsIndex() string { return filepath.Join(a.Layout.Root, "bots", "secrets.json") }

// BotSecrets are the names of the bot secrets on this device (the
// placement facts' secrets[]).
func (a *App) BotSecrets() ([]string, error) {
	botSecretsMu.Lock()
	defer botSecretsMu.Unlock()
	return a.readBotSecrets()
}

func (a *App) readBotSecrets() ([]string, error) {
	var names []string
	if err := fsutil.ReadJSON(a.botSecretsIndex(), &names); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return names, nil
}

// SetBotSecret stores a bot secret in this device's credential store.
func (a *App) SetBotSecret(name string, value []byte) error {
	if strings.TrimSpace(name) == "" || len(name) > 64 || strings.ContainsAny(name, "/\\\x00") {
		return errors.New("密钥名无效")
	}
	if len(value) == 0 {
		return errors.New("密钥不能为空")
	}
	botSecretsMu.Lock()
	defer botSecretsMu.Unlock()
	if err := a.cfg.Secrets.Set(sandbox.SecretKeyPrefix+name, value); err != nil {
		return err
	}
	names, err := a.readBotSecrets()
	if err != nil {
		return err
	}
	for _, n := range names {
		if n == name {
			return nil
		}
	}
	names = append(names, name)
	sort.Strings(names)
	if err := os.MkdirAll(filepath.Dir(a.botSecretsIndex()), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSON(a.botSecretsIndex(), names, 0o600)
}

// DeleteBotSecret removes a bot secret from this device.
func (a *App) DeleteBotSecret(name string) error {
	botSecretsMu.Lock()
	defer botSecretsMu.Unlock()
	if err := a.cfg.Secrets.Delete(sandbox.SecretKeyPrefix + name); err != nil && !errors.Is(err, credentials.ErrNotFound) {
		return err
	}
	names, err := a.readBotSecrets()
	if err != nil {
		return err
	}
	kept := names[:0]
	for _, n := range names {
		if n != name {
			kept = append(kept, n)
		}
	}
	return fsutil.WriteJSON(a.botSecretsIndex(), kept, 0o600)
}
