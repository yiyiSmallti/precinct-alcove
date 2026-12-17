package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The resident host's endpoint for this computer's windows (ADR 0017 第 2
// 期): a socket in the data directory only this user can open, and a token
// in endpoint.json (0600) made anew at each start. A window says
// {"protocol":"alcove-host/1","token":…} on one line, gets the host's device
// back, and then controls it with alcove-remote/1, as a paired device does.

// HostProtocol is the endpoint's handshake protocol.
const HostProtocol = "alcove-host/1"

// hostEndpoint is endpoint.json.
type hostEndpoint struct {
	Protocol string `json:"protocol"`
	Socket   string `json:"socket"`
	Token    string `json:"token"`
}

type hostHello struct {
	Action   string `json:"action,omitempty"`
	Peer     string `json:"peer,omitempty"`
	Protocol string `json:"protocol"`
	Token    string `json:"token"`
	// Stop asks the host to end (StopHost) instead of serving a window.
	Stop bool `json:"stop,omitempty"`
}

type hostWelcome struct {
	Result     string `json:"result,omitempty"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	DeviceID   string `json:"deviceId,omitempty"`
	DeviceName string `json:"deviceName,omitempty"`
}

func endpointFile(data string) string { return filepath.Join(data, "host", "endpoint.json") }

// ServeWindows listens for this computer's windows until ctx ends.
func (a *App) ServeWindows(ctx context.Context) error {
	if a.Mesh == nil {
		return errors.New("no multi-device channel to serve windows with")
	}
	// The socket lives in a short private folder: a long data directory would
	// pass the socket path limit (104 bytes on macOS); endpoint.json says
	// where it is.
	dir, err := os.MkdirTemp("", "alcove-host-")
	if err != nil {
		return err
	}
	sock := filepath.Join(dir, "ctl.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	os.Chmod(sock, 0o600)
	if err := os.MkdirAll(a.Layout.HostState(), 0o700); err != nil {
		ln.Close()
		os.RemoveAll(dir)
		return err
	}
	b := make([]byte, 32)
	rand.Read(b)
	token := hex.EncodeToString(b)
	if err := fsutil.WriteJSON(endpointFile(a.Layout.Root), hostEndpoint{Protocol: HostProtocol, Socket: sock, Token: token}, 0o600); err != nil {
		ln.Close()
		os.RemoveAll(dir)
		return err
	}
	go func() { <-ctx.Done(); ln.Close(); os.RemoveAll(dir); os.Remove(endpointFile(a.Layout.Root)) }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go a.serveWindow(ctx, c, token)
		}
	}()
	return nil
}

func (a *App) serveWindow(ctx context.Context, c net.Conn, token string) {
	br := bufio.NewReader(c)
	line, err := br.ReadBytes('\n')
	var hello hostHello
	if err != nil || json.Unmarshal(line, &hello) != nil || hello.Protocol != HostProtocol ||
		subtle.ConstantTimeCompare([]byte(hello.Token), []byte(token)) != 1 {
		json.NewEncoder(c).Encode(hostWelcome{Error: "bad hello"})
		c.Close()
		return
	}
	if hello.Stop {
		json.NewEncoder(c).Encode(hostWelcome{OK: a.StopResident != nil})
		c.Close()
		if a.StopResident != nil {
			log.Printf("asked to stop")
			a.StopResident()
		}
		return
	}
	if hello.Action != "" {
		defer c.Close()
		result, err := a.hostControl(hello.Action, hello.Peer)
		if err != nil {
			json.NewEncoder(c).Encode(hostWelcome{Error: err.Error()})
		} else {
			json.NewEncoder(c).Encode(hostWelcome{OK: true, Result: result})
		}
		return
	}
	json.NewEncoder(c).Encode(hostWelcome{OK: true, DeviceID: a.Identity.ID, DeviceName: a.Identity.Device})
	log.Printf("a window of this computer connected")
	peer := mesh.TrustedPeer{DeviceID: "window-" + shortRandHex(4), DeviceName: "本机窗口", Role: mesh.RoleFull, ControllerOnly: true}
	a.Mesh.ServeLocal(ctx, struct {
		io.Reader
		io.Writer
		io.Closer
	}{br, c, c}, peer)
}

// DialHost connects to the resident host using data, as a window does; nil
// error means a host runs and took the hello. handler gets its pushes.
func DialHost(ctx context.Context, data string, handler jsonrpc.Handler) (*mesh.RemoteClient, error) {
	conn, id, name, err := dialHost(ctx, data)
	if err != nil {
		return nil, err
	}
	return mesh.NewLocalClient(conn, id, name, handler), nil
}

// AttachHost connects this window's Alcove to the resident host using data
// and makes it the mesh's connection to that device, which the window then
// switches to; it returns the host's device id.
func (a *App) AttachHost(ctx context.Context, data string) (string, error) {
	if a.Mesh == nil {
		return "", errors.New("no multi-device channel")
	}
	conn, id, name, err := dialHost(ctx, data)
	if err != nil {
		return "", err
	}
	a.Mesh.AdoptLocal(conn, id, name)
	return id, nil
}

func dialHost(ctx context.Context, data string) (io.ReadWriteCloser, string, string, error) {
	return hostHandshake(ctx, data, hostHello{})
}

func hostHandshake(ctx context.Context, data string, hello hostHello) (io.ReadWriteCloser, string, string, error) {
	var ep hostEndpoint
	if err := fsutil.ReadJSON(endpointFile(data), &ep); err != nil || ep.Socket == "" {
		if hello.Action != "" {
			return nil, "", "", errors.New("宿主没有运行")
		}
		return nil, "", "", errors.New("no resident host runs on this data directory")
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", ep.Socket)
	if err != nil {
		return nil, "", "", err
	}
	// The handshake is bounded by ctx too: a host that stalls is no host.
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) })
	defer func() { stop(); c.SetDeadline(time.Time{}) }()
	hello.Protocol, hello.Token = HostProtocol, ep.Token
	if err := json.NewEncoder(c).Encode(hello); err != nil {
		c.Close()
		return nil, "", "", err
	}
	br := bufio.NewReader(c)
	line, err := br.ReadBytes('\n')
	var w hostWelcome
	if err != nil || json.Unmarshal(line, &w) != nil || !w.OK {
		c.Close()
		if hello.Action != "" && w.Error != "" {
			return nil, "", "", errors.New(w.Error)
		}
		return nil, "", "", errors.New("the resident host refused the window: " + w.Error)
	}
	if hello.Action != "" {
		c.Close()
		if w.Result == "" {
			return nil, "", "", errors.New("请先更新正在运行的宿主")
		}
		return nil, w.Result, "", nil
	}
	return struct {
		io.Reader
		io.Writer
		io.Closer
	}{br, c, c}, w.DeviceID, w.DeviceName, nil
}
