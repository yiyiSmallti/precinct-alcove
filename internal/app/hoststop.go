package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// A resident host ends when a process of this user says so over its
// endpoint: the hello with stop in it (hostHello.Stop), instead of a window's.

// hostAnswers reports whether a resident host runs on data.
func hostAnswers(ctx context.Context, data string) bool {
	if _, err := os.Stat(endpointFile(data)); err != nil {
		return false
	}
	var ep hostEndpoint
	if fsutil.ReadJSON(endpointFile(data), &ep) != nil || ep.Socket == "" {
		return false
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "unix", ep.Socket)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// errHostStays is a host that took the request but did not end.
var errHostStays = errors.New("常驻的 Alcove 没有停下来。在启动它的地方按 Ctrl+C，或停掉它的服务")

// StopHost asks the resident host using data to end and waits until it has.
func StopHost(ctx context.Context, data string) error {
	var ep hostEndpoint
	if err := fsutil.ReadJSON(endpointFile(data), &ep); err != nil {
		return err
	}
	if ep.Socket == "" {
		return nil // ended meanwhile
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", ep.Socket)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) })
	defer stop()
	if err := json.NewEncoder(c).Encode(hostHello{Protocol: HostProtocol, Token: ep.Token, Stop: true}); err != nil {
		return err
	}
	var w hostWelcome
	if err := json.NewDecoder(c).Decode(&w); err != nil || !w.OK {
		return errHostStays
	}
	for {
		select {
		case <-ctx.Done():
			return errHostStays
		case <-time.After(100 * time.Millisecond):
		}
		if !hostAnswers(ctx, data) {
			return nil
		}
	}
}
