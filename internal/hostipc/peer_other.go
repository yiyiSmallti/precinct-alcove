//go:build !darwin && !windows

package hostipc

import "net"

func peerParentPID(net.Conn) int { return 0 }
