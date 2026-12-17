package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Admin commands are only available in the authenticated local handshake,
// never as RPC methods callable by paired peers.
func (a *App) hostControl(action, id string) (string, error) {
	switch action {
	case "status":
		peers, err := a.Mesh.Peers.List()
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "运行中 · %s · %s · %s\n", a.Identity.Device, a.Identity.ID, a.Plugins.AlcoveVersion)
		fmt.Fprintf(&b, "直连地址 %s\n", strings.Join(a.Mesh.DirectAddrs(), ", "))
		for _, p := range peers {
			fmt.Fprintf(&b, "%s\t%q\t%s\n", p.DeviceID, p.DeviceName, p.Role)
		}
		return b.String(), nil
	case "pair":
		if !a.Mesh.AllowControl() {
			return "", errors.New("宿主已关闭远程控制")
		}
		if len(a.Mesh.DirectAddrs()) == 0 && a.Mesh.RelayAddr() == "" && !a.Mesh.PunchEnabled() {
			return "", errors.New("宿主未开放配对通道")
		}
		code, _, err := a.Mesh.GeneratePairingCode(10 * time.Minute)
		return code, err
	case "revoke":
		if _, ok, err := a.Mesh.Peers.Get(id); err != nil {
			return "", err
		} else if id == "" || !ok {
			return "", errors.New("找不到该配对设备")
		}
		return "已撤销配对", a.Mesh.RevokePeer(id)
	case "stop", "stop-check", "stop-force":
		n := a.hostActivity()
		if n > 0 && action != "stop-force" {
			return "", fmt.Errorf("有 %d 个任务在运行，等它们结束后再停止", n)
		}
		if action == "stop-check" {
			return "没有任务在运行", nil
		}
		if a.hostHistory == nil || a.hostHistory.stop == nil {
			return "", errors.New("这个宿主不能这样停止")
		}
		// Once the answer is on its way.
		time.AfterFunc(200*time.Millisecond, a.hostHistory.stop)
		return "正在停止", nil
	}
	return "", errors.New("不支持的宿主操作")
}

// hostActivity counts the conversations a stop would interrupt: turns under
// way and open terminal sessions.
func (a *App) hostActivity() int {
	n := 0
	if h := a.hostHistory; h != nil {
		h.mu.Lock()
		for _, v := range h.views {
			if v.session.Running() {
				n++
			}
		}
		h.mu.Unlock()
	}
	if h, ok := a.Terminals.(*HostTerminals); ok {
		h.mu.Lock()
		for _, t := range h.sessions {
			if !t.exited {
				n++
			}
		}
		h.mu.Unlock()
	}
	return n
}

// HostControl asks the host running on data to do one administrative action:
// status, pair, revoke (with the device id), stop-check, stop or stop-force.
func HostControl(ctx context.Context, data, action, id string) (string, error) {
	if action == "" {
		return "", errors.New("缺少宿主操作")
	}
	_, result, _, err := hostHandshake(ctx, data, hostHello{Action: action, Peer: id})
	return result, err
}

// BridgeHost is the remote end of ssh/wsl stdio. Only the remote process
// reads endpoint.json; the token never crosses the transport.
func BridgeHost(ctx context.Context, data string, in io.Reader, out io.Writer) error {
	for {
		c, id, _, err := dialHost(ctx, data)
		if err != nil {
			select {
			case <-ctx.Done():
				return fmt.Errorf("宿主未就绪: %w", err)
			case <-time.After(200 * time.Millisecond):
				continue
			}
		}
		defer c.Close()
		if _, err = fmt.Fprintln(out, "ALCOVE-READY", id); err != nil {
			return err
		}
		done := make(chan error, 2)
		go func() { _, err := io.Copy(c, in); done <- err }()
		go func() { _, err := io.Copy(out, c); done <- err }()
		return <-done
	}
}
