package app

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/redact"
)

// ListProjectSecrets returns a workspace's secret declarations without any
// secret values.
func (a *App) ListProjectSecrets(workspaceID string) ([]projectsecrets.Entry, error) {
	if a.ProjectSecrets == nil {
		return nil, nil
	}
	return a.ProjectSecrets.List(workspaceID)
}

// SaveProjectSecret stores a declaration and, for host-vault entries, its
// literal value in the system credential store.
func (a *App) SaveProjectSecret(workspaceID string, e projectsecrets.Entry, literal string) error {
	norm, err := projectsecrets.Normalize(e)
	if err != nil {
		return err
	}
	if err := a.ProjectSecrets.Save(workspaceID, norm, literal); err != nil {
		return err
	}
	if norm.Provider == projectsecrets.ProviderVault && literal != "" && a.SecretResolver != nil {
		a.SecretResolver.RememberDistinct(norm.Name, literal)
	}
	if a.SecretResolver != nil {
		a.SecretResolver.Invalidate(workspaceID)
	}
	return nil
}

// DeleteProjectSecret removes a declaration and its host-vault literal.
func (a *App) DeleteProjectSecret(workspaceID, name string) error {
	if err := a.ProjectSecrets.Delete(workspaceID, name); err != nil {
		return err
	}
	if a.SecretResolver != nil {
		a.SecretResolver.Invalidate(workspaceID)
	}
	return nil
}

// ResolveProjectSecrets resolves a workspace's active secrets for stage.
func (a *App) ResolveProjectSecrets(ctx context.Context, workspaceID, stage string, fresh bool) (projectsecrets.Result, error) {
	if a.ProjectSecrets == nil || workspaceID == "" {
		return projectsecrets.Result{Ready: true, Env: map[string]string{}}, nil
	}
	entries, err := a.ProjectSecrets.List(workspaceID)
	if err != nil {
		return projectsecrets.Result{Ready: false}, err
	}
	if a.SecretResolver == nil {
		return projectsecrets.Result{Ready: true, Env: map[string]string{}}, nil
	}
	return a.SecretResolver.Resolve(ctx, workspaceID, stage, "", entries, fresh)
}

// TestProjectSecrets resolves fresh and returns per-entry checks without
// values. The error is the readiness error when a required secret failed.
func (a *App) TestProjectSecrets(ctx context.Context, workspaceID string) (projectsecrets.Result, error) {
	return a.ResolveProjectSecrets(ctx, workspaceID, projectsecrets.StageRuntime, true)
}

// RedactProjectSecrets masks every project secret value seen in this process.
func (a *App) RedactProjectSecrets(text string) string {
	if a.SecretResolver == nil || text == "" {
		return text
	}
	return a.SecretResolver.Redact(text)
}

// ProjectSecretRedactor returns a redaction function safe to call from any
// goroutine.
func (a *App) ProjectSecretRedactor() func(string) string {
	return a.RedactProjectSecrets
}

// RedactForStorage returns v ready to save: JSON with every project secret
// replaced. Values without secrets are returned unchanged.
func (a *App) RedactForStorage(v any) any {
	if a.SecretResolver == nil || len(a.SecretResolver.Secrets()) == 0 {
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	out := redact.Bytes(b, a.SecretResolver.Redact)
	if string(out) == string(b) {
		return v
	}
	return json.RawMessage(out)
}

// projectSecretLaunch resolves runtime project secrets and returns the env
// entries and the tuning fingerprint that restarts an idle runtime when the
// resolved values change.
func (a *App) projectSecretLaunch(ctx context.Context, workspaceID string) (env []string, tuning string, err error) {
	a.rememberProjectSecrets(workspaceID)
	res, err := a.ResolveProjectSecrets(ctx, workspaceID, projectsecrets.StageRuntime, false)
	if err != nil {
		return nil, "", err
	}
	env = projectSecretEnv(res)
	if fp := res.Fingerprint(); fp != "" {
		tuning = "\nproject-secrets:" + fp
	}
	if author := a.projectOptions(workspaceID).gitEnv(); len(author) > 0 {
		env = append(env, author...)
		tuning += "\ngit-author:" + strings.Join(author, "\n")
	}
	return env, tuning, nil
}

// TerminalProjectEnv resolves a workspace's runtime project variables for a
// terminal session.
func (a *App) TerminalProjectEnv(ctx context.Context, workspaceID string) ([]string, error) {
	env, _, err := a.projectSecretLaunch(ctx, workspaceID)
	return env, err
}

func projectSecretEnv(res projectsecrets.Result) []string {
	if len(res.Env) == 0 {
		return nil
	}
	names := make([]string, 0, len(res.Env))
	for name := range res.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, name+"="+res.Env[name])
	}
	return out
}

// projectSecretPairs collects every project secret value known to the
// process: resolved values and literals stored in the credential store.
func (a *App) projectSecretPairs() []projectsecrets.SecretPair {
	var out []projectsecrets.SecretPair
	seen := map[string]bool{}
	if a.SecretResolver != nil {
		for _, p := range a.SecretResolver.Secrets() {
			if p.Value == "" || seen[p.Value] {
				continue
			}
			seen[p.Value] = true
			out = append(out, p)
		}
	}
	if a.ProjectSecrets == nil || a.cfg.Secrets == nil {
		return out
	}
	wss, err := a.Workspaces.All()
	if err != nil {
		return out
	}
	for _, w := range wss {
		entries, err := a.ProjectSecrets.List(w.ID)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Provider != projectsecrets.ProviderVault || !e.HasValue {
				continue
			}
			b, err := a.cfg.Secrets.Get(projectsecrets.SecretKey(w.ID, e.Name))
			if err != nil || len(b) == 0 {
				continue
			}
			if seen[string(b)] {
				continue
			}
			seen[string(b)] = true
			out = append(out, projectsecrets.SecretPair{Name: e.Name, Value: string(b)})
		}
	}
	return out
}

// projectSecretValuesForDiag returns every project secret value, failing
// closed when the credential store cannot be read.
func (a *App) projectSecretValuesForDiag() ([][]byte, error) {
	var out [][]byte
	if a.SecretResolver != nil {
		for _, p := range a.SecretResolver.Secrets() {
			if p.Value != "" {
				out = append(out, []byte(p.Value))
			}
		}
	}
	if a.ProjectSecrets == nil || a.cfg.Secrets == nil {
		return out, nil
	}
	wss, err := a.Workspaces.All()
	if err != nil {
		return nil, err
	}
	for _, w := range wss {
		entries, err := a.ProjectSecrets.List(w.ID)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.Provider != projectsecrets.ProviderVault {
				continue
			}
			b, err := a.cfg.Secrets.Get(projectsecrets.SecretKey(w.ID, e.Name))
			if errors.Is(err, credentials.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if len(b) > 0 {
				out = append(out, b)
			}
		}
	}
	return out, nil
}

// rememberProjectSecretValues records any project secret already stored so
// other components can mask it before it is first resolved.
func (a *App) rememberProjectSecrets(workspaceID string) {
	if a.SecretResolver == nil || a.ProjectSecrets == nil || a.cfg.Secrets == nil {
		return
	}
	entries, err := a.ProjectSecrets.List(workspaceID)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Provider != projectsecrets.ProviderVault || !e.HasValue {
			continue
		}
		if b, err := a.cfg.Secrets.Get(projectsecrets.SecretKey(workspaceID, e.Name)); err == nil && len(b) > 0 {
			a.SecretResolver.RememberDistinct(e.Name, string(b))
		}
	}
}

// ProjectSecretsReadyForArchive reports whether every project secret of a
// workspace is known in this process, so transcript outputs can be archived
// without leaking values that were never resolved after a restart.
func (a *App) ProjectSecretsReadyForArchive(workspaceID string) bool {
	if a == nil || a.ProjectSecrets == nil {
		return true
	}
	entries, err := a.ProjectSecrets.List(workspaceID)
	if err != nil {
		return false
	}
	if len(entries) == 0 {
		return true
	}
	if a.SecretResolver != nil && a.SecretResolver.ResolvedAll(workspaceID) {
		return true
	}
	// Host-vault literals are preloaded from the keychain without a
	// provider login, so a workspace with only those can still be redacted
	// after a restart.
	a.rememberProjectSecrets(workspaceID)
	for _, e := range entries {
		if e.Provider != projectsecrets.ProviderVault {
			return false
		}
		if e.HasValue && a.cfg.Secrets != nil {
			// A locked keychain leaves the value unknown, so unmasked.
			if _, err := a.cfg.Secrets.Get(projectsecrets.SecretKey(workspaceID, e.Name)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
				return false
			}
		}
	}
	return true
}

func projectSecretKey(workspaceID, name string) string {
	return projectsecrets.SecretKey(workspaceID, strings.ToUpper(strings.TrimSpace(name)))
}
