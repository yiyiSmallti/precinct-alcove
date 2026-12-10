package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
)

// An email account's group secret S is issued by the email auth service
// (services/signal/PROTOCOL.md §8.1): every device that verified the same
// email gets the same S, passphrase or not. It comes with the login and is
// refreshed once a day; while the service rotates its key it issues two,
// the current one first.

const emailGroupSecretName = "email-group-secrets"

// emailGroupRefresh is how often the secrets are fetched again.
const emailGroupRefresh = 24 * time.Hour

// emailGroupHTTP is the client used for the auth service (tests).
var emailGroupHTTP *http.Client

// emailGroupState is what the auth service last issued, kept in the
// secret store.
type emailGroupState struct {
	AccountKey string                  `json:"accountKey"`
	Secrets    []auth.EmailGroupSecret `json:"secrets"`
	FetchedAt  time.Time               `json:"fetchedAt"`
}

// emailGroupSecret is the AccountSecretSource of an email account.
type emailGroupSecret struct{ m *Manager }

func (e emailGroupSecret) AccountSecrets() [][]byte {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	b := e.m.binding
	if b == nil || e.m.emailGroup.AccountKey != b.AccountKey {
		return nil
	}
	var out [][]byte
	for _, g := range e.m.emailGroup.Secrets {
		out = append(out, append([]byte(nil), g.Secret...))
	}
	return out
}

func (m *Manager) loadEmailGroup() {
	if m.Secrets == nil {
		return
	}
	raw, err := m.Secrets.Get(emailGroupSecretName)
	if err != nil || len(raw) == 0 {
		return
	}
	var st emailGroupState
	if json.Unmarshal(raw, &st) == nil {
		m.emailGroup = st
	}
}

// setEmailGroup keeps what the auth service issued for accountKey and
// reports whether the current secret changed (the desktop then lists
// itself in the new group).
func (m *Manager) setEmailGroup(accountKey string, list []auth.EmailGroupSecret) (changed bool) {
	st := emailGroupState{AccountKey: accountKey, Secrets: list, FetchedAt: time.Now().UTC()}
	m.mu.Lock()
	old := m.emailGroup
	m.emailGroup = st
	m.mu.Unlock()
	if m.Secrets != nil {
		if raw, err := json.Marshal(st); err == nil {
			_ = m.Secrets.Set(emailGroupSecretName, raw)
		}
	}
	current := func(s emailGroupState) string {
		if len(s.Secrets) == 0 {
			return ""
		}
		return s.AccountKey + "/" + s.Secrets[0].Kid + "/" + string(s.Secrets[0].Secret)
	}
	return current(old) != current(st)
}

func (m *Manager) clearEmailGroup() {
	m.mu.Lock()
	m.emailGroup = emailGroupState{}
	m.mu.Unlock()
	if m.Secrets != nil {
		_ = m.Secrets.Delete(emailGroupSecretName)
	}
}

// refreshEmailGroup fetches the email account's group secrets with its
// attestation. A service that issues none turns the group off for the
// account; a network failure keeps what there was.
func (m *Manager) refreshEmailGroup(ctx context.Context) error {
	b := m.AccountBinding()
	if b == nil || b.Provider != auth.ProviderEmail || b.Claim.Attestation == nil {
		return nil
	}
	list, err := auth.FetchEmailGroupSecrets(ctx, b.Claim.Attestation, m.PrivateKey, emailGroupHTTP)
	if err != nil && !errors.Is(err, auth.ErrEmailGroupUnavailable) {
		return err
	}
	if now := m.AccountBinding(); now == nil || now.AccountKey != b.AccountKey {
		return nil // rebound meanwhile
	}
	if m.setEmailGroup(b.AccountKey, list) {
		m.reregisterPunch()
	}
	return nil
}

// emailGroupStale reports whether the secrets are due for a refresh.
func (m *Manager) emailGroupStale() bool {
	b := m.AccountBinding()
	if b == nil || b.Provider != auth.ProviderEmail || b.Claim.Attestation == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.emailGroup.AccountKey != b.AccountKey || time.Since(m.emailGroup.FetchedAt) >= emailGroupRefresh
}

// runEmailGroupRefresh refreshes the secrets when due, checking hourly
// (and right away), until ctx ends.
func (m *Manager) runEmailGroupRefresh(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if m.emailGroupStale() {
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := m.refreshEmailGroup(rctx); err != nil {
				log.Printf("mesh group: refreshing the email group secret: %v", err)
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
