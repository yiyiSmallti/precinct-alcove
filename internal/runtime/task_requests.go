package runtime

// What a background runtime asks the window for: approvals, answers, ChatGPT
// tokens. The window may be away, go away before it answered, or come back
// as another process; the runtime sees one request with one answer.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

const (
	accessMethod      = "model.chatgptAccess"
	zcodeAccessMethod = "model.zcodeAccess"
)

func isAccessMethod(method string) bool {
	return method == accessMethod || method == zcodeAccessMethod
}

// Request passes a runtime's request to the window. No window can never
// approve an action, and a window that went away did not refuse it: the
// request waits for the next one, until the runtime withdraws it or ends.
func (t *ownedTask) Request(ctx context.Context, a *hostipc.Attachment, method string, b json.RawMessage) (any, error) {
	asked, done := t.asked.track(ctx, requestID(b))
	defer done()
	// Render beside the sandbox even when no window is attached.
	if method == renderHTMLMethod {
		return t.bridge.renderHTML(asked, a.Target, b)
	}
	var lost *hostipc.Attachment
	for {
		t.mu.Lock()
		viewer, wake := t.viewer, t.changed
		access := t.accessFor(method)
		t.mu.Unlock()
		if viewer != nil && viewer != lost {
			var result json.RawMessage
			err := viewer.Conn.Call(asked, method, taskCallback{a.Target, b}, &result)
			var answered *jsonrpc.Error
			switch {
			case err == nil || errors.As(err, &answered):
				if isAccessMethod(method) {
					t.keepAccess(method, result)
				}
				return result, err
			case asked.Err() == nil:
				// The connection broke: OnDetach is about to say so.
				lost = viewer
				continue
			}
		}
		if viewer == nil {
			switch method {
			case accessMethod, zcodeAccessMethod:
				if access.expires > time.Now().Add(time.Minute).Unix() {
					return map[string]string{"access": access.value}, nil
				}
			case "pane.open", "file.open":
				// Nobody to show it to, and no use in it popping up hours
				// later; the runtime would stand still until then.
				return hostResult(errors.New("Alcove 窗口未打开"))
			}
		}
		select {
		case <-asked.Done():
			if method == "approval.ask" && ctx.Err() == nil {
				return map[string]string{"outcome": Cancelled}, nil
			}
			return nil, asked.Err()
		case <-wake:
		}
	}
}

// accessToken is the last ChatGPT token the window gave the process. The
// runtime asks for one on every model request, which must not need a window.
// The refresh token, and with it every renewal, stays with the window.
type accessToken struct {
	value   string
	expires int64 // unix seconds
}

func (t *ownedTask) accessFor(method string) accessToken {
	if method == zcodeAccessMethod {
		return t.zcodeAccess
	}
	return t.access
}

// keepAccess takes the window's answer; a refusal drops the token.
func (t *ownedTask) keepAccess(method string, result json.RawMessage) {
	var r struct {
		Access string `json:"access"`
	}
	if result != nil {
		json.Unmarshal(result, &r)
	}
	tok := accessToken{r.Access, tokenExpiry(r.Access)}
	t.mu.Lock()
	defer t.mu.Unlock()
	if method == zcodeAccessMethod {
		t.zcodeAccess = tok
	} else {
		t.access = tok
	}
}

// tokenExpiry reads exp from a JWT; 0, which keeps nothing, when there is
// none. It decides only how long to reuse the token, never whether to trust
// it.
func tokenExpiry(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err != nil || json.Unmarshal(b, &claims) != nil {
		return 0
	}
	return claims.Exp
}

func requestID(b json.RawMessage) string {
	var p struct {
		RequestID string `json:"requestId"`
	}
	json.Unmarshal(b, &p)
	return p.RequestID
}

// taskRequests are the open requests by id, so that one withdrawn while no
// window is there is not asked when one returns.
type taskRequests struct {
	mu    sync.Mutex
	open  map[string]context.CancelFunc
	early map[string]time.Time // withdrawn before the request was served
}

func (r *taskRequests) track(ctx context.Context, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	if id == "" {
		return ctx, cancel
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.early[id]; ok {
		delete(r.early, id)
		cancel()
	}
	if r.open == nil {
		r.open = map[string]context.CancelFunc{}
	}
	r.open[id] = cancel
	return ctx, func() {
		r.mu.Lock()
		delete(r.open, id)
		r.mu.Unlock()
		cancel()
	}
}

func (r *taskRequests) withdraw(id string) {
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if cancel := r.open[id]; cancel != nil {
		cancel()
		return
	}
	now := time.Now()
	for old, at := range r.early {
		if now.Sub(at) > time.Minute {
			delete(r.early, old)
		}
	}
	if r.early == nil {
		r.early = map[string]time.Time{}
	}
	r.early[id] = now
}
