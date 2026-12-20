package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

type desktopService struct {
	mu      sync.Mutex
	epoch   string
	sent    map[[2]string]*desktopResult
	uploads map[string]*desktopUpload
	web     *webClient
}

func (d *desktopService) generation() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.epoch == "" {
		d.epoch = shortRandHex(16)
	}
	return d.epoch
}

func (a *App) desktopRequest(ctx context.Context, peer mesh.TrustedPeer, method string, raw json.RawMessage) (any, bool, error) {
	switch method {
	case mesh.MethodDesktopSend, mesh.MethodAttachmentChunk, mesh.MethodTaskDelete, mesh.MethodTaskMerge:
	default:
		return nil, false, nil
	}
	if peer.Role != mesh.RoleFull || peer.DeviceID == "" {
		return nil, true, errors.New("需要完全控制权限")
	}
	switch method {
	case mesh.MethodDesktopSend:
		var req mesh.DesktopSend
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, true, err
		}
		out, err := a.sendOnce(ctx, peer, req)
		return out, true, err
	case mesh.MethodAttachmentChunk:
		var req mesh.AttachmentChunk
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, true, err
		}
		out, err := a.receiveChunk(peer.DeviceID, req)
		return out, true, err
	default:
		var req mesh.TaskMutation
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, true, err
		}
		return struct{}{}, true, a.mutateTask(method, req)
	}
}

// The same ID can arrive on a replacement connection before the first
// handler returns. Keep both successes and failures until the retry window
// has closed. Never reissue an ambiguous prompt across a host restart.
type desktopResult struct {
	digest  [32]byte
	done    chan struct{}
	out     any
	err     error
	expires time.Time
}

func (a *App) sendOnce(ctx context.Context, peer mesh.TrustedPeer, req mesh.DesktopSend) (any, error) {
	d := &a.desktop
	if req.Epoch != d.generation() || req.ID == "" || len(req.ID) > 80 {
		return nil, errors.New("远端已重启或消息编号无效，请检查对话")
	}
	b, err := json.Marshal(req.Prompt)
	if err != nil {
		return nil, err
	}
	key := [2]string{peer.DeviceID, req.ID}
	digest := sha256.Sum256(b)
	d.mu.Lock()
	if prev := d.sent[key]; prev != nil {
		d.mu.Unlock()
		if digest != prev.digest {
			return nil, errors.New("消息编号重复")
		}
		select {
		case <-prev.done:
			return prev.out, prev.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if d.sent == nil {
		d.sent = make(map[[2]string]*desktopResult)
	}
	for k, v := range d.sent {
		if !v.expires.IsZero() && time.Now().After(v.expires) {
			delete(d.sent, k)
		}
	}
	if len(d.sent) >= 4096 {
		d.mu.Unlock()
		return nil, errors.New("发送过于频繁")
	}
	r := &desktopResult{digest: digest, done: make(chan struct{})}
	d.sent[key] = r
	d.mu.Unlock()
	call, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if sid := req.Prompt.SessionID; sid != "" {
		if _, ok := a.Tasks.Get(req.Prompt.WorkspaceID, sid); !ok {
			r.err = errors.New("任务已不存在，未补发消息")
		}
	}
	if r.err == nil {
		r.out, r.err = a.HandleRemoteRequest(call, peer, mesh.MethodTaskSend, b)
	}
	d.mu.Lock()
	r.expires = time.Now().Add(5 * time.Minute)
	close(r.done)
	d.mu.Unlock()
	return r.out, r.err
}

func (a *App) mutateTask(method string, r mesh.TaskMutation) error {
	if !r.Confirmed || r.TaskID == "" || (method != mesh.MethodTaskDelete && r.Discard) {
		return errors.New("请先确认对远端任务的操作")
	}
	w, err := a.Workspaces.Find(r.WorkspaceID)
	if err != nil {
		return err
	}
	t, ok := a.Tasks.Get(w.ID, r.TaskID)
	if !ok {
		return errors.New("任务已不存在")
	}
	if t.HeldBy != "" || t.HandedTo == "-" || a.TaskQueued(w.ID, t.ID) {
		return errors.New("任务正在排队或交接，请稍后再操作")
	}
	for _, p := range a.RunningRuntimes() {
		if slices.Contains(p.Running, t.ID) {
			return errors.New("请先停止任务")
		}
	}
	if t.IsTerminal() && a.Terminals != nil {
		for _, i := range a.Terminals.RemoteTerminalInfos() {
			if i.WorkspaceID == w.ID && i.SessionID == t.ID && (i.Alive || i.Status == "launching") {
				return errors.New("请先退出终端")
			}
		}
	}
	perform := func() error {
		if method == mesh.MethodTaskMerge {
			return a.MergeTask(w, &t)
		}
		return a.DeleteTask(w, &t, r.Discard)
	}
	// A window also owns pending transcript saves and the local task index.
	if window, ok := a.Terminals.(interface {
		RemoteTaskChange(mesh.TaskMutation, bool, func() error) error
	}); ok {
		err = window.RemoteTaskChange(r, method == mesh.MethodTaskDelete, perform)
	} else {
		err = perform()
	}
	// An archive script is approved per removal, on the device that runs it.
	var review *WorktreeReview
	if errors.As(err, &review) {
		return errors.New("移除前要运行项目的归档脚本，请在目标设备上移除并确认")
	}
	if err == nil {
		a.TasksChanged(method)
	}
	return err
}

type desktopUpload struct {
	peer, dir, name string
	offset          int64
	timer           *time.Timer
}

// Each file gets a private, host-chosen directory. Only the final receipt
// publishes the path. A broken connection leaves no permanent partial file.
func (a *App) receiveChunk(peer string, r mesh.AttachmentChunk) (mesh.AttachmentReceipt, error) {
	var out mesh.AttachmentReceipt
	d := &a.desktop
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(r.Data) > mesh.AttachmentChunkSize || r.Offset < 0 || r.Offset > mesh.MaxAttachmentSize-int64(len(r.Data)) || (!r.Final && len(r.Data) == 0) {
		return out, errors.New("附件过大或分块无效")
	}
	if r.Token == "" {
		if r.Offset != 0 || !filepath.IsLocal(r.Name) || r.Name == "." || strings.ContainsAny(r.Name, "/\\:\r\n\x00") || len(d.uploads) >= 32 {
			return out, errors.New("附件名称或上传数量无效")
		}
		root := filepath.Join(a.Layout.Root, "attachments")
		if err := os.MkdirAll(root, 0700); err != nil {
			return out, err
		}
		dir, err := os.MkdirTemp(root, "remote-")
		if err != nil {
			return out, err
		}
		if d.uploads == nil {
			d.uploads = map[string]*desktopUpload{}
		}
		r.Token = shortRandHex(24)
		u := &desktopUpload{peer: peer, dir: dir, name: r.Name}
		d.uploads[r.Token] = u
		token := r.Token
		u.timer = time.AfterFunc(10*time.Minute, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.uploads[token] == u {
				delete(d.uploads, token)
				_ = os.RemoveAll(dir)
			}
		})
	}
	u := d.uploads[r.Token]
	if u == nil || u.peer != peer || r.Offset != u.offset {
		return out, errors.New("上传已过期或分块顺序错误")
	}
	path := filepath.Join(u.dir, u.name)
	flags := os.O_WRONLY | os.O_APPEND
	if u.offset == 0 {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return out, err
	}
	_, err = f.Write(r.Data)
	err = errors.Join(err, f.Close())
	if err != nil {
		delete(d.uploads, r.Token)
		u.timer.Stop()
		_ = os.RemoveAll(u.dir)
		return out, err
	}
	u.offset += int64(len(r.Data))
	if r.Final {
		delete(d.uploads, r.Token)
		u.timer.Stop()
		out.Path = path
	} else {
		out.Token = r.Token
	}
	return out, nil
}
