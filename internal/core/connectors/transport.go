package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/net/websocket"
)

type object = map[string]any

var errProtocol = errors.New("平台响应无效")

func (l *link) run() {
	for delay := time.Second; l.ctx.Err() == nil; delay = min(delay*2, time.Minute) {
		start := time.Now()
		l.connect(false)
		if time.Since(start) > 2*time.Minute {
			delay = time.Second
		}
		l.status(fmt.Sprintf("连接中断，%d 秒后重试", int(delay.Seconds())))
		pause(l.ctx, delay)
	}
}
func (l *link) connect(test bool) error {
	switch l.cfg.Platform {
	case Telegram:
		return l.telegram(test)
	case Slack:
		return l.slack(test)
	case Discord:
		return l.discord(test)
	case Feishu:
		return l.feishu(test)
	default:
		return l.webhook()
	}
}

// Keep URLs, request headers, and raw provider errors out of status and logs.
func (l *link) api(ctx context.Context, path, auth string, in, out any) error {
	method := "GET"
	var data []byte
	if in != nil {
		method = "POST"
		data, _ = json.Marshal(in)
	}
	for tries := 0; ; tries++ {
		req, err := http.NewRequestWithContext(ctx, method, l.base+path, bytes.NewReader(data))
		if err != nil {
			return errProtocol
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Alcove/1.0")
		res, err := l.client.Do(req)
		if err != nil {
			return errProtocol
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		if err != nil {
			return errProtocol
		}
		if res.StatusCode == 429 && tries < 2 {
			n, _ := strconv.Atoi(res.Header.Get("Retry-After"))
			if n > 60 || !pause(ctx, time.Duration(max(n, 1))*time.Second) {
				return errProtocol
			}
			continue
		}
		if res.StatusCode/100 != 2 || json.Unmarshal(body, out) != nil {
			return errProtocol
		}
		return nil
	}
}
func (l *link) socket(raw string) (*websocket.Conn, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !(u.Scheme == "wss" || u.Scheme == "ws" && loopback(u)) {
		return nil, errProtocol
	}
	cfg, err := websocket.NewConfig(raw, "https://"+u.Host)
	if err != nil {
		return nil, errProtocol
	}
	ctx, cancel := context.WithTimeout(l.ctx, 12*time.Second)
	defer cancel()
	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return nil, errProtocol
	}
	ws.MaxPayloadBytes = 4 << 20
	return ws, nil
}

// Heartbeats continue even when a service has no events to deliver.
func (l *link) listen(ws *websocket.Conn, period time.Duration, beat func() error, read func() error) error {
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { ws.SetDeadline(time.Now()) })
	defer stop()
	if beat != nil {
		go func() {
			for pause(ctx, period) {
				ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if beat() != nil {
					ws.SetDeadline(time.Now())
					return
				}
			}
		}()
	}
	l.status("已连接")
	for ctx.Err() == nil {
		ws.SetReadDeadline(time.Now().Add(period*2 + 15*time.Second))
		if err := read(); err != nil {
			return err
		}
	}
	return ctx.Err()
}
func sendFrame(ws *websocket.Conn, v any) error {
	ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return websocket.JSON.Send(ws, v)
}
