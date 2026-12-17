package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

//go:embed web_client.html
var webPage []byte

// The listener, certificate, pairing code and login are session-only.
// No account, mesh trust entry or persistent browser cookie is created.
type WebClientInfo struct {
	Addresses               []string
	Fingerprint, Code, Role string
	Until                   time.Time
	Connected               bool
}

type webClient struct {
	a        *App
	mu       sync.Mutex
	info     WebClientInfo
	server   *http.Server
	networks map[string]*net.IPNet
	token    string
	failures int
	created  time.Time
}

func webInterfaces() []*net.IPNet {
	out := []*net.IPNet{{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}}
	list, _ := net.Interfaces()
	for _, i := range list {
		if i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || i.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, addr := range addrs {
			if n, ok := addr.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				out = append(out, n)
			}
		}
	}
	return out
}

func webCertificate(nets []*net.IPNet) (tls.Certificate, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, n := range nets {
		t.IPAddresses = append(t.IPAddresses, n.IP)
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, fmt.Sprintf("%X", sha256.Sum256(der)), nil
}

func (a *App) StartWebClient(role string) error {
	if role != mesh.RoleFull && role != mesh.RoleReadOnly {
		return errors.New("设备权限无效")
	}
	// Rotating a code must revoke the previous login without making the user
	// change URL or trust a new certificate on every failed pairing attempt.
	a.desktop.mu.Lock()
	c := a.desktop.web
	if c != nil && a.Mesh != nil && a.Mesh.AllowControl() && time.Since(c.created) < 15*time.Hour {
		c.mu.Lock()
		c.info.Code, c.info.Role, c.info.Until = shortRandHex(8), role, time.Now().Add(10*time.Minute)
		c.token, c.failures = "", 0
		c.mu.Unlock()
		a.desktop.mu.Unlock()
		return nil
	}
	a.desktop.mu.Unlock()
	return a.startWebClient(role, webInterfaces())
}

func (a *App) startWebClient(role string, nets []*net.IPNet) error {
	if role != mesh.RoleReadOnly && role != mesh.RoleFull {
		return errors.New("设备权限无效")
	}
	if a.Mesh == nil || !a.Mesh.AllowControl() {
		return errors.New("请先允许远程控制本机")
	}
	cert, fp, err := webCertificate(nets)
	if err != nil {
		return err
	}
	c := &webClient{a: a, created: time.Now(), networks: map[string]*net.IPNet{}, info: WebClientInfo{Fingerprint: fp, Role: role, Code: shortRandHex(8), Until: time.Now().Add(10 * time.Minute)}}
	c.server = &http.Server{Handler: c, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	var listeners []net.Listener
	for _, n := range nets {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: n.IP})
		if err != nil {
			continue
		}
		addr := l.Addr().String()
		c.info.Addresses = append(c.info.Addresses, "https://"+addr)
		c.networks[addr] = n
		listeners = append(listeners, tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}))
	}
	if len(listeners) == 0 {
		return errors.New("无法监听本机或局域网地址")
	}
	a.desktop.mu.Lock()
	old := a.desktop.web
	a.desktop.web = c
	a.desktop.mu.Unlock()
	if old != nil {
		old.stop()
	}
	for _, l := range listeners {
		go c.server.Serve(l)
	}
	return nil
}

func (a *App) StopWebClient() {
	a.desktop.mu.Lock()
	c := a.desktop.web
	a.desktop.web = nil
	a.desktop.mu.Unlock()
	if c != nil {
		c.stop()
	}
}

func (c *webClient) stop() {
	c.mu.Lock()
	c.info.Code, c.token = "", ""
	c.mu.Unlock()
	c.server.Close()
}

func (a *App) WebClientInfo() (WebClientInfo, bool) {
	a.desktop.mu.Lock()
	c := a.desktop.web
	a.desktop.mu.Unlock()
	if c == nil {
		return WebClientInfo{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	info := c.info
	if time.Now().After(info.Until) {
		info.Code = ""
	} else {
		info.Connected = c.token != ""
	}
	return info, true
}

func (c *webClient) allowed(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok || local.String() != r.Host {
		return false
	}
	n := c.networks[r.Host]
	addr, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(addr)
	return n != nil && n.Contains(ip) && (ip.IsLoopback() || ip.IsPrivate()) && (r.Header.Get("Origin") == "" || r.Header.Get("Origin") == "https://"+r.Host)
}

type webAction struct {
	Action, Code, Workspace, Task, Text, RequestID, Outcome string
	Answers                                                 []alrt.Answer
}

func (c *webClient) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !c.allowed(r) || !c.a.Mesh.AllowControl() {
		http.Error(w, "禁止访问", 403)
		return
	}
	if r.URL.Path == "/" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(webPage)
		return
	}
	if r.URL.Path != "/api" || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
		http.NotFound(w, r)
		return
	}
	var req webAction
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil {
		http.Error(w, "请求无效", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	c.mu.Lock()
	valid := time.Now().Before(c.info.Until)
	if req.Action == "pair" {
		if !valid || c.info.Code == "" || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(req.Code)), []byte(c.info.Code)) != 1 {
			c.failures++
			if c.failures >= 8 {
				c.info.Code = ""
			}
			c.mu.Unlock()
			http.Error(w, "配对码无效或已过期", 401)
			return
		}
		c.info.Code = ""
		c.token = shortRandHex(32)
		token := c.token
		c.info.Until = time.Now().Add(8 * time.Hour)
		c.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"token": token})
		return
	}
	if !valid || c.token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+c.token)) != 1 {
		c.mu.Unlock()
		http.Error(w, "登录已过期，请重新配对", 401)
		return
	}
	role := c.info.Role
	if req.Action == "logout" {
		c.token = ""
		c.mu.Unlock()
		w.Write([]byte("{}"))
		return
	}
	c.mu.Unlock()
	if role != mesh.RoleFull && req.Action != "state" {
		http.Error(w, "当前设备只有只读权限", 403)
		return
	}
	out, err := c.a.webAction(r.Context(), role, req)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	json.NewEncoder(w).Encode(out)
}

// Only explicitly supported actions are reachable, never an arbitrary
// method name or the full mesh snapshot (which includes settings).
func (a *App) webAction(ctx context.Context, role string, r webAction) (any, error) {
	peer := mesh.TrustedPeer{DeviceID: "browser", DeviceName: "网页客户端", Role: role}
	rpc := func(m string, v any) (any, error) {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return a.HandleRemoteRequest(ctx, peer, m, b)
	}
	switch r.Action {
	case "state":
		return a.webState(ctx, peer, r)
	case "approve":
		if r.Outcome != alrt.AllowedOnce && r.Outcome != alrt.Rejected {
			return nil, errors.New("无效的审批结果")
		}
		return rpc(mesh.MethodApprovalAnswer, mesh.ApprovalAnswerRequest{RequestID: r.RequestID, Outcome: r.Outcome})
	case "answer":
		return rpc(mesh.MethodQuestionAnswer, mesh.QuestionAnswerRequest{RequestID: r.RequestID, Answers: r.Answers})
	case "start":
		return rpc(mesh.MethodTerminalStart, mesh.TerminalStartRequest{WorkspaceID: r.Workspace, Program: "shell"})
	case "input", "resume", "send", "cancel":
		if r.Task != "" {
			if t, ok := a.Tasks.Get(r.Workspace, r.Task); !ok || ((r.Action == "input" || r.Action == "resume") && !t.IsTerminal()) {
				return nil, errors.New("任务不存在")
			}
		} else if r.Action != "send" {
			return nil, errors.New("请选择任务")
		}
		switch r.Action {
		case "send":
			return rpc(mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: r.Workspace, SessionID: r.Task, Text: r.Text})
		case "cancel":
			return rpc(mesh.MethodTaskCancel, mesh.TaskCancelRequest{WorkspaceID: r.Workspace, SessionID: r.Task})
		case "resume":
			return rpc(mesh.MethodTerminalResume, mesh.TerminalInputRequest{WorkspaceID: r.Workspace, SessionID: r.Task})
		case "input":
			return rpc(mesh.MethodTerminalInput, mesh.TerminalInputRequest{WorkspaceID: r.Workspace, SessionID: r.Task, Data: []byte(r.Text)})
		}
	}
	return nil, errors.New("不支持此操作")
}

type webItem struct {
	ID, Title         string
	Terminal, Running bool
}

// webEntry is an entry as the page shows it.
type webEntry struct {
	Kind     events.Kind `json:"kind"`
	Text     string      `json:"text,omitempty"`
	ToolName string      `json:"toolName,omitempty"`
	Args     string      `json:"args,omitempty"`
	Result   string      `json:"result,omitempty"`
	Output   string      `json:"output,omitempty"`
}
type webWorkspace struct {
	ID, Name string
	Tasks    []webItem
}

func (a *App) webState(ctx context.Context, p mesh.TrustedPeer, r webAction) (any, error) {
	list, err := a.Workspaces.All()
	if err != nil {
		return nil, err
	}
	var spaces []webWorkspace
	var selected *webItem
	running := a.runningTasks()
	for _, w := range list {
		ws := webWorkspace{ID: w.ID, Name: w.Name}
		tasks, err := a.Tasks.List(w.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			item := webItem{t.ID, t.Title, t.IsTerminal(), running(w.ID, t.ID)}
			ws.Tasks = append(ws.Tasks, item)
			if w.ID == r.Workspace && t.ID == r.Task {
				selected = &item
			}
		}
		spaces = append(spaces, ws)
	}
	out := map[string]any{"workspaces": spaces, "role": p.Role}
	if a.remote != nil {
		// The broker keeps maps: without an order, every poll would move the
		// buttons under the user's pointer.
		approvals, questions := a.remote.pending()
		slices.SortFunc(approvals, func(x, y mesh.PendingApproval) int { return strings.Compare(x.Request.RequestID, y.Request.RequestID) })
		slices.SortFunc(questions, func(x, y mesh.PendingQuestion) int { return strings.Compare(x.Request.RequestID, y.Request.RequestID) })
		out["approvals"], out["questions"] = approvals, questions
	}
	if selected != nil {
		raw, _ := json.Marshal(mesh.TranscriptRequest{WorkspaceID: r.Workspace, TaskID: r.Task, Live: true})
		tr, err := a.HandleRemoteRequest(ctx, p, mesh.MethodTranscriptGet, raw)
		if err != nil {
			return nil, err
		}
		entries := []webEntry{}
		if tr, ok := tr.(mesh.TranscriptResponse); ok {
			for _, e := range tr.Snapshot.AllEntries() {
				entries = append(entries, webEntry{e.Kind, e.Text, e.ToolName, e.Args, e.Result, e.Output})
			}
		}
		out["entries"] = entries
		if selected.Terminal {
			if term, ok := a.Terminals.(interface {
				RemoteTerminalText(string, string) (string, bool)
			}); ok {
				out["screen"], out["alive"] = term.RemoteTerminalText(r.Workspace, r.Task)
			}
		}
	}
	return out, nil
}
