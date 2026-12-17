package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func (a *App) CLIPrices() string { return filepath.Join(a.Layout.Root, "cli-prices.json") }

func (a *App) CLIReport() (cliusage.Report, cliusage.Prices, error) {
	prices, err := cliusage.ReadPrices(a.CLIPrices())
	if err != nil {
		return cliusage.Report{}, nil, err
	}
	return cliusage.Scan(termsess.ClaudeHome(), termsess.CodexHome(), prices), prices, nil
}

// Only the verified first-party native adapters in personal workspaces can
// opt in. Selecting system auth leaves the executor environment unchanged.
func (a *App) cliLaunch(kind, owner string, env []string) ([]string, string, error) {
	provider := cliusage.Provider(kind)
	if owner != "" || provider == "" || a.CLI == nil {
		return nil, "", nil
	}
	cfg, err := a.CLI.Read()
	if err != nil {
		return nil, "", err
	}
	checkTrusted := func() error {
		spec, ok := a.Runtimes.Provider(kind)
		trusted := false
		if ok && spec.Mode == "native" && spec.Plugin == "@precinct/"+strings.TrimSuffix(kind, "-native") {
			installed, err := a.Plugins.List()
			if err != nil {
				return err
			}
			for _, rec := range installed {
				if rec.Name == spec.Plugin && !rec.Incomplete && rec.SignedBy == 0 && len(a.cfg.TrustedKeys) > 0 {
					trusted = true
					break
				}
			}
		}
		if !trusted {
			return errors.New("使用已保存账号需要官方签名的本机执行者")
		}
		return nil
	}
	id := cfg.Active[provider]
	if id == "" {
		// Codex thread/resume keeps the provider a thread was created with.
		// Follow-machine Codex logins therefore launch through the same
		// wrapper provider as saved accounts, using the machine login token.
		if provider == cliusage.Codex {
			if auth, ok := codexSystemAuth(); ok {
				if hostEnv, generation, err := cliEnvironment(cliusage.Account{
					ID: "system:" + cliusage.Codex, Provider: cliusage.Codex, Label: "跟随本机", AccountID: auth.AccountID,
				}, auth.AccessToken, env); err == nil {
					// An untrusted adapter keeps its own native login.
					if checkTrusted() == nil {
						return hostEnv, generation, nil
					}
				}
			}
		}
		return nil, "", nil
	}
	if err := checkTrusted(); err != nil {
		return nil, "", err
	}
	acct, ok := cfg.Find(provider, id)
	if !ok {
		return nil, "", errors.New("找不到所选账号，请在用量设置里重新选择")
	}
	token, err := a.CLI.Token(acct)
	if err != nil {
		return nil, "", err
	}
	return cliEnvironment(acct, token, env)
}

// codexSystemAuth is the installed Codex login used by follow-machine
// launches. Such launches use the same wrapper provider as saved accounts so
// an existing thread can resume in both directions.
func codexSystemAuth() (cliusage.LocalAuth, bool) {
	auth, err := cliusage.ReadLocalAuth(cliusage.Codex)
	if err != nil || auth.AccountID == "" || auth.AccessToken == "" || auth.Expired(time.Now(), time.Minute) {
		return cliusage.LocalAuth{}, false
	}
	return auth, true
}

func cliEnvironment(a cliusage.Account, token string, env []string) ([]string, string, error) {
	generation := "cli/" + a.ID
	if a.Provider == cliusage.Claude {
		return []string{"CLAUDE_CODE_OAUTH_TOKEN=" + token, "ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=", "ANTHROPIC_BASE_URL=https://api.anthropic.com"}, generation, nil
	}
	var bin string
	for _, kv := range env {
		if strings.HasPrefix(kv, "PRECINCT_RUNTIME_BIN=") {
			bin = strings.TrimPrefix(kv, "PRECINCT_RUNTIME_BIN=")
		}
	}
	if !filepath.IsAbs(bin) {
		return nil, "", errors.New("找不到本机 Codex 命令")
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, "", err
	}
	return []string{"PRECINCT_RUNTIME_BIN=" + exe, "ALCOVE_CODEX_PROGRAM=" + bin, "ALCOVE_CODEX_ACCOUNT=" + a.AccountID, "ALCOVE_CODEX_TOKEN=" + token}, generation, nil
}

func (a *App) cliSecrets() ([][]byte, error) {
	if a.CLI == nil {
		return nil, nil
	}
	cfg, err := a.CLI.Read()
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for _, acct := range cfg.Accounts {
		token, err := a.CLI.Token(acct)
		if err != nil {
			return nil, err
		}
		out = append(out, []byte(token))
	}
	return out, nil
}

// SaveKeepAwake patches just the existing background preference, preserving
// fields added by other versions and keeping a copy of the previous file.
func (a *App) SaveKeepAwake(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	path := a.Layout.Settings()
	raw := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(b, &raw); err != nil || raw == nil {
			return errors.New("设置格式错误")
		}
		if err = fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	raw["keepAwake"], _ = json.Marshal(on)
	return fsutil.WriteJSON(path, raw, 0600)
}
