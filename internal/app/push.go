package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// pushTarget is one phone's subscription.
type pushTarget struct {
	Token     string    `json:"token"`
	PublicKey string    `json:"publicKey"`
	Expires   time.Time `json:"expires"`
	// Mute holds the categories the phone turned off.
	Mute []string `json:"mute,omitempty"`
}

// pushLife is how long a subscription holds without the phone coming back.
const pushLife = 30 * 24 * time.Hour

// pushState is the phones' subscriptions and the alerts on their way to them.
// taskAlerts' lock guards all but saving.
type pushState struct {
	loaded  bool
	targets map[string]pushTarget // by device id
	queue   []pushJob             // oldest first
	workers int
	saving  sync.Mutex // orders the writes of the file
}

type pushJob struct {
	device, category string
	body             pushBody
	at               time.Time
}

// pushBody is one request to the push service, less the token. An older
// service reads message only.
type pushBody struct {
	Token   string    `json:"token"`
	Message string    `json:"message"`
	Data    *pushData `json:"data,omitempty"`
	// ID lets Apple replace an alert that a repeated request sent twice.
	ID string `json:"id,omitempty"`
}

// pushData lets the phone find out what an alert is about. Opaque ids only:
// never a name, title, prompt, command or path.
type pushData struct {
	Device    string `json:"d,omitempty"`
	Workspace string `json:"w,omitempty"`
	Session   string `json:"s,omitempty"`
	Kind      string `json:"k,omitempty"`
	Request   string `json:"r,omitempty"`
	Bot       string `json:"b,omitempty"`
	Waiting   int    `json:"n,omitempty"`
}

const (
	pushWorkers = 8
	maxPushJobs = 256
	// maxPushText is what the service takes, counted as JavaScript does.
	maxPushText = 100
	// maxPushAge is as long as the service has Apple keep an alert.
	maxPushAge = 10 * time.Minute
)

// pushBackoff is how long to wait before each further try.
var pushBackoff = []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second}

// pushID is what the service takes as an id; anything else stays here.
var pushID = regexp.MustCompile(`^[A-Za-z0-9._:@+=-]{1,128}$`)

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

func pushKind(alert mesh.TaskAlert) string {
	switch alert.Kind {
	case mesh.AlertApproval, mesh.AlertQuestion, mesh.AlertDone:
		return alert.Kind
	case mesh.AlertFailed, mesh.AlertStopped:
		return "failed"
	case mesh.AlertStarted, mesh.AlertFollowUp:
		return "progress"
	}
	return "other"
}

// pushText cuts s to what the service takes: 100 UTF-16 units.
func pushText(s string) string {
	if len(utf16.Encode([]rune(s))) <= maxPushText {
		return s
	}
	n := 1 // the ellipsis
	for i, r := range s {
		if n += utf16.RuneLen(r); n > maxPushText {
			return s[:i] + "…"
		}
	}
	return s
}

func (a *App) pushTargetsPath() string {
	if a.Layout.Root == "" {
		return ""
	}
	return filepath.Join(a.Layout.Root, "push-targets.json")
}

// pushTargetsLocked is the subscriptions, read back after a restart. The
// caller holds a.alerts.
func (a *App) pushTargetsLocked() map[string]pushTarget {
	p := &a.alerts.push
	if p.loaded {
		return p.targets
	}
	p.loaded, p.targets = true, map[string]pushTarget{}
	path := a.pushTargetsPath()
	if path == "" {
		return p.targets
	}
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &p.targets)
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("读取推送订阅失败: %v", err)
	}
	if p.targets == nil {
		p.targets = map[string]pushTarget{}
	}
	return p.targets
}

func (a *App) savePushTargets() error {
	path := a.pushTargetsPath()
	if path == "" {
		return nil
	}
	p := &a.alerts.push
	p.saving.Lock()
	defer p.saving.Unlock()
	a.alerts.Lock()
	b, err := json.Marshal(a.pushTargetsLocked())
	a.alerts.Unlock()
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, b, 0o600)
}

// dropPushTarget forgets device's subscription if it is still t.
func (a *App) dropPushTarget(device string, t pushTarget) {
	a.alerts.Lock()
	targets := a.pushTargetsLocked()
	now, ok := targets[device]
	same := ok && now.Token == t.Token && now.PublicKey == t.PublicKey
	if same {
		delete(targets, device)
	}
	a.alerts.Unlock()
	if same {
		if err := a.savePushTargets(); err != nil {
			log.Printf("保存推送订阅失败: %v", err)
		}
	}
}

// Register only the caller's own subscription over the paired connection.
// A blank token opts out.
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
	t := pushTarget{Token: token, PublicKey: peer.PublicKey, Expires: a.now().Add(pushLife)}
	for _, c := range []string{pushNeedsYou, pushDone, pushFailed, pushProgress, pushOther} {
		if slices.Contains(p.Mute, c) {
			t.Mute = append(t.Mute, c)
		}
	}
	a.alerts.Lock()
	targets := a.pushTargetsLocked()
	if token == "" {
		delete(targets, peer.DeviceID)
	} else {
		targets[peer.DeviceID] = t
	}
	a.alerts.Unlock()
	if err := a.savePushTargets(); err != nil {
		log.Printf("保存推送订阅失败: %v", err)
		if token == "" {
			// It would come back with the next start: have the phone say so.
			return nil, errors.New("电脑没能保存关闭推送的设置，请重试")
		}
	}
	// The phone tells from this that its choice of categories is applied here.
	return map[string]bool{"filters": true}, nil
}

// pushAlert queues alert for the phones that want it. It never waits on the
// network; when too many are on their way the oldest gives way.
func (a *App) pushAlert(alert mesh.TaskAlert) {
	message := alert.Push
	if message == "" {
		message = alert.Message
	}
	body := pushBody{Message: pushText(message), Data: a.pushDataOf(alert), ID: alert.ID}
	category := pushCategory(alert)
	a.alerts.Lock()
	defer a.alerts.Unlock()
	p := &a.alerts.push
	targets := a.pushTargetsLocked()
	for device, t := range targets {
		if !a.now().Before(t.Expires) {
			delete(targets, device) // the file loses it with the next save
			continue
		}
		if slices.Contains(t.Mute, category) {
			continue
		}
		if len(p.queue) >= maxPushJobs {
			p.queue = p.queue[1:]
		}
		p.queue = append(p.queue, pushJob{device: device, category: category, body: body, at: a.now()})
		if p.workers < pushWorkers {
			p.workers++
			go a.pushWorker()
		}
	}
}

func (a *App) pushDataOf(alert mesh.TaskAlert) *pushData {
	id := func(s string) string {
		if pushID.MatchString(s) {
			return s
		}
		return ""
	}
	d := &pushData{Workspace: id(alert.Workspace), Session: id(alert.Session), Kind: pushKind(alert), Request: id(alert.Request), Bot: id(alert.Bot)}
	if a.Identity != nil {
		d.Device = id(a.Identity.ID)
	}
	if a.remote != nil {
		d.Waiting = a.remote.waiting()
	}
	return d
}

// waiting counts the approvals and questions nobody has answered.
func (b *remoteBroker) waiting() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, e := range b.approvals {
		if !e.answered {
			n++
		}
	}
	for _, e := range b.questions {
		if !e.answered {
			n++
		}
	}
	return n
}

// pushWorker sends what is queued and ends.
func (a *App) pushWorker() {
	p := &a.alerts.push
	for {
		a.alerts.Lock()
		if len(p.queue) == 0 {
			p.workers--
			a.alerts.Unlock()
			return
		}
		job := p.queue[0]
		p.queue = p.queue[1:]
		a.alerts.Unlock()
		for try := 0; a.sendPush(job, nil) && try < len(pushBackoff); try++ {
			time.Sleep(pushBackoff[try]) // sleep: the service or the network failed, let it recover
		}
	}
}

// sendPush sends job, if its phone may still have it. It reports whether to
// try again: the network or the service failed for now.
func (a *App) sendPush(job pushJob, transport http.RoundTripper) (again bool) {
	if a.Mesh == nil || a.Mesh.Peers == nil || a.now().Sub(job.at) > maxPushAge {
		return false
	}
	a.alerts.Lock()
	t, ok := a.pushTargetsLocked()[job.device]
	a.alerts.Unlock()
	if !ok || slices.Contains(t.Mute, job.category) {
		return false
	}
	peer, ok, err := a.Mesh.Peers.Get(job.device)
	if err != nil {
		return false
	}
	if !ok || peer.Role == mesh.RoleReadOnly || peer.PublicKey != t.PublicKey || !a.now().Before(t.Expires) {
		a.dropPushTarget(job.device, t)
		return false
	}
	if a.Mesh.Peers.IsRevoked(job.device) {
		return false
	}
	provider := a.pushProvider()
	if provider.URL == "" {
		return false
	}
	body := job.body
	body.Token = t.Token
	raw, err := json.Marshal(body)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.URL, bytes.NewReader(raw))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+provider.Secret)
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return true
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		a.dropPushTarget(job.device, t)
	}
	return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
}
