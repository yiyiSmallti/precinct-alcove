package termdaemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

func TestTerminalDaemonAuthentication(t *testing.T) {
	m := &Manager{Data: t.TempDir()}
	done := make(chan error, 1)
	go func() { done <- Serve(m.Data, "old") }()
	var ep endpoint
	for deadline := time.Now().Add(5 * time.Second); ep.Socket == ""; time.Sleep(time.Millisecond * 10) {
		if err := fsutil.ReadJSON(endpointPath(m.Data), &ep); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("no endpoint")
		}
	}
	defer func() {
		if err := m.Stop(); err != nil {
			t.Error(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("daemon did not exit")
		}
	}()
	if runtime.GOOS != "windows" {
		for name, mode := range map[string]os.FileMode{ep.Socket: 0600, filepath.Dir(ep.Socket): 0700, endpointPath(m.Data): 0600} {
			info, err := os.Stat(name)
			if err != nil || info.Mode().Perm() != mode {
				t.Fatalf("permission %s: %v %v", name, info, err)
			}
		}
	}
	for _, tc := range []struct {
		protocol, token string
		want            int
	}{{protocol + "/1", "wrong", hostipc.CodeUnauthorized}, {protocol + "/999", ep.Token, hostipc.CodeProtocolMismatch}} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		nc, err := dial(ctx, ep.Socket)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		rpc := jsonrpc.New(nc, nc, nil)
		go rpc.Serve(ctx)
		err = rpc.Call(ctx, "host.hello", hostipc.Hello{Protocol: tc.protocol, Token: tc.token}, nil)
		var rejection *jsonrpc.Error
		if !errors.As(err, &rejection) || rejection.Code != tc.want {
			t.Error("unexpected handshake", err)
		}
		if err := rpc.Call(ctx, "shutdown", nil, nil); err == nil {
			t.Error("unauthorized shutdown")
		}
		nc.Close()
		cancel()
	}
}
