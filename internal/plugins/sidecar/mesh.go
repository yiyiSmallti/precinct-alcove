package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// MeshCap is the capability for talking to the same plugin on the user's
// other full-trust paired devices (mesh.peers, mesh.send, mesh.message).
const MeshCap = "mesh"

// MaxMeshPayload bounds one mesh.send payload.
const MaxMeshPayload = 64 << 10

// MeshPeer is a device a plugin holding mesh may message.
type MeshPeer struct {
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Online    bool   `json:"online"`
}

// MeshFrom is the sender of a mesh.message.
type MeshFrom struct {
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

// MeshService is the host side of the mesh capability.
type MeshService interface {
	// Peers lists full-trust paired devices only.
	Peers(ctx context.Context) ([]MeshPeer, error)
	// Send delivers payload to plugin on deviceID and returns its reply.
	Send(ctx context.Context, plugin, deviceID string, payload json.RawMessage) (json.RawMessage, error)
}

func meshRequest(ctx context.Context, svc MeshService, plugin, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "mesh.peers":
		ps, err := svc.Peers(ctx)
		if err != nil {
			return nil, err
		}
		if ps == nil {
			ps = []MeshPeer{}
		}
		return map[string]any{"peers": ps}, nil
	case "mesh.send":
		var q struct {
			DeviceID string          `json:"device_id"`
			Payload  json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.DeviceID == "" || len(q.Payload) == 0 {
			return nil, invalid(errors.New("mesh.send needs device_id and payload"))
		}
		if len(q.Payload) > MaxMeshPayload {
			return nil, invalid(fmt.Errorf("mesh.send payload is larger than %d bytes", MaxMeshPayload))
		}
		reply, err := svc.Send(ctx, plugin, q.DeviceID, q.Payload)
		if err != nil {
			return nil, err
		}
		if len(reply) == 0 {
			reply = json.RawMessage("null")
		}
		return map[string]json.RawMessage{"reply": reply}, nil
	}
	return nil, unavailable(method)
}

// MeshMessage hands a message from another device to plugin's sidecar
// (request mesh.message) and returns its result. The plugin must be running
// and hold the mesh capability.
func (m *Manager) MeshMessage(ctx context.Context, plugin string, from MeshFrom, payload json.RawMessage) (json.RawMessage, error) {
	p := m.get(plugin)
	if p == nil {
		return nil, fmt.Errorf("plugin %s is not installed", plugin)
	}
	if !p.has(MeshCap) {
		return nil, fmt.Errorf("%w: %s did not declare %s", ErrNotPermitted, plugin, MeshCap)
	}
	c := p.conn()
	if c == nil {
		return nil, ErrNotRunning
	}
	var out json.RawMessage
	if err := c.Call(ctx, "mesh.message", map[string]any{"from": from, "payload": payload}, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		out = json.RawMessage("null")
	}
	return out, nil
}
