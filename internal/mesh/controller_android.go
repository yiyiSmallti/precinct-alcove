package mesh

import (
	"context"
	"crypto/ed25519"
	"net"
)

// DialControllerOutside opens the phone's transport, without running a
// listener. The caller still authenticates both peers over alcove-e2ee/1.
func DialControllerOutside(ctx context.Context, signal string, pub ed25519.PublicKey) (net.Conn, string, error) {
	var m Manager
	result := m.outsideDial(ctx, signal, pub)
	return result.conn, result.transport, result.err
}

// ControllerGroup uses the same verified device cards as the desktop.
func (m *Manager) ControllerGroup(ctx context.Context, signal string, secret []byte) ([]GroupDevice, error) {
	m.punch.url = signal
	found, err := m.listGroup(ctx, deriveGroupKeys(secret))
	if err != nil {
		return nil, err
	}
	out := make([]GroupDevice, 0, len(found))
	for _, d := range found {
		out = append(out, d.GroupDevice)
	}
	return out, nil
}
