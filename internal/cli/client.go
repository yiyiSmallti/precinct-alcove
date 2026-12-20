package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// Protocol is the control service's.
const (
	ProtocolName = "alcove-control"
	Protocol     = ProtocolName + "/1"
	MethodRun    = "cli.run"
	CodeRefused  = -32050 // a jsonrpc.Error whose Data is an Error
)

// Endpoint is how to reach a running Alcove: kept in its data directory,
// readable by this user only.
type Endpoint struct {
	Protocol string `json:"protocol"`
	Endpoint string `json:"endpoint"`
	Token    string `json:"token"`
	PID      int    `json:"pid"`
}

// EndpointFile is where an Alcove using the data directory says how to
// reach it.
func EndpointFile(data string) string { return filepath.Join(data, "control", "endpoint.json") }

// ShimPath is the command Alcove keeps for the agents it starts.
func ShimPath(data string) string { return filepath.Join(data, "control", shimName) }

type quiet struct{}

func (quiet) Request(context.Context, string, json.RawMessage) (any, error) {
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "no requests"}
}
func (quiet) Notify(string, json.RawMessage) {}

// Do has the Alcove that uses the data directory run call.
func Do(ctx context.Context, data string, call Call) (json.RawMessage, error) {
	var ep Endpoint
	if err := fsutil.ReadJSON(EndpointFile(data), &ep); err != nil {
		return nil, dialError(err)
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	nc, err := hostipc.Dial(dctx, ep.Endpoint)
	if err != nil {
		cancel()
		return nil, dialError(err)
	}
	defer nc.Close()
	conn := jsonrpc.New(nc, nc, quiet{})
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	go conn.Serve(sctx)
	err = conn.Call(dctx, "host.hello", hostipc.Hello{Protocol: ep.Protocol, Token: ep.Token, PID: os.Getpid()}, nil)
	cancel()
	if err != nil {
		return nil, dialError(err)
	}
	var out json.RawMessage
	err = conn.Call(ctx, MethodRun, call, &out)
	var refused *jsonrpc.Error
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &refused) && refused.Code == CodeRefused:
		e := &Error{Code: "failed", Message: refused.Message}
		_ = json.Unmarshal(refused.Data, e)
		return nil, e
	case errors.As(err, &refused):
		return nil, &Error{Code: "failed", Message: refused.Message}
	}
	// The connection broke: whether it took effect is not known.
	return nil, &Error{Code: "connection_lost", Message: "和 Alcove 的连接断了：" + err.Error(),
		Next: "先查一下是否已经生效。要重试，原样再发一次并加上 --retry-request " + call.Request + "，不会重复执行。"}
}

func dialError(err error) error {
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EPERM) {
		return &Error{Code: CodeAccessDenied, Message: "沙箱或系统权限挡住了和 Alcove 的连接", Next: "申请放行后重试同一条命令，不用重启 Alcove。"}
	}
	return &Error{Code: CodeUnavailable, Message: "Alcove 没有运行，或者正忙",
		Next: "等几秒再试。一直连不上时运行 alcove status 查看，只有确实没在运行才用 alcove open。"}
}

func send(ctx context.Context, e *Env, cmd *Command, call Call) (json.RawMessage, error) {
	if cmd.waits && call.Flags["wait"] != "false" && e.Keepalive > 0 {
		done := make(chan struct{})
		defer close(done)
		go func() {
			tick := time.NewTicker(e.Keepalive)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-tick.C:
					fmt.Fprintln(e.Stderr, `{"_keepalive":true}`)
				}
			}
		}()
	}
	if !cmd.window {
		return Do(ctx, e.Data, call)
	}
	// With a resident host the window is an Alcove of its own, and it is
	// the one that can show something.
	out, err := Do(ctx, windowData(e.Data), call)
	var refused *Error
	if errors.As(err, &refused) && refused.Code == CodeUnavailable {
		return Do(ctx, e.Data, call)
	}
	return out, err
}

func windowData(data string) string { return filepath.Join(data, "host", "window") }

// runningAlcove tells whether one answers, and what it says of itself.
func statusOf(ctx context.Context, e *Env, data string, call Call) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	call.Command = "status"
	return Do(ctx, data, call)
}

func localStatus(ctx context.Context, e *Env, call Call) (any, error) {
	out, err := statusOf(ctx, e, e.Data, call)
	if err == nil {
		return out, nil
	}
	var refused *Error
	if errors.As(err, &refused) && refused.Code == CodeUnavailable {
		return map[string]any{"app": map[string]any{"running": false, "data": e.Data, "version": e.Version}}, nil
	}
	return nil, err
}

// openWait is how long open waits for Alcove to come up.
const openWait = 30 * time.Second

func localOpen(ctx context.Context, e *Env, call Call) (any, error) {
	target := ""
	if len(call.Args) > 0 {
		target = call.Args[0]
	}
	_, err := statusOf(ctx, e, e.Data, call)
	var refused *Error
	if err != nil && (!errors.As(err, &refused) || refused.Code != CodeUnavailable) {
		return nil, err
	}
	started := err != nil
	if started {
		if err := launchApp(e.Exe); err != nil {
			return nil, &Error{Code: "launch_failed", Message: "启动 Alcove 失败：" + err.Error()}
		}
		for end := time.Now().Add(openWait); ; {
			if _, err = statusOf(ctx, e, e.Data, call); err == nil {
				break
			}
			if time.Now().After(end) {
				return nil, &Error{Code: CodeUnavailable, Message: "Alcove 启动了，但 30 秒内没有准备好", Next: "稍后用 alcove status 再看。"}
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	if started && target == "" && strings.TrimSpace(call.Flags["task"]) == "" {
		return map[string]any{"running": true, "started": true}, nil
	}
	cmd, _ := find([]string{"open"})
	for end := time.Now().Add(openWait); ; {
		out, err := send(ctx, e, cmd, call)
		if !errors.As(err, &refused) || refused.Code != "no_window" || time.Now().After(end) {
			return out, err
		}
		// Alcove runs without its window.
		if !started {
			started = true
			if err := launchApp(e.Exe); err != nil {
				return nil, &Error{Code: "launch_failed", Message: "打开 Alcove 窗口失败：" + err.Error()}
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
