package app

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// pluginMesh serves the mesh capability: a plugin talks to itself on the
// user's other full-trust paired devices.
type pluginMesh struct{ a *App }

func (s pluginMesh) Peers(context.Context) ([]sidecar.MeshPeer, error) {
	if s.a.Mesh == nil {
		return []sidecar.MeshPeer{}, nil
	}
	ps, err := s.a.Mesh.PluginPeers()
	if err != nil {
		return nil, err
	}
	out := make([]sidecar.MeshPeer, len(ps))
	for i, p := range ps {
		out[i] = sidecar.MeshPeer(p)
	}
	return out, nil
}

func (s pluginMesh) Send(ctx context.Context, plugin, deviceID string, payload json.RawMessage) (json.RawMessage, error) {
	if s.a.Mesh == nil {
		return nil, errors.New("这台 Alcove 没有多设备通道")
	}
	return s.a.Mesh.SendPluginMessage(ctx, deviceID, plugin, payload)
}

// pluginMessage delivers a mesh.send from a full-trust peer to the local
// plugin of the same name.
func (a *App) pluginMessage(ctx context.Context, from mesh.TrustedPeer, plugin string, payload json.RawMessage) (json.RawMessage, error) {
	if a.Sidecars == nil {
		return nil, errors.New("plugins are not available on this device")
	}
	return a.Sidecars.MeshMessage(ctx, plugin, sidecar.MeshFrom{DeviceID: from.DeviceID, Name: from.DeviceName, PublicKey: from.PublicKey}, payload)
}
