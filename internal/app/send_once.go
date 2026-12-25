package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// maxSentOnce bounds the messages remembered, oldest forgotten first.
const maxSentOnce = 500

// sendOnceTimeout ends a send whose device is gone and whose runtime never
// answers.
const sendOnceTimeout = 3 * time.Minute

// sentOnce remembers the messages other devices sent here, so that one sent
// again after a cut connection does not go in twice. The file has no text
// and no names: a hash of device and message id, and what was answered.
type sentOnce struct {
	mu     sync.Mutex
	loaded bool
	list   []sentMessage // oldest first
	flying map[string]*flyingSend
}

type sentMessage struct {
	Key    string                `json:"key"`
	Answer mesh.TaskSendResponse `json:"answer"`
}

type flyingSend struct {
	done chan struct{}
	out  any
	err  error
}

// onceKey names a device's message; "" when it is not to be remembered.
func onceKey(peer mesh.TrustedPeer, id string) string {
	if peer.DeviceID == "" || id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(peer.DeviceID + "\x00" + id))
	return hex.EncodeToString(sum[:])
}

func (a *App) sentOncePath() string {
	if a.Layout.Root == "" {
		return ""
	}
	return filepath.Join(a.Layout.Root, "sent-messages.json")
}

// sendTaskOnce is sendTask, once for each message id of a device.
func (a *App) sendTaskOnce(ctx context.Context, peer mesh.TrustedPeer, req mesh.TaskSendRequest) (any, error) {
	key := onceKey(peer, req.MessageID)
	if key == "" || a.Identity != nil && peer.DeviceID == a.Identity.ID {
		// Alcove's own mail counts its tries itself.
		return a.sendTask(ctx, peer, req)
	}
	s := &a.sent
	s.mu.Lock()
	a.loadSentLocked()
	for _, m := range s.list {
		if m.Key == key {
			s.mu.Unlock()
			return m.Answer, nil
		}
	}
	if f := s.flying[key]; f != nil {
		s.mu.Unlock()
		select {
		case <-f.done:
			return f.out, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.flying == nil {
		s.flying = map[string]*flyingSend{}
	}
	f := &flyingSend{done: make(chan struct{})}
	s.flying[key] = f
	s.mu.Unlock()

	// The connection may break while the message goes in: finish, so that
	// the device's next try learns how it went.
	call, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendOnceTimeout)
	defer cancel()
	finished := false
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !finished {
			f.err = context.Canceled // it panicked; do not leave the others waiting
		}
		if answer, ok := f.out.(mesh.TaskSendResponse); ok && f.err == nil {
			s.list = append(s.list, sentMessage{key, answer})
			if n := len(s.list) - maxSentOnce; n > 0 {
				s.list = append([]sentMessage(nil), s.list[n:]...)
			}
			if path := a.sentOncePath(); path != "" {
				if err := fsutil.WriteJSON(path, s.list, 0o600); err != nil {
					log.Printf("保存已发送消息的记录失败: %v", err)
				}
			}
		}
		delete(s.flying, key)
		close(f.done)
	}()
	f.out, f.err = a.sendTask(call, peer, req)
	finished = true
	return f.out, f.err
}

// loadSentLocked reads the messages of before the last start. The caller
// holds a.sent.mu.
func (a *App) loadSentLocked() {
	if a.sent.loaded {
		return
	}
	a.sent.loaded = true
	path := a.sentOncePath()
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("读取已发送消息的记录失败: %v", err)
		}
		return
	}
	var list []sentMessage
	if err := json.Unmarshal(b, &list); err != nil {
		log.Printf("已发送消息的记录损坏，重新记录: %v", err)
		return
	}
	if n := len(list) - maxSentOnce; n > 0 {
		list = list[n:]
	}
	a.sent.list = list
}
