package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// What a plugin sends into a task is not the user's: a bot's brief to the
// executor of its card, each next stage it hands over, a dispatch's
// request. The conversation shows it as the bot's (events.Entry.From),
// not as words the user typed. The runtime tells a message's source in its
// user/message event, but the executors' adapters (Codex, Claude Code, pi)
// say "user" whatever they were asked, and Index's self-check takes only a
// "user" message for the request it reviews against, so the prompt goes
// out as before. Alcove marks the message itself as it comes back: the
// text it sent for the plugin, in that session, is the plugin's. Marked
// before anything folds the event, it is the plugin's in the window, in
// the transcript saved for after a restart, and on the devices that follow
// a task this device runs for a card of another's.

// maxPluginSends bounds the sends a session keeps waiting for their
// message: one never echoed (its runtime went away first) is let go.
const maxPluginSends = 16

type pluginSends struct {
	mu    sync.Mutex
	n     uint64
	bySID map[string][]pluginSend
}

type pluginSend struct {
	n            uint64
	text, plugin string
}

// expect records that plugin sends text into session sid now. forget
// drops it again when the runtime did not take the prompt.
func (ps *pluginSends) expect(sid, text, plugin string) (forget func()) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.bySID == nil {
		ps.bySID = map[string][]pluginSend{}
	}
	ps.n++
	n := ps.n
	list := append(ps.bySID[sid], pluginSend{n, text, plugin})
	if len(list) > maxPluginSends {
		list = list[len(list)-maxPluginSends:]
	}
	ps.bySID[sid] = list
	return func() { ps.take(sid, func(s pluginSend) bool { return s.n == n }) }
}

// take removes the first send of sid that matches and returns its plugin.
func (ps *pluginSends) take(sid string, match func(pluginSend) bool) (string, bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	list := ps.bySID[sid]
	for i, s := range list {
		if match(s) {
			if len(list) == 1 {
				delete(ps.bySID, sid)
			} else {
				ps.bySID[sid] = append(list[:i:i], list[i+1:]...)
			}
			return s.plugin, true
		}
	}
	return "", false
}

func (ps *pluginSends) waiting() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return len(ps.bySID) > 0
}

// mark gives the user/message of a text a plugin sent its source, as the
// runtime would for a plugin's own prompt: {"kind":"plugin","plugin":…}.
func (ps *pluginSends) mark(e alrt.Event) alrt.Event {
	if e.Method != "session.event" || !bytes.Contains(e.Params, []byte(`"user/message"`)) || !ps.waiting() {
		return e
	}
	var env map[string]json.RawMessage
	var ev map[string]json.RawMessage
	var data map[string]json.RawMessage
	var head struct {
		SessionID string `json:"sessionId"`
		Event     struct {
			Type string `json:"type"`
			Data struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"data"`
		} `json:"event"`
	}
	if json.Unmarshal(e.Params, &head) != nil || head.Event.Type != "user/message" ||
		json.Unmarshal(e.Params, &env) != nil || json.Unmarshal(env["event"], &ev) != nil || json.Unmarshal(ev["data"], &data) != nil {
		return e
	}
	// The text as the conversation reads it (events' textOf).
	var parts []string
	for _, b := range head.Event.Data.Content {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	text := strings.Join(parts, "\n")
	plugin, ok := ps.take(head.SessionID, func(s pluginSend) bool { return s.text == text })
	if !ok {
		return e
	}
	src, _ := json.Marshal(map[string]string{"kind": "plugin", "plugin": plugin})
	data["source"] = src
	var err error
	if ev["data"], err = json.Marshal(data); err != nil {
		return e
	}
	if env["event"], err = json.Marshal(ev); err != nil {
		return e
	}
	params, err := json.Marshal(env)
	if err != nil {
		return e
	}
	e.Params = params
	return e
}
