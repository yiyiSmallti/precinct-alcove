package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/ports"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// portsState is the 端口 panel's state: the last scan, the pages read from
// loopback ports, the terminal processes that feed attribution, and the
// notice of a newly listening workspace port.
type portsState struct {
	watcher     *ports.URLWatcher
	started     bool
	scanning    bool
	scanAgain   bool
	scan        ports.Result
	lastScan    time.Time
	lastSuccess time.Time
	unavailable string
	titles      map[string]portProbe
	probing     map[string]bool
	expanded    string
	folded      map[string]bool
	toast       *portToastState
	toastVer    uint64
	terminalPID map[string][]int
	terminalPTY map[string]string
	host        portHostState
	skipped     bool // a scan was due while the window showed another computer
	scanTimer   *time.Timer
	scanFn      func(context.Context, ports.ScanRequest) ports.Result
	killFn      func(ports.KillRequest) error
	probeFn     func(context.Context, string, int, ports.Protocol) (ports.PageProbe, bool)
}

const (
	portScanEvery = 20 * time.Second
	portHostEvery = 2 * time.Second
)

type portProbe struct {
	probe ports.PageProbe
	ok    bool
	at    time.Time
}

type portToastState struct {
	wsID string
	text string
}

// StartPorts begins scanning this computer's listening ports in the
// background every little while and whenever a terminal prints a URL. It is
// safe to call more than once.
func (s *Shell) StartPorts(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.ports.started {
		s.mu.Unlock()
		return
	}
	s.ports.started = true
	s.portEnsureWatcherLocked()
	s.mu.Unlock()
	go func() {
		s.portScanNow()
		// The resident host's terminals are asked more often than the
		// computer is scanned: an address they print asks for a scan.
		ticker := time.NewTicker(portHostEvery)
		defer ticker.Stop()
		for last := time.Now(); ; {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.quitting.Load() {
					return
				}
				s.portSyncHost(ctx)
				s.mu.Lock()
				if back := s.ports.skipped && !s.portsAway(); back || time.Since(last) >= portScanEvery {
					last = time.Now()
					s.portKickScanLocked()
				}
				s.mu.Unlock()
			}
		}
	}()
}

func portTaskKey(wsID, taskID string) string { return wsID + "\x00" + taskID }

func (s *Shell) portEnsureWatcherLocked() {
	if s.ports.watcher != nil {
		return
	}
	w := ports.NewURLWatcher(nil)
	w.OnDidChange(func(ports.URLChangeEvent) {
		go s.portScheduleScan(300 * time.Millisecond)
	})
	s.ports.watcher = w
}

func (s *Shell) portScheduleScan(delay time.Duration) {
	s.mu.Lock()
	if s.quitting.Load() {
		s.mu.Unlock()
		return
	}
	if s.ports.scanTimer != nil {
		s.ports.scanTimer.Stop()
	}
	s.ports.scanTimer = time.AfterFunc(delay, func() { s.portScanNow() })
	s.mu.Unlock()
}

// portScanNow asks for a fresh scan in the background.
func (s *Shell) portScanNow() {
	s.mu.Lock()
	s.portKickScanLocked()
	s.mu.Unlock()
}

func (s *Shell) portKickScanLocked() {
	if s.quitting.Load() {
		return
	}
	if s.portsAway() {
		s.ports.skipped = true
		return
	}
	if s.ports.scanning {
		s.ports.scanAgain = true
		return
	}
	s.ports.scanning = true
	s.portEnsureWatcherLocked()
	go s.portRunScan()
}

func (s *Shell) portRunScan() {
	for {
		s.portSyncHost(context.Background())
		s.mu.Lock()
		if !s.ports.scanning {
			s.mu.Unlock()
			return
		}
		if s.portsAway() { // switched meanwhile
			s.ports.scanning, s.ports.scanAgain, s.ports.skipped = false, false, true
			s.mu.Unlock()
			return
		}
		s.ports.scanAgain, s.ports.skipped = false, false
		req := ports.ScanRequest{Targets: s.portTargetsLocked(), Advertised: s.ports.watcher}
		fn := s.ports.scanFn
		s.mu.Unlock()
		if fn == nil {
			fn = ports.Scan
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		result := fn(ctx, req)
		cancel()
		again := false
		s.now(func() {
			s.portApplyScanLocked(result)
			if s.ports.scanAgain {
				s.ports.scanAgain = false
				again = true
			} else {
				s.ports.scanning = false
			}
		})
		if !again {
			return
		}
	}
}

func (s *Shell) portTargetsLocked() []ports.Target {
	targets := make([]ports.Target, 0, len(s.workspaces)+len(s.index))
	seen := map[string]bool{}
	seenWS := map[string]bool{}
	all := make([]workspace.Workspace, 0, len(s.workspaces)+len(s.views))
	for _, w := range s.workspaces {
		seenWS[w.ID] = true
		all = append(all, w)
	}
	for _, v := range s.views {
		if v != nil && !seenWS[v.ws.ID] {
			seenWS[v.ws.ID] = true
			all = append(all, v.ws)
		}
	}
	for _, w := range all {
		name := s.wsName(w)
		targets = append(targets, ports.Target{
			WorkspaceID: w.ID, WorkspaceName: name, DisplayName: name, Path: w.Dir,
		})
		if v := s.views[w.ID]; v != nil {
			for _, tk := range ordered(v) {
				key := portTaskKey(w.ID, tk.meta.ID)
				seen[key] = true
				title := taskTitle(tk)
				targets = append(targets, ports.Target{
					WorkspaceID: w.ID, WorkspaceName: name, TaskID: tk.meta.ID, TaskName: title,
					DisplayName: title, Path: taskDir(v, tk), TerminalPIDs: s.portTerminalPIDs(key),
				})
			}
		}
		for _, t := range s.index[w.ID] {
			key := portTaskKey(w.ID, t.ID)
			if seen[key] {
				continue
			}
			seen[key] = true
			title := t.Title
			if title == "" {
				title = tx("新任务")
			}
			dir := w.Dir
			if t.Worktree != nil {
				dir = t.Worktree.Dir()
			}
			targets = append(targets, ports.Target{
				WorkspaceID: w.ID, WorkspaceName: name, TaskID: t.ID, TaskName: title,
				DisplayName: title, Path: dir, TerminalPIDs: s.portTerminalPIDs(key),
			})
		}
	}
	return targets
}

func (s *Shell) portApplyScanLocked(res ports.Result) {
	s.portEnsureWatcherLocked()
	now := time.Now()
	s.ports.lastScan = now
	if res.UnavailableReason != "" {
		s.ports.unavailable = res.UnavailableReason
		return
	}
	s.ports.unavailable = ""
	old := map[string]bool{}
	for _, p := range s.ports.scan.Ports {
		old[p.ID] = true
	}
	first := s.ports.lastSuccess.IsZero()
	if res.Ports == nil {
		res.Ports = []ports.Port{}
	}
	s.ports.scan = res
	s.ports.lastSuccess = now
	s.portCleanupTitlesLocked()
	s.portStartProbesLocked(res.Ports)
	if first {
		return
	}
	var fresh []ports.Port
	for i := range res.Ports {
		p := &res.Ports[i]
		if p.Kind != ports.KindWorkspace || old[p.ID] {
			continue
		}
		fresh = append(fresh, *p)
	}
	if len(fresh) > 0 {
		picked := fresh[0]
		for _, p := range fresh {
			if p.Owner != nil && p.Owner.WorkspaceID == s.curWS {
				picked = p
				break
			}
		}
		s.portShowToastLocked(picked, len(fresh))
	}
}

func (s *Shell) portShowToastLocked(p ports.Port, count int) {
	text := fmt.Sprintf(tx("发现新端口 :%d"), p.Port)
	if count > 1 {
		text = fmt.Sprintf(tx("发现 %d 个新端口，包括 :%d"), count, p.Port)
	}
	wsID := ""
	if p.Owner != nil {
		wsID = p.Owner.WorkspaceID
		if p.Owner.DisplayName != "" {
			text += " · " + p.Owner.DisplayName
		}
	}
	s.ports.toast = &portToastState{wsID: wsID, text: text}
	s.ports.toastVer++
	version := s.ports.toastVer
	time.AfterFunc(7*time.Second, func() {
		s.now(func() {
			if s.ports.toastVer == version {
				s.ports.toast = nil
			}
		})
	})
}

func portProbeKey(p ports.Port) string {
	return p.ConnectHost + "|" + strconv.Itoa(p.Port) + "|" + strconv.Itoa(p.PID) + "|" + string(p.Protocol)
}

func portProbeable(p ports.Port) bool {
	if p.Port <= 0 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(p.ConnectHost)) {
	case "localhost", "127.0.0.1", "::1", "[::1]":
		return true
	}
	return false
}

func (s *Shell) portKeyLiveLocked(key string) bool {
	for _, p := range s.ports.scan.Ports {
		if portProbeKey(p) == key {
			return true
		}
	}
	return false
}

func (s *Shell) portCleanupTitlesLocked() {
	live := map[string]bool{}
	for _, p := range s.ports.scan.Ports {
		live[portProbeKey(p)] = true
	}
	for key := range s.ports.titles {
		if !live[key] {
			delete(s.ports.titles, key)
		}
	}
	for key := range s.ports.probing {
		if !live[key] {
			delete(s.ports.probing, key)
		}
	}
}

func (s *Shell) portStartProbesLocked(list []ports.Port) {
	if s.ports.titles == nil {
		s.ports.titles = map[string]portProbe{}
	}
	if s.ports.probing == nil {
		s.ports.probing = map[string]bool{}
	}
	for _, p := range list {
		if !portProbeable(p) {
			continue
		}
		key := portProbeKey(p)
		if s.ports.probing[key] {
			continue
		}
		if st, ok := s.ports.titles[key]; ok && time.Since(st.at) < time.Minute {
			continue
		}
		s.ports.probing[key] = true
		host, port, protocol := p.ConnectHost, p.Port, p.Protocol
		fn := s.ports.probeFn
		if fn == nil {
			fn = ports.ProbePage
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			probe, ok := fn(ctx, host, port, protocol)
			cancel()
			s.now(func() {
				delete(s.ports.probing, key)
				if !s.portKeyLiveLocked(key) {
					return
				}
				if s.ports.titles == nil {
					s.ports.titles = map[string]portProbe{}
				}
				s.ports.titles[key] = portProbe{probe: probe, ok: ok, at: time.Now()}
			})
		}()
	}
}

func (s *Shell) portTitle(p ports.Port) string {
	if st, ok := s.ports.titles[portProbeKey(p)]; ok && st.ok {
		return st.probe.Title
	}
	return ""
}

// portBindTerminal ties a terminal to its workspace and starts reading its
// output for URLs. Call with s.mu held.
func (s *Shell) portBindTerminal(wsID, taskID, ptyID string) {
	if wsID == "" || ptyID == "" {
		return
	}
	s.portEnsureWatcherLocked()
	s.ports.watcher.BindPTY(ptyID, wsID)
	key := portTaskKey(wsID, taskID)
	if s.ports.terminalPTY == nil {
		s.ports.terminalPTY = map[string]string{}
	}
	s.ports.terminalPTY[key] = ptyID
	delete(s.ports.terminalPID, key)
}

// portProgram is a terminal's program whose process can be told: one on a
// progstatus.Conn, or the terminal daemon's behind its Link.
type portProgram interface {
	Started() <-chan struct{}
	Pid() int
}

// portTrackProgram records the process of a terminal's program as it starts.
func (s *Shell) portTrackProgram(conn portProgram, wsID, taskID, ptyID string) {
	<-conn.Started()
	s.portNoteTerminalPID(wsID, taskID, ptyID, conn.Pid())
}

// portNoteTerminalPID records the process a terminal runs so listeners it
// started can be traced back to the task.
func (s *Shell) portNoteTerminalPID(wsID, taskID, ptyID string, pid int) {
	if pid <= 0 || wsID == "" || taskID == "" {
		return
	}
	key := portTaskKey(wsID, taskID)
	s.now(func() {
		if s.ports.terminalPTY[key] != ptyID {
			return
		}
		if s.ports.terminalPID == nil {
			s.ports.terminalPID = map[string][]int{}
		}
		for _, existing := range s.ports.terminalPID[key] {
			if existing == pid {
				return
			}
		}
		s.ports.terminalPID[key] = append(s.ports.terminalPID[key], pid)
	})
}

// portReleaseTerminal forgets a terminal's URLs and process. Call with s.mu
// held.
func (s *Shell) portReleaseTerminal(wsID, taskID, ptyID string) {
	if ptyID != "" && s.ports.watcher != nil {
		s.ports.watcher.UnbindPTY(ptyID)
	}
	key := portTaskKey(wsID, taskID)
	if s.ports.terminalPTY[key] == ptyID {
		delete(s.ports.terminalPTY, key)
		delete(s.ports.terminalPID, key)
	}
}

// portTerminalOutput is what takes a terminal's output for the URL watcher.
// It runs on the terminal's reading goroutine and leaves s.mu alone, so a
// busy window does not hold up the program. What comes before
// portBindTerminal is kept until then. Call with s.mu held.
func (s *Shell) portTerminalOutput(ptyID string) func([]byte) {
	s.portEnsureWatcherLocked()
	w := s.ports.watcher
	return func(chunk []byte) { w.Ingest(ptyID, string(chunk)) }
}

func (s *Shell) portsPanel(c *ui.Context, pal *palette, v *wsView) {
	if s.portsAway() {
		paneBody(c, "side-ports", 8, func() {
			ui.Text(c, tx("端口面板只显示这台电脑上的端口，切回本机后可以查看。")).FontSize(12).TextColor(pal.subtle)
		})
		return
	}
	if (s.ports.lastScan.IsZero() || s.ports.skipped) && !s.ports.scanning && (s.ports.started || s.ports.scanFn != nil) {
		s.portKickScanLocked()
	}
	paneBody(c, "side-ports", 8, func() {
		s.portsPanelBody(c, pal, v)
	})
}

func (s *Shell) portsPanelBody(c *ui.Context, pal *palette, v *wsView) {
	list := s.ports.scan.Ports
	ui.Row(c).Key("ports-head").Gap(8).AlignItems(ui.Center).Children(func() {
		label := tx("本机监听端口")
		if len(list) > 0 {
			label = fmt.Sprintf(tx("本机监听端口 · %d"), len(list))
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(pal.subtle).Grow(1).MinWidth(0)
		if s.ports.scanning {
			ui.Text(c, tx("正在扫描")).FontSize(11).TextColor(pal.subtle).Shrink(0)
		}
		if smallIconButton(c, pal, icReload, tx("刷新端口")).Clicked() {
			s.portKickScanLocked()
		}
	})
	if s.ports.unavailable != "" {
		ui.Text(c, tx("端口扫描暂时不可用：")+tx(s.ports.unavailable)).FontSize(12).TextColor(pal.subtle)
	}
	if len(list) == 0 {
		switch {
		case s.ports.scanning:
			ui.Text(c, tx("正在扫描…")).FontSize(12).TextColor(pal.subtle)
		case s.ports.unavailable == "":
			ui.Text(c, tx("还没有监听的端口")).FontSize(12).TextColor(pal.subtle)
		}
		return
	}
	var active, other, external []ports.Port
	currentID := v.ws.ID
	for _, p := range list {
		switch {
		case p.Kind == ports.KindWorkspace && p.Owner != nil && p.Owner.WorkspaceID == currentID:
			active = append(active, p)
		case p.Kind == ports.KindWorkspace:
			other = append(other, p)
		default:
			external = append(external, p)
		}
	}
	s.portSection(c, pal, v, "active", tx("当前工作区"), active, true)
	if len(other) > 0 {
		s.portSection(c, pal, v, "other", tx("其他工作区"), other, false)
	}
	if len(external) > 0 {
		s.portSection(c, pal, v, "external", tx("外部与容器"), external, false)
	}
}

func (s *Shell) portSection(c *ui.Context, pal *palette, v *wsView, group, title string, list []ports.Port, active bool) {
	open := !s.ports.folded[group]
	t := c.Theme()
	head := ui.Row(c).Key("ports-section:"+group).Height(30).Gap(8).AlignItems(ui.Center).Padding(4, 2, 0).
		Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf(tx("%s 分组"), title)).Radius(radM).Transition(fade)
	if head.Hovered() {
		head.Background(pal.hover)
	}
	head.Children(func() {
		rot := float32(0)
		if open {
			rot = 180
		}
		ui.Icon(c, icChevron).Size(13, 13).TextColor(t.TextMuted).Rotate(rot)
		ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(inkOr(t, !open))
		countTag(c, pal.subtle, len(list))
	})
	if head.Clicked() {
		if s.ports.folded == nil {
			s.ports.folded = map[string]bool{}
		}
		s.ports.folded[group] = open
	}
	if !open {
		return
	}
	if len(list) == 0 {
		if active && !s.ports.scanning && s.ports.unavailable == "" {
			ui.Text(c, tx("当前工作区还没有监听的端口")).FontSize(11.5).TextColor(pal.subtle).Padding(0, 8)
		}
		return
	}
	ui.Column(c).Key("ports-list:" + group).Gap(4).Children(func() {
		for _, p := range list {
			s.portRow(c, pal, v, p)
		}
	})
}

func (s *Shell) portRow(c *ui.Context, pal *palette, v *wsView, p ports.Port) {
	ui.Column(c).Key("port-row:"+p.ID).Padding(0, 0, 8).Children(func() {
		s.portHead(c, pal, v, p)
		s.portActions(c, pal, v, p)
		if s.ports.expanded == p.ID {
			s.portDetails(c, pal, p)
		}
	})
}

// portHead says which port it is and whose. A click on it opens the page in
// the window's browser, the first of the actions under it.
func (s *Shell) portHead(c *ui.Context, pal *palette, v *wsView, p ports.Port) {
	head := ui.Column(c).Key("port-head").Gap(4).Padding(8, 8, 4).Radius(radL).Transition(fade)
	if v != nil {
		head.Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf(tx("打开端口 %d"), p.Port))
		if head.Hovered() {
			head.Background(pal.hover)
		}
		if head.Clicked() {
			s.openPortInApp(v, p)
		}
	}
	head.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, ":"+strconv.Itoa(p.Port)).FontSize(13).FontWeight(600).FontFeatures("tnum").Shrink(0)
			addr := ports.AddressForPort(p)
			ui.Text(c, addr).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(addr)
		})
		if title := s.portTitle(p); title != "" {
			ui.Text(c, title).FontSize(12).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(title)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, portOwnerLabel(p)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if proc := portProcessLabel(p); proc != "" {
				ui.Text(c, proc).FontSize(11).TextColor(pal.subtle).SingleLine().Shrink(0)
			}
		})
	})
}

// portActions are what can be done with a port.
func (s *Shell) portActions(c *ui.Context, pal *palette, v *wsView, p ports.Port) {
	ui.Row(c).Padding(0, 8).Gap(2).AlignItems(ui.Center).Wrap().Children(func() {
		if smallIconButton(c, pal, icGlobe, tx("在内置浏览器打开")).Clicked() {
			s.openPortInApp(v, p)
		}
		if smallIconButton(c, pal, icOpen, tx("在系统浏览器打开")).Clicked() {
			openURL(ports.BrowserURL(p))
		}
		if smallIconButton(c, pal, icCopy, tx("复制地址")).Clicked() {
			s.copyText(ports.AddressForPort(p))
		}
		if s.ports.expanded == p.ID {
			if smallButton(c, btnGhost, tx("收起详情")).Clicked() {
				s.ports.expanded = ""
			}
		} else if smallButton(c, btnGhost, tx("详情")).Clicked() {
			s.ports.expanded = p.ID
		}
		if p.Kind != ports.KindWorkspace || p.PID <= 0 {
			return
		}
		// Ending it stands at the right, on a line of its own when the panel
		// is too narrow for both.
		rowEnd(c, "port-end").Gap(2).Children(func() {
			key := "port:" + p.ID
			if s.danger.waiting(key) {
				if smallButton(c, btnGhost, tx("取消")).Clicked() {
					s.danger.close()
				}
				if smallButton(c, btnDanger, tx("确认结束")).Clicked() && s.danger.press(key) {
					go s.portKill(p)
				}
			} else if smallButton(c, btnGhost, tx("结束进程")).Clicked() {
				s.danger.press(key)
			}
		})
	})
}

func (s *Shell) portDetails(c *ui.Context, pal *palette, p ports.Port) {
	ui.Column(c).Key("port-details:"+p.ID).Gap(4).Padding(8, 12, 0).Children(func() {
		if p.Owner != nil {
			portDetailRow(c, pal, "归属", portOwnerDetail(p))
			portDetailRow(c, pal, "依据", portConfidenceLabel(p.Owner.Confidence))
		}
		portDetailRow(c, pal, "类型", portKindLabel(p.Kind))
		portDetailRow(c, pal, "绑定", p.BindHost+":"+strconv.Itoa(p.Port))
		portDetailRow(c, pal, "连接", ports.AddressForPort(p))
		portDetailRow(c, pal, "协议", portProtocolLabel(p.Protocol))
		portDetailRow(c, pal, "进程", portProcessDetail(p))
		if p.CommandLine != "" {
			portDetailRow(c, pal, "命令", p.CommandLine)
		}
		if p.Owner != nil && p.Owner.Path != "" {
			portDetailRow(c, pal, "目录", p.Owner.Path)
		}
		if p.AdvertisedURL != "" {
			portDetailRow(c, pal, "地址", p.AdvertisedURL)
		}
	})
}

func portDetailRow(c *ui.Context, pal *palette, label, value string) {
	if value == "" {
		value = tx("未知")
	}
	ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, tx(label)).FontSize(11.5).TextColor(pal.subtle).Width(44).Shrink(0)
		ui.Text(c, value).FontSize(11.5).TextColor(pal.subtle).Grow(1).MinWidth(0).Selectable()
	})
}

func portOwnerDetail(p ports.Port) string {
	if p.Owner == nil {
		return ""
	}
	name := p.Owner.DisplayName
	if name == "" {
		name = p.Owner.WorkspaceName
	}
	if p.Owner.WorkspaceName != "" && p.Owner.WorkspaceName != name {
		if name == "" {
			name = p.Owner.WorkspaceName
		} else {
			name += " · " + p.Owner.WorkspaceName
		}
	}
	return name
}

func portOwnerLabel(p ports.Port) string {
	switch p.Kind {
	case ports.KindContainer:
		return tx("容器或转发服务")
	case ports.KindWorkspace:
		if name := portOwnerDetail(p); name != "" {
			return name
		}
		return tx("工作区")
	default:
		return tx("外部进程")
	}
}

func portProcessLabel(p ports.Port) string {
	switch {
	case p.ProcessName != "" && p.PID > 0:
		return fmt.Sprintf("%s · PID %d", p.ProcessName, p.PID)
	case p.ProcessName != "":
		return p.ProcessName
	case p.PID > 0:
		return fmt.Sprintf("PID %d", p.PID)
	}
	return ""
}

func portProcessDetail(p ports.Port) string {
	name := p.ProcessName
	pid := ""
	if p.PID > 0 {
		pid = fmt.Sprintf("PID %d", p.PID)
	}
	switch {
	case name != "" && pid != "":
		return name + " · " + pid
	case name != "":
		return name
	case pid != "":
		return pid
	}
	return ""
}

func portProtocolLabel(protocol ports.Protocol) string {
	switch protocol {
	case ports.ProtocolHTTP:
		return "HTTP"
	case ports.ProtocolHTTPS:
		return "HTTPS"
	}
	return tx("未知")
}

func portKindLabel(kind ports.Kind) string {
	switch kind {
	case ports.KindWorkspace:
		return tx("工作区")
	case ports.KindContainer:
		return tx("容器或转发")
	}
	return tx("外部")
}

func portConfidenceLabel(confidence ports.Confidence) string {
	switch confidence {
	case ports.ConfidenceCwd:
		return tx("工作目录")
	case ports.ConfidenceCommand:
		return tx("命令行")
	case ports.ConfidenceProcess:
		return tx("终端进程")
	}
	return tx("未知")
}

func (s *Shell) openPortInApp(v *wsView, p ports.Port) {
	if v == nil {
		return
	}
	wsID := v.ws.ID
	addr := ports.BrowserURL(p)
	go func() {
		if err := s.showPage(wsID, addr, true); err != nil {
			s.now(func() { s.notice = tx("打不开内置浏览器：") + describe(err) })
		}
	}()
}

func (s *Shell) portKill(p ports.Port) {
	s.mu.Lock()
	if s.portsAway() {
		s.mu.Unlock()
		s.now(func() { s.notice = tx("窗口正显示另一台电脑，没有结束本机的进程。") })
		return
	}
	targets := s.portTargetsLocked()
	watcher, host := s.ports.watcher, s.ports.host.hostP
	fn := s.ports.killFn
	s.mu.Unlock()
	if fn == nil {
		fn = ports.Kill
	}
	err := fn(ports.KillRequest{PID: p.PID, Port: p.Port, HostPID: host, Targets: targets, Advertised: watcher})
	if err != nil {
		s.now(func() { s.notice = tx(err.Error()) })
		return
	}
	s.portScanNow()
}

func (s *Shell) openPortsForWorkspace(wsID string) {
	s.ports.toast = nil
	if wsID == "" {
		return
	}
	v := s.view(wsID)
	if v == nil {
		return
	}
	s.focus(wsID)
	st := s.sideOf(v)
	if st == nil {
		return
	}
	t, ok := s.kindTab(v, v.tasks[v.current], tabPorts)
	if !ok {
		return
	}
	was := s.browsing(v)
	st.tab(t)
	s.sideChanged(v, was)
}

// portToast is the notice of a newly listening workspace port, over the page
// under the title bar.
func (s *Shell) portToast(c *ui.Context, pal *palette) {
	tp := s.ports.toast
	if tp == nil || s.portsAway() {
		return
	}
	top := float32(gutter + 72)
	if s.pendingUndo != nil {
		top += 52
	}
	if s.taskAlert.Message != "" {
		top += 52
	}
	t := c.Theme()
	floatSurface(c, pal, ui.Row(c).Key("port-toast").Absolute().Right(gutter+16).Top(top).Width(360).Gap(8).Padding(8, 8, 8, 12).AlignItems(ui.Center)).
		Border(1, pal.hairline).
		Transition(ui.ElementTransition{Enter: &ui.Motion{Opacity: 0, Y: -8}}).Children(func() {
		ui.Icon(c, icPlug).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, tp.text).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(tp.text)
		if smallButton(c, btnGhost, tx("查看端口")).Clicked() {
			s.openPortsForWorkspace(tp.wsID)
		}
		if smallIconButton(c, pal, icClose, tx("关闭端口提醒")).Clicked() {
			s.ports.toast = nil
		}
	})
}
