//go:build !windows

package hostipc

import (
	"context"
	"net"
)

// Dial connects to a Server's Endpoint on this computer.
func Dial(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", endpoint)
}
