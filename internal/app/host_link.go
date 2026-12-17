package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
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
	Info     hostlink.Info
	// Retry is the wait until the next attempt, hostlink.UntilWake, or 0
	// when the link ended.
	Retry time.Duration
	Err   error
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
		update(LinkUpdate{Client: rc, Snapshot: snap, Info: hostlink.InfoOf(c)})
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

// HostPackage downloads the Linux host package of this version of Alcove,
// for a host that has none.
func (a *App) HostPackage(ctx context.Context, platform string) (string, error) {
	st, err := a.Settings()
	if err != nil {
		return "", err
	}
	version := a.cfg.AlcoveVersion
	rel := hostlink.VersionReleases(st.UpdateSource, version, filepath.Join(a.Layout.HostState(), "packages"))
	asset, err := rel.Find(ctx, platform, version)
	if err != nil {
		return "", err
	}
	return rel.Download(ctx, asset)
}

// Version is the version this Alcove deploys and compares hosts with.
func (a *App) Version() string { return a.cfg.AlcoveVersion }
