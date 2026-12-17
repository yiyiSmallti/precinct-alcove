package connectors

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"
)

func (l *link) address() string { return "127.0.0.1:" + strconv.Itoa(l.cfg.Port) }
func (l *link) webhook() error {
	ln, err := net.Listen("tcp", l.address())
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(l.incoming), ReadTimeout: 8 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	stop := context.AfterFunc(l.ctx, func() { srv.Close() })
	defer stop()
	l.status("正在监听 " + l.address() + "/chat")
	return srv.Serve(ln)
}
func (l *link) incoming(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/chat" {
		w.WriteHeader(404)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+l.keys.Token)) != 1 {
		w.WriteHeader(401)
		return
	}
	var m message
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if d.Decode(&m) != nil || !idPattern.MatchString(m.ID) || !idPattern.MatchString(m.Chat) || !idPattern.MatchString(m.Sender) || m.Thread != "" && !idPattern.MatchString(m.Thread) {
		w.WriteHeader(400)
		return
	}
	m.account = digest(l.keys.Token)
	w.WriteHeader(l.receive(m))
}
func (l *link) testHook(live *link) error {
	if live == nil || live.cfg.Port != l.cfg.Port {
		ln, err := net.Listen("tcp", l.address())
		if err != nil {
			return errors.New("监听端口不可用")
		}
		ln.Close()
	}
	return l.postHook(l.ctx, object{"type": "test"})
}
func (l *link) sendHook(ctx context.Context, m message, text string) error {
	return l.postHook(ctx, object{"type": "reply", "id": m.ID, "chat": m.Chat, "thread": m.Thread, "sender": m.Sender, "text": text})
}
func (l *link) postHook(ctx context.Context, v object) error {
	body, _ := json.Marshal(v)
	req, err := http.NewRequestWithContext(ctx, "POST", l.keys.Aux, bytes.NewReader(body))
	if err != nil {
		return errProtocol
	}
	mac := hmac.New(sha256.New, []byte(l.keys.Token))
	mac.Write(body)
	req.Header.Set("X-Alcove-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.client.Do(req)
	if err != nil {
		return errors.New("无法连接回调地址")
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return errors.New("回调未返回成功状态")
	}
	return nil
}
