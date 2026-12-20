//go:build windows

package hostipc

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
)

// Dial connects to a Server's Endpoint on this computer.
func Dial(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, endpoint)
}
