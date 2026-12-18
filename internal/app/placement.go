package app

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Placement (ADR 0012 design 4): each device reports what it can do for
// bots; before a card's work starts, the bot's home filters the devices by
// hard conditions the bot cannot change, ranks the rest by the hint in the
// design, and the bot picks one of them and says why.

// placementCache holds the facts that cost a process or a disk call.
type placementCache struct {
	mu      sync.Mutex
	at      time.Time
	power   string
	load    float64
	free    int64
	remotes map[string]string // workspace dir -> origin url
}

var factsCache placementCache

const factsTTL = 20 * time.Second

// placementFacts are this device's facts for bots.
func (a *App) placementFacts() *mesh.Placement {
	s, _ := a.Settings()
	p := &mesh.Placement{Switch: s.Bots.Allow, Sandbox: a.Sandboxes.Kind(), Labels: append([]string(nil), s.Bots.Labels...)}
	for _, pi := range a.AvailableRuntimes() {
		if pi.Kind == alrt.KindIndex {
			continue
		}
		p.Executors = append(p.Executors, mesh.ExecutorFact{Kind: pi.Kind, Title: pi.Title, Ready: pi.Ready})
	}
	p.Secrets, _ = a.BotSecrets()
	p.Work = a.workFact()
	wss, _ := a.Workspaces.All()

	factsCache.mu.Lock()
	if time.Since(factsCache.at) > factsTTL || factsCache.remotes == nil {
		factsCache.power = devicePower()
		factsCache.load = deviceLoad()
		factsCache.free = freeDisk(a.Layout.Root)
		factsCache.remotes = map[string]string{}
		for _, w := range wss {
			factsCache.remotes[w.Dir] = gitOrigin(w.Dir)
		}
		factsCache.at = time.Now()
	}
	p.Power, p.Load, p.FreeDisk = factsCache.power, factsCache.load, factsCache.free
	for _, w := range wss {
		if w.OwnerName() != workspace.Personal {
			continue // org workspaces: personal bots never run there (design 8)
		}
		r, ok := factsCache.remotes[w.Dir]
		if !ok {
			r = gitOrigin(w.Dir)
			factsCache.remotes[w.Dir] = r
		}
		p.Workspaces = append(p.Workspaces, mesh.WorkspaceFact{ID: w.ID, Name: w.Name, Path: w.Dir, Remote: r})
	}
	factsCache.mu.Unlock()
	return p
}

func gitOrigin(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return ""
	}
	return publicRemote(strings.TrimSpace(string(out)))
}

// publicRemote is a git remote without anything that may be a credential:
// no user info, query or fragment (a token can sit in any of them).
func publicRemote(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		// scp-like user@host:path: keep host and path.
		if at := strings.LastIndex(raw, "@"); at >= 0 && !strings.Contains(raw, "://") {
			return raw[at+1:]
		}
		return raw
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

// botsAllowed is the device switch: "on" and "off" say it; unset is on for
// the device itself and same-account devices, off for devices only paired
// (ADR 0012 open question 3).
func botsAllowed(sw string, self bool, peer *mesh.TrustedPeer) bool {
	switch sw {
	case "on":
		return true
	case "off":
		return false
	}
	if self {
		return true
	}
	return sameAccount(peer)
}

// sameAccount reports whether a peer is trusted through the owner's own
// account, not only paired with a code.
func sameAccount(peer *mesh.TrustedPeer) bool {
	return peer != nil && peer.AuthProvider != "" && peer.AuthProvider != "pairing-code"
}

// devicesOwnWhy is the hard condition of the organisation's policy
// alcove_bots.devices: own: bots run only on the member's own devices (this
// one and the same-account ones), not on devices only paired.
const devicesOwnWhy = "组织策略只允许在本人同账号的设备上跑 bot（alcove_bots.devices: own）"

// devicesOwnRefuses is why this device's organisation (alcove_bots.devices:
// own) keeps its bots off device now, "" when device may run them: this
// device, or one the mesh trusts through the owner's account.
func (a *App) devicesOwnRefuses(device string) string {
	if device == a.Identity.ID || !a.botPolicy().DevicesOwn {
		return ""
	}
	if a.Mesh != nil {
		if p, ok, err := a.Mesh.Peers.Get(device); err == nil && ok && sameAccount(p) {
			return ""
		}
	}
	return devicesOwnWhy
}

// HandNeeds is what a card's work needs of a device beyond the bot's own
// definition: the executors it will start.
type HandNeeds struct {
	Executors []string `json:"executors,omitempty"`
}

// CandidateDevice is one device that may take the card, with its facts and
// the reason the hint gives for it.
type CandidateDevice struct {
	Device     string          `json:"device"`
	DeviceName string          `json:"deviceName"`
	Reason     string          `json:"reason"`
	Facts      *mesh.Placement `json:"facts"`
	score      int
}

// Placements are the candidates, best first, and the devices left out.
type Placements struct {
	Candidates []CandidateDevice `json:"candidates"`
	Excluded   []board.Candidate `json:"excluded"`
}

// deviceView is one device as placement sees it now.
type deviceView struct {
	id, name string
	self     bool
	peer     *mesh.TrustedPeer
	online   bool
	facts    *mesh.Placement
}

// placementDevices are this device and every trusted peer, asked for its
// facts now (a peer that does not answer is offline).
func (a *App) placementDevices(ctx context.Context) []deviceView {
	out := []deviceView{{id: a.Identity.ID, name: a.Identity.Device, self: true, online: true, facts: a.placementFacts()}}
	if a.Mesh == nil {
		return out
	}
	statuses, err := a.Mesh.PeerStatuses()
	if err != nil {
		return out
	}
	views := make([]deviceView, len(statuses))
	var wg sync.WaitGroup
	for i, ps := range statuses {
		p := ps.Peer
		views[i] = deviceView{id: p.DeviceID, name: p.DeviceName, peer: &p}
		if p.ControllerOnly || p.Role != mesh.RoleFull || p.DeviceID == a.Identity.ID {
			continue
		}
		wg.Add(1)
		go func(v *deviceView) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			rc, err := a.Mesh.Connect(cctx, v.id)
			if err != nil {
				return
			}
			var snap mesh.Snapshot
			if err := rc.Call(cctx, mesh.MethodSnapshot, nil, &snap); err != nil {
				return
			}
			v.online = true
			if snap.Device.DeviceName != "" {
				v.name = snap.Device.DeviceName
			}
			v.facts = snap.Device.Placement
		}(&views[i])
	}
	wg.Wait()
	return append(out, views...)
}

// handDevices is hands.devices: "any" (nil), "home", or device ids.
func handDevices(d bots.Hands) (home bool, ids []string) {
	switch v := d.Devices.(type) {
	case string:
		return v == "home", nil
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				ids = append(ids, s)
			}
		}
		return false, ids
	case []string:
		return false, v
	}
	return false, nil
}

// whyNot lists the hard conditions dv fails for bot b's card c (design 4);
// none means it is a candidate.
func (a *App) whyNot(dv deviceView, b bots.Bot, c board.Card, needs HandNeeds) []string {
	var why []string
	switch {
	case dv.peer != nil && dv.peer.ControllerOnly:
		return []string{"手机只遥控别的设备，不跑任务"}
	case dv.peer != nil && dv.peer.Role != mesh.RoleFull:
		return []string{"只读配对的设备，不接受遥控"}
	case !dv.online:
		return []string{"离线"}
	case dv.facts == nil:
		return []string{"这台设备的 Alcove 版本不报告设备事实"}
	}
	f := dv.facts
	if !dv.self && !sameAccount(dv.peer) && a.botPolicy().DevicesOwn {
		why = append(why, devicesOwnWhy)
	}
	if !botsAllowed(f.Switch, dv.self, dv.peer) {
		if f.Switch == "off" {
			why = append(why, "「允许 bot 在这台设备上运行」关着")
		} else {
			why = append(why, "只配对、不同账号的设备，「允许 bot 在这台设备上运行」没打开")
		}
	}
	onlyHome, ids := handDevices(b.Hands)
	if onlyHome && dv.id != b.Home {
		why = append(why, "这个 bot 只在它自己的设备上干活")
	}
	if len(ids) > 0 && !slices.Contains(ids, dv.id) {
		why = append(why, "不在这个 bot 能去的设备里")
	}
	if c.Device != "" && c.Device != "auto" && c.Device != dv.id {
		why = append(why, "主人给这张卡片指定了别的设备")
	}
	if b.Hands.Sandbox && (f.Sandbox == "" || f.Sandbox == "none") {
		why = append(why, "不支持沙盒")
	}
	for _, ex := range needs.Executors {
		// Index is never advertised to peers in placementFacts.
		if ex == alrt.KindIndex {
			if !dv.self || !a.executorReady(dv.id, b.ID, ex) {
				why = append(why, "Index 只能在已授权的 Bot 所在的本机运行")
			}
			continue
		}
		found := false
		for _, e := range f.Executors {
			if e.Kind == ex {
				found = true
				if !e.Ready {
					why = append(why, "执行者 "+ex+" 没登录")
				}
			}
		}
		if !found {
			why = append(why, "没装执行者 "+ex)
		}
	}
	switch {
	case c.WorkspaceID == "":
	case b.ID == OrgCodeID || a.memberIssueCard(c):
		// An organisation Issue's card is bound to the repository's
		// workspace here, which the facts leave out (they list the
		// workspaces personal bots may use): it runs only where that is,
		// for a member's own bot too (orgissues.go).
		if !dv.self || !a.orgWorkspaceHere(c.WorkspaceID) {
			why = append(why, "卡片的组织仓库工作区不在这台设备上")
		}
	case !slices.ContainsFunc(f.Workspaces, func(w mesh.WorkspaceFact) bool { return w.ID == c.WorkspaceID }):
		why = append(why, "卡片的工作区不在这台设备上")
	}
	for _, s := range b.Permissions.Secrets {
		if !slices.Contains(f.Secrets, s) {
			why = append(why, "没有密钥「"+s+"」（密钥不离开所在的设备）")
		}
	}
	return why
}

// rank scores a candidate by the hint (design 4): the workspace's device,
// then the device the owner last chose for this bot, then a plugged-in idle
// desktop, then the home; it returns the score and the reason it gives.
func (a *App) rank(dv deviceView, b bots.Bot, c board.Card) (int, string) {
	score := 0
	var reasons []string
	f := dv.facts
	if c.WorkspaceID != "" {
		for _, w := range f.Workspaces {
			if w.ID == c.WorkspaceID {
				score += 8
				reasons = append(reasons, fmt.Sprintf("工作区「%s」在那台上", w.Name))
			}
		}
	}
	if a.lastOwnerDevice(b.ID) == dv.id {
		score += 4
		reasons = append(reasons, "你上次给它的卡片指定过这台")
	}
	busy, whyBusy := a.deviceBusy(dv)
	score -= busy
	if busy == 0 && f.Power != "battery" && f.Load < 0.5 {
		score += 2
		reasons = append(reasons, "它插着电、现在空闲")
	}
	if dv.id == b.Home {
		score++
		reasons = append(reasons, "这是它的设备")
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "符合全部硬条件")
	}
	if whyBusy != "" {
		reasons = append(reasons, whyBusy)
	}
	return score, strings.Join(reasons, "，")
}

// placements filters and ranks the devices for bot b's card c.
func (a *App) placements(ctx context.Context, b bots.Bot, c board.Card, needs HandNeeds, skip string) Placements {
	out := Placements{Candidates: []CandidateDevice{}, Excluded: []board.Candidate{}}
	for _, dv := range a.placementDevices(ctx) {
		why := a.whyNot(dv, b, c, needs)
		if dv.id == skip && len(why) == 0 {
			why = []string{"刚从这台换走"}
		}
		if len(why) > 0 {
			out.Excluded = append(out.Excluded, board.Candidate{Device: dv.id, DeviceName: dv.name, Why: why})
			continue
		}
		score, reason := a.rank(dv, b, c)
		out.Candidates = append(out.Candidates, CandidateDevice{Device: dv.id, DeviceName: dv.name, Reason: reason, Facts: dv.facts, score: score})
	}
	sort.SliceStable(out.Candidates, func(i, j int) bool {
		if out.Candidates[i].score != out.Candidates[j].score {
			return out.Candidates[i].score > out.Candidates[j].score
		}
		if x, y := workOf(out.Candidates[i].Facts), workOf(out.Candidates[j].Facts); x != y {
			return x < y
		}
		return out.Candidates[i].DeviceName < out.Candidates[j].DeviceName
	})
	return out
}

// candidateList is what a card keeps of a placement: every device, OK or why not.
func (p Placements) candidateList() []board.Candidate {
	var out []board.Candidate
	for _, c := range p.Candidates {
		out = append(out, board.Candidate{Device: c.Device, DeviceName: c.DeviceName, OK: true, Why: []string{c.Reason}})
	}
	return append(out, p.Excluded...)
}
