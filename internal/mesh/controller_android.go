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

// DialControllerPunched opens the phone's transport over a punched path only,
// never the relay: a session already on the relay looks for a better way.
func DialControllerPunched(ctx context.Context, signal string, pub ed25519.PublicKey) (net.Conn, string, error) {
	var m Manager
	c, err := m.punchDial(ctx, signal, pub, func() {})
	return c, TransportPunched, err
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
