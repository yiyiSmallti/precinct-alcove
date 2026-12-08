//go:build windows

package termsess

import (
	"net"

	"github.com/Microsoft/go-winio"
)

func listen(addr string) (net.Listener, error) {
	// Only the user's own processes may connect (the owner's SID).
	return winio.ListenPipe(addr, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;OW)"})
}
