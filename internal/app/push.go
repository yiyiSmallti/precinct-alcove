package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

type pushTarget struct {
	token, publicKey string
	expires          time.Time
	// mute holds the categories the phone turned off, as ",done,other,".
	mute string
}

// Categories of alerts a phone can turn off. Newer kinds are filed by the
// computer, so a phone needs to know these names only.
const (
	pushNeedsYou = "needsYou"
	pushDone     = "done"
	pushFailed   = "failed"
	pushProgress = "progress"
	pushOther    = "other"
)

func pushCategory(alert mesh.TaskAlert) string {
	switch alert.Kind {
	case mesh.AlertApproval, mesh.AlertQuestion:
		return pushNeedsYou
	case mesh.AlertDone:
		return pushDone
	case mesh.AlertFailed, mesh.AlertStopped:
		return pushFailed
	case mesh.AlertStarted, mesh.AlertFollowUp:
		return pushProgress
	}
	if alert.NeedsUser {
		return pushNeedsYou
	}
	return pushOther
}

type pushProvider struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

// A partial environment override must never redirect a stored secret.
func (a *App) pushProvider() pushProvider {
	c := pushProvider{URL: os.Getenv("ALCOVE_PUSH_URL"), Secret: os.Getenv("ALCOVE_PUSH_SECRET")}
	if c.URL == "" && c.Secret == "" && a.Layout.Root != "" {
		path := filepath.Join(a.Layout.Root, "push-provider.json")
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return pushProvider{}
		}
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &c) != nil {
			return pushProvider{}
		}
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || c.Secret == "" {
		return pushProvider{}
	}
	return c
}

// Register only the caller's own subscription over the paired connection.
// A blank token opts out. A host restart forgets all subscriptions.
func (a *App) registerPush(peer mesh.TrustedPeer, raw json.RawMessage) (any, error) {
	var p struct {
		Token *string `json:"token"`
		// Mute is absent from older phones, which get every alert.
		Mute []string `json:"mute"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Token == nil || peer.DeviceID == "" || peer.PublicKey == "" {
		return nil, invalidParams("缺少推送注册信息")
	}
	token := *p.Token
	if token != "" {
		if len(token) < 32 || len(token) > 256 {
			return nil, invalidParams("无效的推送标识")
		}
		if _, err := hex.DecodeString(token); err != nil {
			return nil, invalidParams("无效的推送标识")
		}
		if a.pushProvider().URL == "" {
			return nil, errors.New("电脑尚未配置推送服务")
		}
	}
	var mute strings.Builder
	for _, c := range []string{pushNeedsYou, pushDone, pushFailed, pushProgress, pushOther} {
		if slices.Contains(p.Mute, c) {
			mute.WriteString("," + c + ",")
		}
	}
	a.alerts.Lock()
	defer a.alerts.Unlock()
	if a.alerts.targets == nil {
		a.alerts.targets = map[string]pushTarget{}
	}
	if token == "" {
		delete(a.alerts.targets, peer.DeviceID)
	} else {
		a.alerts.targets[peer.DeviceID] = pushTarget{token, peer.PublicKey, a.now().Add(7 * 24 * time.Hour), mute.String()}
	}
	// The phone tells from this that its choice of categories is applied here.
	return map[string]bool{"filters": true}, nil
}

func (a *App) pushAlert(alert mesh.TaskAlert) {
	category := "," + pushCategory(alert) + ","
	a.alerts.Lock()
	defer a.alerts.Unlock()
	for id, t := range a.alerts.targets {
		if !a.now().Before(t.expires) {
			delete(a.alerts.targets, id)
			continue
		}
		if strings.Contains(t.mute, category) {
			continue
		}
		if a.alerts.slots == nil {
			a.alerts.slots = make(chan struct{}, 8)
		}
		select {
		case a.alerts.slots <- struct{}{}:
			go func() {
				defer func() { <-a.alerts.slots }()
				a.sendPush(id, t, alert.Message, nil)
			}()
		default: // Never block the runtime on the network.
		}
	}
}

func (a *App) sendPush(id string, t pushTarget, message string, transport http.RoundTripper) {
	if a.Mesh == nil || a.Mesh.Peers == nil || a.Mesh.Peers.IsRevoked(id) {
		return
	}
	peer, ok, err := a.Mesh.Peers.Get(id)
	if err != nil || !ok || peer.Role == mesh.RoleReadOnly || peer.PublicKey != t.publicKey {
		return
	}
	a.alerts.Lock()
	current := a.alerts.targets[id] == t
	a.alerts.Unlock()
	if !current {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"token": t.token, "message": message})
	provider := a.pushProvider()
	if provider.URL == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.URL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+provider.Secret)
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		a.alerts.Lock()
		if a.alerts.targets[id] == t {
			delete(a.alerts.targets, id)
		}
		a.alerts.Unlock()
	}
}
