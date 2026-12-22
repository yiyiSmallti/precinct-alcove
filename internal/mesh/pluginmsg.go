package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// MethodPluginMessage carries a plugin sidecar's mesh.send to the plugin of
// the same name on another of the user's devices (mesh capability). The
// called device answers with that plugin's reply.
const MethodPluginMessage = "remote.plugin.message"

// MaxPluginPayload bounds one plugin message's payload.
const MaxPluginPayload = 64 << 10

// PluginMessageRequest is MethodPluginMessage's params.
type PluginMessageRequest struct {
	Plugin  string          `json:"plugin"`
	Payload json.RawMessage `json:"payload"`
}

// PluginMessageReply is MethodPluginMessage's result.
type PluginMessageReply struct {
	Reply json.RawMessage `json:"reply"`
}

// PluginPeer is a device a plugin may message: a full-trust paired desktop.
type PluginPeer struct {
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Online    bool   `json:"online"`
}

// PluginMessageHandler delivers a message from peer to the local plugin
// and returns its reply. Set Manager.PluginMessages before Start.
type PluginMessageHandler func(ctx context.Context, from TrustedPeer, plugin string, payload json.RawMessage) (json.RawMessage, error)

// pluginPeerOK reports whether p may exchange plugin messages: full role,
// a device that is not just a controller (phones, the local window).
func pluginPeerOK(p TrustedPeer) bool {
	return p.Role == RoleFull && !p.ControllerOnly
}

// PluginPeers lists the full-trust devices plugins may message (never
// read-only ones, phones, or the resident host a window attached to).
func (m *Manager) PluginPeers() ([]PluginPeer, error) {
	sts, err := m.PeerStatuses()
	if err != nil {
		return nil, err
	}
	out := []PluginPeer{}
	for _, st := range sts {
		if st.Transport == TransportLocal || !pluginPeerOK(st.Peer) || st.Peer.DeviceID == m.Identity.ID {
			continue
		}
		out = append(out, PluginPeer{DeviceID: st.Peer.DeviceID, Name: st.Peer.DeviceName, PublicKey: st.Peer.PublicKey, Online: st.Connected || st.Inbound})
	}
	return out, nil
}

// SendPluginMessage delivers payload to plugin on deviceID and returns the
// reply. deviceID must be a full-trust paired desktop.
func (m *Manager) SendPluginMessage(ctx context.Context, deviceID, plugin string, payload json.RawMessage) (json.RawMessage, error) {
	if len(payload) > MaxPluginPayload {
		return nil, fmt.Errorf("payload is larger than %d bytes", MaxPluginPayload)
	}
	if len(payload) == 0 || !json.Valid(payload) {
		return nil, errors.New("payload must be JSON")
	}
	p, ok, err := m.Peers.Get(deviceID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("device is not paired")
	}
	if !pluginPeerOK(*p) {
		return nil, errors.New("device is not a full-trust paired desktop")
	}
	rc, err := m.connect(ctx, deviceID, true)
	if err != nil {
		return nil, fmt.Errorf("device is offline: %w", err)
	}
	var res PluginMessageReply
	if err := rc.Call(ctx, MethodPluginMessage, PluginMessageRequest{Plugin: plugin, Payload: payload}, &res); err != nil {
		return nil, err
	}
	if len(res.Reply) == 0 {
		res.Reply = json.RawMessage("null")
	}
	return res.Reply, nil
}

// pluginMessageFor answers MethodPluginMessage from peer.
func (m *Manager) pluginMessageFor(ctx context.Context, peer TrustedPeer, params json.RawMessage) (any, error) {
	if !pluginPeerOK(peer) {
		return nil, &jsonrpc.Error{Code: -32041, Message: "plugin messages need a full-trust paired device"}
	}
	var req PluginMessageRequest
	if err := json.Unmarshal(params, &req); err != nil || req.Plugin == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "plugin message needs plugin and payload"}
	}
	if len(req.Payload) > MaxPluginPayload {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "payload too large"}
	}
	if len(req.Payload) == 0 {
		req.Payload = json.RawMessage("null")
	}
	if m.PluginMessages == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "plugin messages are not available on this device"}
	}
	reply, err := m.PluginMessages(ctx, peer, req.Plugin, req.Payload)
	if err != nil {
		return nil, err
	}
	return PluginMessageReply{Reply: reply}, nil
}
