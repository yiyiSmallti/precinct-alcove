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

// webhook takes messages on loopback from a gateway the user runs, and posts
// the answers to an address of theirs.
type webhook struct {
	*link
	held bool // the port is already ours, by the running connection
}

func (w *webhook) address() string { return "127.0.0.1:" + strconv.Itoa(w.cfg.Port) }

func (w *webhook) probe() (string, error) {
	if !w.held {
		ln, err := net.Listen("tcp", w.address())
		if err != nil {
			return "", fail(refused, "端口 "+strconv.Itoa(w.cfg.Port)+" 已被占用，请换一个")
		}
		ln.Close()
	}
	return "回调地址", w.call(w.ctx, object{"type": "test"})
}

func (w *webhook) serve() error {
	ln, err := net.Listen("tcp", w.address())
	if err != nil {
		return fail(temporary, "端口 "+strconv.Itoa(w.cfg.Port)+" 已被占用")
	}
	srv := &http.Server{Handler: http.HandlerFunc(w.incoming), ReadTimeout: 8 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	defer context.AfterFunc(w.ctx, func() { srv.Close() })()
	w.ready("正在监听 " + w.address())
	if err = srv.Serve(ln); errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fail(temporary, "监听中断")
}

func (w *webhook) incoming(rw http.ResponseWriter, r *http.Request) {
	status := func(code int) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(code)
		_, _ = rw.Write([]byte(`{"ok":` + strconv.FormatBool(code/100 == 2) + "}\n"))
	}
	if r.URL.Path != "/chat" {
		status(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		status(http.StatusMethodNotAllowed)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+w.keys.Token)) != 1 {
		status(http.StatusUnauthorized)
		return
	}
	// Only these fields are the sender's to set.
	var in struct {
		ID     string `json:"id"`
		Sender string `json:"sender"`
		Name   string `json:"name"`
		Chat   string `json:"chat"`
		Thread string `json:"thread"`
		Text   string `json:"text"`
		webhookExtras
	}
	if json.NewDecoder(http.MaxBytesReader(rw, r.Body, w.bodyLimit())).Decode(&in) != nil || !idPattern.MatchString(in.ID) ||
		!idPattern.MatchString(in.Chat) || !idPattern.MatchString(in.Sender) || in.Thread != "" && !idPattern.MatchString(in.Thread) {
		status(http.StatusBadRequest)
		return
	}
	m := message{ID: in.ID, Sender: in.Sender, Name: in.Name, Chat: in.Chat, Thread: in.Thread, Text: in.Text, Direct: true}
	in.addTo(&m)
	status(w.receive(m))
}

func (w *webhook) limit() int { return 60000 }

func (w *webhook) post(ctx context.Context, m message, o out) (string, error) {
	body := object{"type": "reply", "id": m.ID, "chat": m.Chat, "thread": m.Thread, "sender": m.Sender, "text": o.Text}
	if o.Key != "" {
		body["delivery"] = o.Key
	}
	if len(o.Buttons) > 0 {
		var options []string
		for _, b := range o.Buttons {
			options = append(options, b.Label)
		}
		body["type"], body["options"] = "prompt", options
	}
	return "", w.call(ctx, body)
}

func (w *webhook) edit(context.Context, message, string, out) error { return errNoEdit }
func (w *webhook) remove(context.Context, message, string) error    { return errNoEdit }

func (w *webhook) call(ctx context.Context, v object) error {
	body, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.keys.Aux, bytes.NewReader(body))
	if err != nil {
		return malformed()
	}
	mac := hmac.New(sha256.New, []byte(w.keys.Token))
	mac.Write(body)
	req.Header.Set("X-Alcove-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Alcove/1.0")
	res, err := w.http.Load().Do(req)
	if err != nil {
		return fail(temporary, "连不上回调地址")
	}
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		kind := temporary
		if c := res.StatusCode; c/100 == 3 || c/100 == 4 && c != http.StatusTooManyRequests && c != http.StatusRequestTimeout {
			kind = refused
		}
		return fail(kind, "回调地址没有接受消息（"+strconv.Itoa(res.StatusCode)+"）")
	}
	return nil
}
