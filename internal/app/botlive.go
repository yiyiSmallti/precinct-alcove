package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// A bot's reply as it is written (ADR 0012 「联系人与对话」): the brain
// answers the owner with its reply tool, so the text arrives as that tool
// call's arguments. The bot's runtime streams them (assistant/live-chunk,
// tool-call-delta); the conversation shows the text growing until the brain
// posts the message itself (bots.post), which takes the draft's place.

// replyTool is the brain's tool that sends the owner a message; the
// runtime prefixes its server's name (<server>__orchestrator_reply).
const replyTool = "orchestrator_reply"

// draftLinger is how long a finished draft waits for its message before it
// is dropped: a reply the gate refused never comes.
const draftLinger = 15 * time.Second

// BotDraft is a bot's reply being written: Text is what there is of it so
// far ("" while the call has only started).
type BotDraft struct {
	Bot     string
	Text    string
	Started time.Time
}

// liveCall is a tool call a bot's brain is streaming.
type liveCall struct {
	key     string // runtime/session/turn/step/index of the call
	runtime string
	session string
	name    string
	args    strings.Builder
	draft   BotDraft
	gen     int
}

func (c *liveCall) reply() bool { return strings.HasSuffix(c.name, replyTool) }

type botLive struct {
	// notify is held from a change of a draft through telling the window
	// of it, so the window hears of them in the order they happened (a
	// clear never comes before the update it ends). OnBotDraft only queues.
	notify sync.Mutex
	mu     sync.Mutex
	// bots maps a runtime id to the bot whose brain it is ("" for none).
	bots map[string]string
	// calls are the tool calls being streamed, by key; drafts the reply
	// each bot is writing, one of them.
	calls  map[string]*liveCall
	drafts map[string]*liveCall
	gen    int
	// stale are the brain runtimes to restart once idle: their bot's
	// model changed while they were busy (refreshBotRuntime).
	stale map[string]string
}

// BotDraft is the reply a bot whose home is here is writing, if any.
func (a *App) BotDraft(bot string) (BotDraft, bool) {
	a.botLive.mu.Lock()
	defer a.botLive.mu.Unlock()
	d := a.botLive.drafts[bot]
	if d == nil {
		return BotDraft{}, false
	}
	return d.draft, true
}

// liveBot is the bot whose brain runtime id is, "" for any other runtime:
// a brain runs in its bot's folder, bots/<id> (bot-org/bots/<id> for the
// organisation's), never in a worktree. Only the path is looked at: this
// runs on every streamed tool call of every runtime.
func (a *App) liveBot(id string) string {
	a.botLive.mu.Lock()
	bot, known := a.botLive.bots[id]
	a.botLive.mu.Unlock()
	if known {
		return bot
	}
	p := a.Runtimes.ByID(id)
	if p == nil {
		return ""
	}
	if p.Spec.Worktree == "" {
		dir := filepath.Clean(p.Spec.Cwd)
		parent, base := filepath.Dir(dir), filepath.Base(dir)
		switch {
		case a.Bots != nil && parent == filepath.Clean(a.Bots.Dir):
			bot = base
		case a.OrgBots != nil && parent == filepath.Clean(a.OrgBots.Dir):
			bot = orgContactID(base)
		}
	}
	a.botLive.mu.Lock()
	if a.botLive.bots == nil {
		a.botLive.bots = map[string]string{}
	}
	a.botLive.bots[id] = bot
	a.botLive.mu.Unlock()
	return bot
}

// BotBrain is the bot whose brain runtime id is and the folder it works in:
// a bot whose home is here, or Index herself (bots.IndexID), whose brain
// runs in <data dir>/bot; "" for any other runtime.
func (a *App) BotBrain(id string) (bot, dir string) {
	bot = a.liveBot(id)
	p := a.Runtimes.ByID(id)
	if p == nil {
		return bot, ""
	}
	if p.Spec.Profile == connectorProfile {
		return "", "" // an external chat, not the bot's conversation here
	}
	dir = filepath.Clean(p.Spec.Cwd)
	if bot == "" && p.Spec.Worktree == "" && dir == filepath.Join(a.Layout.Root, "bot") {
		bot = bots.IndexID
	}
	if bot == "" {
		return "", ""
	}
	return bot, dir
}

// botLiveEvent follows a bot's brain runtime for its replies being written.
func (a *App) botLiveEvent(id string, e alrt.Event) {
	if e.Method != "session.event" && e.Method != "session.status" {
		return
	}
	var env struct {
		SessionID string `json:"sessionId"`
		Status    string `json:"status"`
		Event     struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		} `json:"event"`
	}
	if json.Unmarshal(e.Params, &env) != nil {
		return
	}
	if e.Method == "session.status" {
		if env.Status != "running" {
			a.settleDrafts(id, env.SessionID)
			a.staleIdle(id)
		}
		return
	}
	switch env.Event.Type {
	case "user/message", "tool/call", "tool/result":
		if strings.HasPrefix(env.SessionID, "orchestrator-") {
			a.trialSkillEvent(id, env.SessionID, env.Event.Type, env.Event.Data)
		}
		return
	case "assistant/live-chunk":
	case "assistant/message":
		// The step is over: its reply call runs now, and its message
		// follows. One that never comes is dropped in a while.
		a.settleDrafts(id, env.SessionID)
		return
	default:
		return
	}
	var d struct {
		Turn, Step int
		Chunk      struct {
			Type           string `json:"type"`
			Index          int    `json:"index"`
			Name           string `json:"name"`
			ArgumentsDelta string `json:"argumentsDelta"`
		} `json:"chunk"`
	}
	if json.Unmarshal(env.Event.Data, &d) != nil || d.Chunk.Type != "tool-call-delta" {
		return
	}
	bot := a.liveBot(id)
	if bot == "" {
		return
	}
	key := fmt.Sprintf("%s/%s/%d/%d/%d", id, env.SessionID, d.Turn, d.Step, d.Chunk.Index)
	a.botLive.notify.Lock()
	defer a.botLive.notify.Unlock()
	a.botLive.mu.Lock()
	if a.botLive.calls == nil {
		a.botLive.calls = map[string]*liveCall{}
		a.botLive.drafts = map[string]*liveCall{}
	}
	// Each call keeps its own name and arguments: a later chunk of another
	// tool, named or not, never touches the reply being written.
	c := a.botLive.calls[key]
	if c == nil {
		a.botLive.gen++
		c = &liveCall{key: key, runtime: id, session: env.SessionID, gen: a.botLive.gen, draft: BotDraft{Bot: bot, Started: time.Now()}}
		a.botLive.calls[key] = c
	}
	named := c.name == "" && d.Chunk.Name != ""
	if named {
		c.name = d.Chunk.Name
	}
	c.args.WriteString(d.Chunk.ArgumentsDelta)
	if !c.reply() {
		a.botLive.mu.Unlock()
		return
	}
	text := partialStringField(c.args.String(), "text")
	changed := named || text != c.draft.Text || a.botLive.drafts[bot] != c
	c.draft.Text = text
	a.botLive.drafts[bot] = c
	draft := c.draft
	a.botLive.mu.Unlock()
	if changed && a.OnBotDraft != nil {
		a.OnBotDraft(bot, &draft)
	}
}

// settleDrafts ends the calls of a session that finished a step: a reply
// among them waits draftLinger for its message, the rest go now.
func (a *App) settleDrafts(runtime, session string) {
	a.botLive.mu.Lock()
	shown := map[*liveCall]bool{}
	for _, d := range a.botLive.drafts {
		shown[d] = true
	}
	var gens []int
	for key, c := range a.botLive.calls {
		if c.runtime != runtime || c.session != session {
			continue
		}
		if shown[c] {
			gens = append(gens, c.gen)
		} else {
			delete(a.botLive.calls, key)
		}
	}
	a.botLive.mu.Unlock()
	for _, g := range gens {
		time.AfterFunc(draftLinger, func() {
			a.dropDrafts(func(c *liveCall) bool { return c.gen == g })
		})
	}
}

// dropBotDraft ends a bot's draft: its message has come.
func (a *App) dropBotDraft(bot string) {
	a.dropDrafts(func(c *liveCall) bool { return c.draft.Bot == bot })
}

// dropDrafts forgets the calls match picks, and tells the window of the
// replies among them that were shown.
func (a *App) dropDrafts(match func(*liveCall) bool) {
	a.botLive.notify.Lock()
	defer a.botLive.notify.Unlock()
	a.botLive.mu.Lock()
	var gone []string
	for bot, c := range a.botLive.drafts {
		if match(c) {
			delete(a.botLive.drafts, bot)
			gone = append(gone, bot)
		}
	}
	for key, c := range a.botLive.calls {
		if match(c) {
			delete(a.botLive.calls, key)
		}
	}
	a.botLive.mu.Unlock()
	if a.OnBotDraft != nil {
		for _, bot := range gone {
			a.OnBotDraft(bot, nil)
		}
	}
}

// forgetLiveRuntime drops what is known of a runtime that exited.
func (a *App) forgetLiveRuntime(id string) {
	a.botLive.mu.Lock()
	delete(a.botLive.bots, id)
	delete(a.botLive.stale, id)
	a.botLive.mu.Unlock()
	a.dropDrafts(func(c *liveCall) bool { return c.runtime == id })
}

// partialStringField is the value, as far as it has come, of the string
// field name of a JSON object still being written: {"a":"b","text":"Hel
// gives "Hel". An escape cut off at the end is left out.
func partialStringField(raw, name string) string {
	needle := strconv.Quote(name)
	for from := 0; ; {
		i := strings.Index(raw[from:], needle)
		if i < 0 {
			return ""
		}
		i += from + len(needle)
		from = i
		j := skipSpace(raw, i)
		if j >= len(raw) || raw[j] != ':' {
			continue
		}
		j = skipSpace(raw, j+1)
		if j >= len(raw) || raw[j] != '"' {
			continue
		}
		return partialString(raw[j+1:])
	}
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// partialString decodes a JSON string body up to its closing quote or the
// end of what there is.
func partialString(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			return b.String()
		case c != '\\':
			r, n := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && n <= 1 && !utf8.FullRuneInString(s[i:]) {
				return b.String() // a character cut off at the end
			}
			b.WriteString(s[i : i+n])
			i += n
			continue
		}
		if i+1 >= len(s) {
			return b.String()
		}
		switch s[i+1] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'u':
			if i+6 > len(s) {
				return b.String()
			}
			n, err := strconv.ParseUint(s[i+2:i+6], 16, 32)
			if err != nil {
				return b.String()
			}
			r := rune(n)
			if r >= 0xD800 && r < 0xDC00 {
				// A surrogate pair: the low half follows.
				if i+12 > len(s) {
					return b.String()
				}
				if s[i+6] == '\\' && s[i+7] == 'u' {
					if lo, err := strconv.ParseUint(s[i+8:i+12], 16, 32); err == nil {
						r = 0x10000 + (r-0xD800)<<10 + (rune(lo) - 0xDC00)
						b.WriteRune(r)
						i += 12
						continue
					}
				}
			}
			b.WriteRune(r)
			i += 6
			continue
		default: // " \ / and anything else stand for themselves
			b.WriteByte(s[i+1])
		}
		i += 2
	}
	return b.String()
}
