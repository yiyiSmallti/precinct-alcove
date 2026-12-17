package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Link clients are intentionally separate from the paired peer store. An
// SSH login must never silently authorize another route to the same device.
type linkPush struct {
	id     string
	notify func(mesh.RemoteNotification)
}

func (p linkPush) Request(context.Context, string, json.RawMessage) (any, error) {
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unsupported"}
}
func (p linkPush) Notify(method string, params json.RawMessage) {
	p.notify(mesh.RemoteNotification{DeviceID: p.id, Method: method, Params: params})
}

type LinkUpdate struct {
	Client   *mesh.RemoteClient
	Snapshot *mesh.Snapshot
	Retry    time.Duration
	Err      error
}

func FollowHost(ctx context.Context, link hostlink.Link, notify func(mesh.RemoteNotification), update func(LinkUpdate)) {
	err := link.Follow(ctx, func(c io.ReadWriteCloser, id string) error {
		key := link.Target.ID() + "/" + id
		rc := mesh.NewLocalClient(c, key, link.Target.Label(), linkPush{key, notify})
		rc.Transport = link.Target.Kind
		snap, err := LinkSnapshot(ctx, rc)
		if err != nil {
			return err
		}
		if snap.Device.DeviceID != id {
			return errors.New("宿主身份与快照不符")
		}
		update(LinkUpdate{Client: rc, Snapshot: snap})
		select {
		case <-rc.Done():
		case <-ctx.Done():
		}
		return nil
	}, func(err error, d time.Duration) { update(LinkUpdate{Err: err, Retry: d}) })
	update(LinkUpdate{Err: err})
}

func LinkSnapshot(ctx context.Context, rc *mesh.RemoteClient) (*mesh.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var snap mesh.Snapshot
	err := rc.Call(ctx, mesh.MethodSnapshot, nil, &snap)
	return &snap, err
}
