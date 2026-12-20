//go:build e2e

// ADR 0012 B4: a bot's brain on its home, its hands on another device.
// Three separate Alcove instances on loopback, each with its own data
// directory, reach one another only through a blind relay, each over a
// "cable" of its own (a TCP forwarder the test can cut, so a device goes
// offline while its processes keep running):
//
//   - A is the home of the bots "coder" (sandbox, may use Codex) and
//     "reporter" (sandbox, needs the secret github-token, stored on A only).
//     Their brain is the fake plugin with the bots capability; the test
//     speaks for it through the real sidecar protocol (devices.candidates,
//     sandbox.open, card.task.start), as the bot engine does.
//   - B holds the workspace the first card is bound to, a fake Codex
//     executor (a real runtime process), and its switch "允许 bot 在这台
//     设备上运行" turned on (paired by code, so it is off by default).
//   - C is a full desktop Alcove with the switch turned off; a phone
//     (controller-only peer) is paired with A too.
//
// Ways this can fail, each checked below:
//  1. The card whose workspace is on B is not placed on B, or the bot's
//     reason is missing from the conversation, the card has no device
//     label, or B shows no banner.
//  2. 停止 on B's banner does not stop the work, or the card never returns
//     to 等你.
//  3. With Codex running on B, the card returns to 等你 while B's Codex
//     process is still alive.
//  4. With B cut off, 停止 lets the card return to 等你 (nothing confirmed
//     it), or 换一台 is still offered; once B is back the executor is not
//     stopped first.
//  5. B cut off mid-run does not put the card in 等你 with why.
//  6. The phone or the switched-off C is ever a candidate, or sandbox.open
//     on C is accepted.
//  7. A card whose bot needs a secret kept only on A goes anywhere but A,
//     or the secret's value shows in what the sandbox gives back.
//  8. 换一台 does not stop on the old device before opening on the new one.
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (the hosts' usual runtime paths; no Index process is started). Writes
// e2e/report/bot-hands.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

// cable forwards one device's connections to the relay; cut drops them all
// and refuses new ones until restore.
type cable struct {
	target string
	mu     sync.Mutex
	addr   string
	ln     net.Listener
	conns  []net.Conn
}

func newCable(t *testing.T, target string) *cable {
	c := &cable{target: target}
	if err := c.listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *cable) listen(addr string) error {
	var ln net.Listener
	var err error
	for i := 0; i < 50; i++ {
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.ln, c.addr = ln, ln.Addr().String()
	c.mu.Unlock()
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", c.target)
			if err != nil {
				in.Close()
				continue
			}
			c.mu.Lock()
			c.conns = append(c.conns, in, out)
			c.mu.Unlock()
			go func() { io.Copy(out, in); out.Close(); in.Close() }()
			go func() { io.Copy(in, out); in.Close(); out.Close() }()
		}
	}()
	return nil
}

func (c *cable) cut() {
	c.mu.Lock()
	ln, conns := c.ln, c.conns
	c.ln, c.conns = nil, nil
	c.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	for _, x := range conns {
		x.Close()
	}
}

func (c *cable) restore() error { return c.listen(c.addr) }

func pidAlive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

func executorPIDs(a *app.App) []int {
	var out []int
	for _, info := range a.RunningRuntimes() {
		if info.Kind == "codex" {
			if process := a.Runtimes.ByID(info.ID); process != nil {
				out = append(out, process.Pid())
			}
		}
	}
	return out
}

func TestBotHands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bot sandboxes need Seatbelt or bubblewrap")
	}
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "ADR 0012 B4：跨设备执行（设备事实、候选与硬条件、sandbox_open、三处告知、停止与换一台、掉线）", file: "bot-hands.md"}
	defer func() {
		r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotHands$' -count=1 -v`（需要 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES；本机回环）。三个隔离数据目录的 Alcove 实例经本机盲转发中继互连，每台一根可拔的“网线”；bot 的大脑是带 bots 能力的假插件，测试经真实的边车协议替它调用 devices.candidates、sandbox.open、card.task.start；B 上的 Codex 是登记为 codex 的假运行时进程。",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	}()

	// The relay and one cable per device.
	rs := relay.NewServer()
	rln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go rs.Serve(rln)
	defer rs.Close()
	cableA, cableB, cableC := newCable(t, rln.Addr().String()), newCable(t, rln.Addr().String()), newCable(t, rln.Addr().String())
	defer cableA.cut()
	defer cableB.cut()
	defer cableC.cut()

	fakeBin := filepath.Join(work, "fakeruntime")
	if out, err := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime").CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	// Linux: the stand-alone sandbox init binary that ships next to Alcove.
	initExe := ""
	if runtime.GOOS == "linux" {
		initExe = filepath.Join(work, sandbox.InitBinary)
		build := exec.Command("go", "build", "-o", initExe, "../cmd/alcove-sandbox-init")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", sandbox.InitBinary, err, out)
		}
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	var notesB []string
	var notesMu sync.Mutex

	start := func(name, dir string, extra func(*app.Config)) *app.App {
		cfg := app.Config{DataDir: filepath.Join(work, dir, "data"), MeshListenAddr: "-", BotRetry: time.Second, TrustedKeys: []ed25519.PublicKey{pub}, SidecarUI: rec, SandboxInit: initExe}
		if extra != nil {
			extra(&cfg)
		}
		a := testApp(t, filepath.Join(work, dir), cfg)
		a.Identity.Device = name
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return a
	}
	devA := start("设备A", "a", nil)
	defer devA.Close()
	devB := start("设备B", "b", func(c *app.Config) {
		c.Notify = func(title, body string) {
			notesMu.Lock()
			notesB = append(notesB, title+"："+body)
			notesMu.Unlock()
		}
	})
	defer devB.Close()
	devC := start("设备C", "c", nil)
	defer devC.Close()
	A, B, C := devA.Identity.ID, devB.Identity.ID, devC.Identity.ID

	setSwitch := func(a *app.App, allow string) {
		s, _ := a.Settings()
		s.Bots.Allow = allow
		if err := a.SaveSettings(s); err != nil {
			t.Fatal(err)
		}
	}
	setSwitch(devB, "on")
	setSwitch(devC, "off")
	devA.Mesh.Configure(ctx, true, cableA.addr)
	devB.Mesh.Configure(ctx, true, cableB.addr)
	devC.Mesh.Configure(ctx, true, cableC.addr)

	// B: a workspace (git) and a Codex executor (the fake runtime).
	repo := filepath.Join(work, "b", "app")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-b", "main"}, {"add", "-A"}, {"commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	wsB, err := devB.CreateWorkspace(ctx, "登录页项目", repo)
	if err != nil {
		t.Fatal(err)
	}
	err = devB.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "codex", Title: "Codex", Plugin: "@precinct/codex", Command: fakeBin,
		Env: []string{"FAKE_RUNTIME_BUSY_MS=600000", "FAKE_RUNTIME_STATUS=1"}})
	if err != nil {
		t.Fatal(err)
	}
	// A runtime launch needs a model credential; the fake one is never called.
	if _, err := devB.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e-hands", ""); err != nil {
		t.Fatal(err)
	}

	// Pairing: B and C with A's codes, through the relay; then every
	// device reaches the others over its own cable.
	pair := func(dev *app.App, own *cable) error {
		code, _, err := devA.Mesh.GeneratePairingCode(5 * time.Minute)
		if err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if _, err := dev.Mesh.PairWithCode(cctx, code); err != nil {
			return err
		}
		p, ok, err := dev.Mesh.Peers.Get(A)
		if err != nil || !ok {
			return fmt.Errorf("A not trusted: %v", err)
		}
		p.RelayAddr = own.addr
		if err := dev.Mesh.Peers.Upsert(*p); err != nil {
			return err
		}
		dev.Mesh.Disconnect(A)
		return nil
	}
	err = errors.Join(pair(devB, cableB), pair(devC, cableC))
	// The phone: a controller-only peer of A.
	phonePub, _, _ := ed25519.GenerateKey(nil)
	phone := mesh.TrustedPeer{DeviceID: "phone-e2e", DeviceName: "手机", PublicKey: base64.StdEncoding.EncodeToString(phonePub), Role: mesh.RoleFull, ControllerOnly: true, PairedAt: time.Now().UTC(), AuthProvider: "pairing-code"}
	if err == nil {
		err = devA.Mesh.Peers.Upsert(phone)
	}
	r.step("三台 Alcove 各自隔离数据目录，经本机中继配对：B、C 用 A 的配对码，另有一部只做控制端的手机", err,
		fmt.Sprintf("A=%s B=%s C=%s", A[:8], B[:8], C[:8]))
	if err != nil {
		return
	}

	// A: the bots, the secret, and the brain.
	if err := devA.SetBotSecret("github-token", []byte("ghp_e2eNotARealToken0042")); err != nil {
		t.Fatal(err)
	}
	seeded, _ := devA.Bots.List()
	for _, b := range seeded {
		devA.RemoveBot(b.ID, true)
	}
	coder := bots.Def{ID: "coder", Name: "编码者", Source: bots.SourceSelf, Home: A, Triggers: []bots.Trigger{{Kind: "card"}},
		Hands: bots.Hands{Sandbox: true, Executors: []string{"codex"}, Devices: "any"}}
	reporter := bots.Def{ID: "reporter", Name: "周报", Source: bots.SourceSelf, Home: A, Triggers: []bots.Trigger{{Kind: "card"}},
		Hands: bots.Hands{Sandbox: true, Devices: "any"}, Permissions: bots.Permissions{Secrets: []string{"github-token"}}}
	for _, d := range []bots.Def{coder, reporter} {
		if _, err := devA.PutBot(d, "---\nname: "+d.Name+"\n---\n你是"+d.Name+"。"); err != nil {
			t.Fatal(err)
		}
	}
	cmdDir := filepath.Join(work, "brain")
	os.MkdirAll(cmdDir, 0o755)
	devA.Sidecars.Env = []string{"FAKE_PLUGIN_CMDDIR=" + cmdDir}
	devA.Sidecars.Services.Log = rec.log
	tgz := pack(t, work, "1.0.0", buildFakePlugin(t, work), func(pj map[string]any) {
		al := pj["alcove"].(map[string]any)
		al["capabilities"] = []any{"bots"}
		al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
	})
	sg, _ := sig.Sign(tgz, priv)
	os.WriteFile(tgz+".sig", []byte(sg), 0o644)
	plan, err := devA.Plugins.Prepare(ctx, tgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("problems: %v", plan.Problems)
	}
	if err == nil {
		_, err = devA.InstallPlugin(ctx, plan)
	}
	if err == nil {
		err = waitFor(devA.Sidecars.HasBotsBrain, 30*time.Second)
	}
	r.step("A 上装假的 bot 大脑（bots 能力）；bot「编码者」「周报」住在 A；密钥 github-token 只存在 A", err, "")
	if err != nil {
		return
	}

	var cmdN atomic.Int32
	brain := func(method string, params any) (json.RawMessage, error) {
		name := fmt.Sprintf("c%03d", cmdN.Add(1))
		raw, _ := json.Marshal(map[string]any{"method": method, "params": params})
		tmp := filepath.Join(cmdDir, name+".tmp")
		os.WriteFile(tmp, raw, 0o644)
		os.Rename(tmp, filepath.Join(cmdDir, name+".json"))
		if err := waitFor(func() bool { _, ok := rec.has("cmd " + name + " "); return ok }, 120*time.Second); err != nil {
			return nil, fmt.Errorf("%s: no answer", method)
		}
		line, _ := rec.has("cmd " + name + " ")
		if rest, ok := strings.CutPrefix(line, "cmd "+name+" ok "); ok {
			return json.RawMessage(rest), nil
		}
		msg, _ := rec.has("cmdmsg " + name + " ")
		return nil, fmt.Errorf("%s: %s %s", method, strings.TrimPrefix(line, "cmd "+name+" "), strings.TrimPrefix(msg, "cmdmsg "+name+" "))
	}
	candidates := func(bot, card string, needs app.HandNeeds) (app.Placements, error) {
		var p app.Placements
		raw, err := brain("devices.candidates", map[string]any{"bot": bot, "cardId": card, "needs": needs})
		if err == nil {
			err = json.Unmarshal(raw, &p)
		}
		return p, err
	}
	open := func(bot, card, device, reason string, needs app.HandNeeds) error {
		_, err := brain("sandbox.open", map[string]any{"bot": bot, "cardId": card, "deviceId": device, "reason": reason, "needs": needs})
		return err
	}
	cardOn := func(a *app.App, id string) board.Card {
		c, _ := a.Board.Get(id)
		return c
	}
	itemOf := func(a *app.App, id string) app.BoardItem {
		for _, it := range a.BoardView() {
			if it.ID == id {
				return it
			}
		}
		return app.BoardItem{}
	}
	// every candidate list must leave out the phone and C (failure 6).
	var neverErr error
	checkNever := func(p app.Placements) {
		for _, c := range p.Candidates {
			if c.Device == phone.DeviceID || c.Device == C {
				neverErr = errors.Join(neverErr, fmt.Errorf("%s was a candidate", c.DeviceName))
			}
		}
	}
	excludedWhy := func(p app.Placements, dev string) string {
		for _, x := range p.Excluded {
			if x.Device == dev {
				return strings.Join(x.Why, "、")
			}
		}
		return ""
	}
	waitState := func(id string, d time.Duration, ok func(board.Card) bool) (board.Card, error) {
		var c board.Card
		err := waitFor(func() bool { c = cardOn(devA, id); return ok(c) }, d)
		if err != nil {
			b, _ := json.Marshal(c)
			err = fmt.Errorf("%w; card %s", err, b)
		}
		return c, err
	}
	// When a card returns to 等你, was every Codex process already gone?
	var watchMu sync.Mutex
	exitedAtWaiting := map[string]string{}
	devA.OnBots = func() {
		cards, _ := devA.Board.List()
		for _, c := range cards {
			if c.State != board.Waiting || c.Hand != nil {
				continue
			}
			watchMu.Lock()
			if _, seen := exitedAtWaiting[c.ID+c.Note]; !seen {
				var alive []string
				for _, pid := range executorPIDs(devB) {
					if pidAlive(pid) {
						alive = append(alive, strconv.Itoa(pid))
					}
				}
				exitedAtWaiting[c.ID+c.Note] = strings.Join(alive, ",")
			}
			watchMu.Unlock()
		}
	}
	// exited reports whether pid and every other Codex process was gone when
	// c returned to 等你. The card is saved a moment before its watchers hear.
	exited := func(c board.Card, pid int) error {
		late := pidAlive(pid)
		alive, seen := "", false
		_ = waitFor(func() bool {
			watchMu.Lock()
			defer watchMu.Unlock()
			alive, seen = exitedAtWaiting[c.ID+c.Note]
			return seen
		}, 5*time.Second)
		if !seen || alive != "" || late {
			return fmt.Errorf("at 等你 still alive: %q (seen %v), pid %d alive %v", alive, seen, pid, late)
		}
		return nil
	}

	// ---- 1. the card bound to B's workspace goes to B, told in three places.
	card1, err := devA.CreateCard(ctx, app.CardInput{Title: "修登录页", Assignee: "coder", WorkspaceID: wsB.ID})
	if err != nil {
		t.Fatal(err)
	}
	err = waitFor(func() bool { _, ok := rec.has("onCardAssigned "); return ok }, 30*time.Second)
	r.step("主人在 A 上建卡「修登录页」交给编码者，绑定 B 上的工作区；卡片经 onCardAssigned 到大脑", err, card1.ID)
	needCodex := app.HandNeeds{Executors: []string{"codex"}}
	p1, err := candidates("coder", card1.ID, needCodex)
	checkNever(p1)
	if err == nil && (len(p1.Candidates) != 1 || p1.Candidates[0].Device != B) {
		err = fmt.Errorf("candidates %+v", p1.Candidates)
	}
	whyA, whyC, whyPhone := excludedWhy(p1, A), excludedWhy(p1, C), excludedWhy(p1, phone.DeviceID)
	if err == nil && (!strings.Contains(whyA, "工作区") || !strings.Contains(whyC, "关着") || !strings.Contains(whyPhone, "手机")) {
		err = fmt.Errorf("excluded A=%q C=%q phone=%q", whyA, whyC, whyPhone)
	}
	var facts *mesh.Placement
	if err == nil {
		facts = p1.Candidates[0].Facts
		if facts == nil || facts.Sandbox == "none" || facts.Switch != "on" || !slices.ContainsFunc(facts.Executors, func(e mesh.ExecutorFact) bool { return e.Kind == "codex" && e.Ready }) ||
			!slices.ContainsFunc(facts.Workspaces, func(w mesh.WorkspaceFact) bool { return w.ID == wsB.ID }) {
			err = fmt.Errorf("B's facts %+v", facts)
		}
	}
	detail := ""
	if len(p1.Candidates) > 0 {
		f := p1.Candidates[0].Facts
		detail = fmt.Sprintf("候选：%s（%s；沙盒 %s、电源 %s、负载 %.2f、空闲磁盘 %d GB）；排除：A「%s」，C「%s」，手机「%s」",
			p1.Candidates[0].DeviceName, p1.Candidates[0].Reason, f.Sandbox, f.Power, f.Load, f.FreeDisk>>30, whyA, whyC, whyPhone)
	}
	r.step("devices.candidates：设备事实经快照的 placement 报来；只有 B 合格，A 缺工作区、C 关了开关、手机只遥控", err, detail)
	if err != nil {
		return
	}
	reason1 := p1.Candidates[0].Reason
	err = open("coder", card1.ID, B, reason1, needCodex)
	var said bots.Message
	if err == nil {
		err = waitFor(func() bool {
			conv, _ := devA.BotConversation(A, "coder")
			for _, m := range conv.Messages {
				if m.Kind == "placement" && strings.Contains(m.Text, "『设备 B』") && strings.Contains(m.Text, reason1) {
					said = m
					return true
				}
			}
			return false
		}, 10*time.Second)
	}
	r.step("sandbox.open 到 B：对话里一句话说明设备和理由", err, said.Text)
	it := itemOf(devA, card1.ID)
	err = nil
	if it.DeviceLabel != "设备B" || it.Hand == nil || it.Hand.Reason != reason1 || len(it.Hand.Candidates) < 4 || it.State != board.Running || !it.CanStop || !it.CanSwitch {
		b, _ := json.Marshal(it)
		err = fmt.Errorf("board item %s", b)
	}
	if err == nil {
		err = waitFor(func() bool { devB.PumpBots(ctx); return itemOf(devB, card1.ID).DeviceLabel == "设备B" }, 20*time.Second)
	}
	r.step("卡片上的设备标签：A 的看板和 B 经快照看到的都是「设备B」，点开有理由和全部候选", err, fmt.Sprintf("标签 %s，候选 %d 台", it.DeviceLabel, len(it.Hand.Candidates)))
	var banner app.Banner
	err = waitFor(func() bool {
		for _, b := range devB.Banners() {
			if b.CardID == card1.ID {
				banner = b
				return true
			}
		}
		return false
	}, 5*time.Second)
	notesMu.Lock()
	notes := strings.Join(notesB, "；")
	notesMu.Unlock()
	if err == nil && (banner.Text != "「编码者」正在这台设备上做「修登录页」" || !strings.Contains(notes, "修登录页")) {
		err = fmt.Errorf("banner %+v, notifications %q", banner, notes)
	}
	r.step("B 上的横幅（带停止），B 不是住处所以还发了一条系统通知", err, banner.Text+" · 通知："+notes)

	// ---- 2. 停止 on B's banner.
	err = devB.StopFromBanner(ctx, card1.ID)
	if err == nil && len(devB.Banners()) != 0 {
		err = fmt.Errorf("banner still there: %+v", devB.Banners())
	}
	var c board.Card
	if err == nil {
		c, err = waitState(card1.ID, 30*time.Second, func(c board.Card) bool { return c.State == board.Waiting && c.Hand == nil })
	}
	r.step("在 B 的横幅上点停止：B 上的手立刻停下、横幅消失；A 上的卡片回「等你」", err, c.Note)

	// ---- 3. Codex on B: the process exits before the card returns.
	err = open("coder", card1.ID, B, reason1, needCodex)
	var started json.RawMessage
	if err == nil {
		started, err = brain("card.task.start", map[string]any{"bot": "coder", "cardId": card1.ID, "executor": "codex", "brief": "修登录页的表单校验"})
	}
	var pid1 int
	if err == nil {
		err = waitFor(func() bool { p := executorPIDs(devB); return len(p) == 1 && pidAlive(p[0]) }, 20*time.Second)
		if p := executorPIDs(devB); len(p) == 1 {
			pid1 = p[0]
		}
	}
	r.step("卡片在 B 上起 Codex（card.task.start → remote.task.start），B 上有 Codex 进程在跑", err, fmt.Sprintf("pid %d · %s", pid1, started))
	if err != nil {
		return
	}
	_, err = devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card1.ID, Action: "stop"})
	if err == nil {
		c, err = waitState(card1.ID, 60*time.Second, func(c board.Card) bool { return c.State == board.Waiting && c.Hand == nil })
	}
	if err == nil {
		err = exited(c, pid1)
	}
	r.step("在 A 上点停止：B 上的 Codex 进程先退出，卡片才回「等你」", err, c.Note)

	// ---- 4. B cut off: 停止中, no 换一台; back → the executor stops first.
	err = open("coder", card1.ID, B, reason1, needCodex)
	if err == nil {
		_, err = brain("card.task.start", map[string]any{"bot": "coder", "cardId": card1.ID, "executor": "codex", "brief": "再修一次"})
	}
	var pid2 int
	if err == nil {
		err = waitFor(func() bool { p := executorPIDs(devB); return len(p) == 1 && p[0] != pid1 && pidAlive(p[0]) }, 20*time.Second)
		if p := executorPIDs(devB); len(p) == 1 {
			pid2 = p[0]
		}
	}
	if err != nil {
		r.step("再开到 B 并起 Codex", err, "")
		return
	}
	cableB.cut()
	_, err = devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card1.ID, Action: "stop"})
	if err == nil {
		c, err = waitState(card1.ID, 40*time.Second, func(c board.Card) bool {
			return c.Hand != nil && c.Hand.State == board.HandStopping && strings.Contains(c.Note, "连不上")
		})
	}
	time.Sleep(3 * time.Second) // a few rounds of the pump: still 停止中
	c = cardOn(devA, card1.ID)
	it = itemOf(devA, card1.ID)
	if err == nil && (c.State == board.Waiting || it.DeviceLabel != "停止中 · 设备B" || it.CanSwitch || it.Column != board.ColDoing) {
		b, _ := json.Marshal(it)
		err = fmt.Errorf("while cut: %s", b)
	}
	var switchErr error
	if err == nil {
		_, switchErr = devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card1.ID, Action: "switch"})
		if switchErr == nil || !strings.Contains(switchErr.Error(), "不可用") {
			err = fmt.Errorf("switch while stopping: %v", switchErr)
		}
	}
	if err == nil && !pidAlive(pid2) {
		err = fmt.Errorf("B's Codex died with the cable")
	}
	r.step("B 断网时点停止：卡片停在「停止中」（看板仍在进行中列），「换一台」不可用；B 上的 Codex 还在跑", err, fmt.Sprintf("%s · 换一台：%v", c.Note, switchErr))
	if err := cableB.restore(); err != nil {
		t.Fatal(err)
	}
	c, err = waitState(card1.ID, 90*time.Second, func(c board.Card) bool { return c.State == board.Waiting && c.Hand == nil })
	if err == nil {
		err = exited(c, pid2)
	}
	r.step("B 回来后先执行停止：B 上的 Codex 退出、沙盒关闭，卡片这才回「等你」", err, c.Note)

	// ---- 5. B drops mid-run: 等你 with why.
	err = open("coder", card1.ID, B, reason1, needCodex)
	if err == nil {
		cableB.cut()
		c, err = waitState(card1.ID, 40*time.Second, func(c board.Card) bool {
			return c.State == board.Waiting && c.Hand != nil && c.Hand.State == board.HandOffline
		})
	}
	if err == nil && !strings.Contains(c.Note, "『设备 B』离线了") {
		err = fmt.Errorf("note %q", c.Note)
	}
	var sw error
	if err == nil {
		_, sw = devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card1.ID, Action: "switch"})
		if sw == nil {
			err = errors.New("switch accepted while B is offline")
		}
	}
	r.step("B 中途断网：卡片进「等你」，写明「『设备 B』离线了」；这时也不能换一台", err, c.Note+" · 换一台："+fmt.Sprint(sw))
	if err := cableB.restore(); err != nil {
		t.Fatal(err)
	}
	c, err = waitState(card1.ID, 90*time.Second, func(c board.Card) bool { return c.Hand != nil && c.Hand.State == board.HandOpen })
	if err == nil {
		_, err = devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card1.ID, Action: "stop"})
	}
	if err == nil {
		c, err = waitState(card1.ID, 60*time.Second, func(c board.Card) bool { return c.State == board.Waiting && c.Hand == nil })
	}
	r.step("B 回来：卡片的手重新连上，再点停止就停下", err, c.Note)

	// ---- 6. switched off and phones: never candidates; C refused outright.
	card2, err := devA.CreateCard(ctx, app.CardInput{Title: "整理笔记", Assignee: "coder"})
	if err != nil {
		t.Fatal(err)
	}
	waitCardAssigned(t, devA, card2.ID) // a hand opens only once the scheduler let the card run
	p2, err := candidates("coder", card2.ID, app.HandNeeds{})
	checkNever(p2)
	var got []string
	for _, x := range p2.Candidates {
		got = append(got, x.DeviceName)
	}
	if err == nil && (len(got) != 2 || !slices.Contains(got, "设备A") || !slices.Contains(got, "设备B")) {
		err = fmt.Errorf("candidates %v", got)
	}
	openC := open("coder", card2.ID, C, "试试 C", app.HandNeeds{})
	if err == nil && (openC == nil || !strings.Contains(openC.Error(), "关着")) {
		err = fmt.Errorf("sandbox.open on C: %v", openC)
	}
	r.step("不绑工作区的卡片：候选是 A 和 B；C（开关关着）和手机不在候选里，硬点 C 被宿主拒绝", err, fmt.Sprintf("候选 %v；开到 C：%v", got, openC))

	// ---- 8. 换一台: stops on B first, then opens on A, and says so.
	err = open("coder", card2.ID, B, "主人常在那台上整理", app.HandNeeds{})
	if err == nil {
		err = waitFor(func() bool { return len(devB.Banners()) == 1 }, 5*time.Second)
	}
	if err == nil {
		_, err = devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card2.ID, Action: "switch"})
	}
	if err == nil {
		c, err = waitState(card2.ID, 60*time.Second, func(c board.Card) bool { return c.Hand != nil && c.Hand.Device == A && c.Hand.State == board.HandOpen })
	}
	var moved bots.Message
	if err == nil {
		// The hand is marked open a moment before the bot says where it went.
		_ = waitFor(func() bool {
			conv, _ := devA.BotConversation(A, "coder")
			for _, m := range conv.Messages {
				if m.Kind == "placement" && strings.Contains(m.Text, "已在『设备 B』上停下，改在『设备 A』上做") {
					moved = m
				}
			}
			return moved.ID != ""
		}, 30*time.Second)
		switch {
		case moved.ID == "":
			err = errors.New("no message about the switch")
		case slices.ContainsFunc(devB.Banners(), func(b app.Banner) bool { return b.CardID == card2.ID }):
			err = errors.New("B still shows the banner")
		case !slices.ContainsFunc(devA.Banners(), func(b app.Banner) bool { return b.CardID == card2.ID }):
			err = errors.New("A shows no banner")
		case len(c.Runs) < 2 || c.Runs[len(c.Runs)-2].Result != "stopped":
			err = fmt.Errorf("runs %+v", c.Runs)
		}
	}
	r.step("换一台：先在 B 上停下（横幅消失、上一段运行记为 stopped），再按 bot 的选法开到 A，对话里说清楚改动留在原设备", err, moved.Text)
	devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card2.ID, Action: "stop"})

	// ---- 7. a secret only on A: only A.
	card3, err := devA.CreateCard(ctx, app.CardInput{Title: "写周报", Assignee: "reporter"})
	if err != nil {
		t.Fatal(err)
	}
	waitCardAssigned(t, devA, card3.ID) // a hand opens only once the scheduler let the card run
	p3, err := candidates("reporter", card3.ID, app.HandNeeds{})
	checkNever(p3)
	whyB := excludedWhy(p3, B)
	if err == nil && (len(p3.Candidates) != 1 || p3.Candidates[0].Device != A || !strings.Contains(whyB, "github-token")) {
		err = fmt.Errorf("candidates %+v, B excluded for %q", p3.Candidates, whyB)
	}
	openB := open("reporter", card3.ID, B, "B 空闲", app.HandNeeds{})
	if err == nil && (openB == nil || !strings.Contains(openB.Error(), "github-token")) {
		err = fmt.Errorf("sandbox.open on B: %v", openB)
	}
	var out json.RawMessage
	if err == nil {
		err = open("reporter", card3.ID, A, "", app.HandNeeds{})
	}
	if err == nil {
		out, err = brain("sandbox.exec", map[string]any{"bot": "reporter", "cardId": card3.ID, "argv": []string{"/bin/sh", "-c", "echo token=$" + sandbox.SecretEnv("github-token")}})
	}
	if err == nil && (!strings.Contains(string(out), "«secret:github-token»") || strings.Contains(string(out), "ghp_e2e")) {
		err = fmt.Errorf("exec output %s", out)
	}
	r.step("密钥只在 A 上：「周报」的卡片候选只有 A，B 因缺密钥被排除、硬开到 B 被拒；在 A 的沙盒里密钥在环境变量里，输出只见 «secret:github-token»", err,
		fmt.Sprintf("B 排除理由「%s」；exec %s", whyB, out))
	devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card3.ID, Action: "stop"})

	r.step("手机和关了开关的 C 在所有候选里都没出现过", neverErr, "")

	// The hand calls B served are in its log, each with bot and card.
	logB, _ := os.ReadFile(filepath.Join(work, "b", "data", "logs", "bot-hands.jsonl"))
	err = nil
	for _, m := range []string{mesh.MethodSandboxOpen, mesh.MethodTaskStart, mesh.MethodTaskCancel} {
		if !strings.Contains(string(logB), `"method":"`+m+`"`) || !strings.Contains(string(logB), `"cardId":"`+card1.ID+`"`) {
			err = errors.Join(err, fmt.Errorf("B's log lacks %s", m))
		}
	}
	r.step("B 记下了每次手的调用（方法、botId、cardId）", err, fmt.Sprintf("%d 行", strings.Count(string(logB), "\n")))

	// Leave nothing running.
	waitFor(func() bool { return len(devA.Banners()) == 0 && len(devB.Banners()) == 0 }, 30*time.Second)
	devA.Close()
	devB.Close()
	devC.Close()
	err = nil
	for _, pid := range []int{pid1, pid2} {
		if pidAlive(pid) {
			err = errors.Join(err, fmt.Errorf("pid %d still alive", pid))
		}
	}
	r.step("结束：三台实例关闭，所有 Codex 进程都已退出", err, fmt.Sprint([]int{pid1, pid2}))
}
