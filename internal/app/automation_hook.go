package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

const autoHookAddr = "127.0.0.1:18763"
const autoHookPrefix = "/automations/"

func hookURL(id string) string { return "http://" + autoHookAddr + autoHookPrefix + url.PathEscape(id) }

func (a *App) listenAutoHooks(ctx context.Context, r localRule) {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.server != nil || st.closed {
		return
	}
	l, err := net.Listen("tcp", autoHookAddr)
	if err != nil {
		if st.problems == nil {
			st.problems = map[string]string{}
		}
		st.problems[r.Revision] = "本机 Webhook 监听失败，请检查端口 18763"
		return
	}
	delete(st.problems, r.Revision)
	server := &http.Server{Handler: a.autoHook(ctx), ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	st.server = server
	go func() {
		_ = server.Serve(l)
		st.mu.Lock()
		if st.server == server {
			st.server = nil
		}
		st.mu.Unlock()
	}()
}
func (a *App) stopAutoHooks() {
	st := &a.bots.auto
	st.mu.Lock()
	s := st.server
	st.server = nil
	st.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (a *App) hookRule(id string) (localRule, bool) {
	list, _ := a.Bots.List()
	list = append(list, bots.Bot{Def: bots.Def{ID: bots.IndexID, Triggers: a.indexTriggers()}})
	for _, b := range list {
		for _, tr := range b.Triggers {
			if tr.ID == id && tr.LocalRule != "" && !tr.Paused {
				rule, err := a.loadRule(b.ID, tr)
				return rule, err == nil && rule.Event == "webhook"
			}
		}
	}
	return localRule{}, false
}

// Authenticate the exact bytes including the timestamp. The durable digest
// also rejects retries within the clock-skew window, including after restart.
func (a *App) autoHook(ctx context.Context) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id, ok := strings.CutPrefix(req.URL.Path, autoHookPrefix)
		if req.Method != "POST" || !ok || id == "" {
			http.NotFound(w, req)
			return
		}
		stamp := req.Header.Get("X-Alcove-Timestamp")
		sec, err := strconv.ParseInt(stamp, 10, 64)
		sig, err2 := hex.DecodeString(strings.TrimPrefix(req.Header.Get("X-Alcove-Signature"), "sha256="))
		if err != nil || err2 != nil || len(sig) != 32 || a.now().Sub(time.Unix(sec, 0)).Abs() > 5*time.Minute {
			w.WriteHeader(401)
			return
		}
		r, ok := a.hookRule(id)
		if !ok {
			http.NotFound(w, req)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 64<<10))
		if err != nil {
			w.WriteHeader(413)
			return
		}
		key, err := a.Creds.Secrets.Get(r.TokenKey)
		if err != nil || len(key) < 16 {
			w.WriteHeader(401)
			return
		}
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(stamp + "."))
		mac.Write(data)
		if !hmac.Equal(mac.Sum(nil), sig) {
			w.WriteHeader(401)
			return
		}
		var meta struct{ Actor, Subject string }
		_ = json.Unmarshal(data, &meta)
		e := autoEvent{Actor: meta.Actor, Subject: meta.Subject, Text: string(data)}
		if !r.matches(e) {
			w.WriteHeader(204)
			return
		}
		err = a.updateAuto(ctx, r, func(cur *autoCursor) (bool, error) {
			now, id := a.now().UTC(), hex.EncodeToString(sig)
			if _, ok := cur.Seen[id]; ok {
				return false, errAutoRepeat
			}
			stale := now.Add(-6 * time.Minute).Format(time.RFC3339)
			maps.DeleteFunc(cur.Seen, func(_, at string) bool { return at < stale })
			if cur.Seen == nil {
				cur.Seen = map[string]string{}
			}
			cur.Seen[id] = time.Unix(sec, 0).UTC().Format(time.RFC3339)
			cur.queue(autoQueued{Note: eventNote(r, e), Due: now})
			return true, nil
		})
		var start errAutoStart
		switch {
		case errors.As(err, &start):
			// The call is saved and starts at a later tick: the caller must
			// not send it again.
			a.recordAutoProblem(r.Revision, err)
		case errors.Is(err, errAutoRepeat):
			w.WriteHeader(409)
			return
		case errors.Is(err, ErrNoSuchAutomation):
			http.NotFound(w, req)
			return
		case err != nil:
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(202)
	})
}
