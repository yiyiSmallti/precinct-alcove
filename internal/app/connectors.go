package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
	"golang.org/x/net/http/httpproxy"
)

type externalChats struct {
	*connectors.Manager
	active sync.Map // reviewKey -> connectors.Turn, only during the originating prompt
}

func (a *App) initConnectors() {
	a.ChatLinks.Manager = connectors.New(filepath.Join(a.Layout.Root, "connectors"), a.cfg.Secrets, a.connectorTurn, func(text string) bool {
		r, err := sessexport.NewRedactor(a.knownSecrets(), sessexport.Policy{Key: make([]byte, 32)})
		return err != nil || r.Text(text) != text
	})
	// The same network settings the runtimes get.
	a.ChatLinks.Proxy = func(ctx context.Context) connectors.ProxyFunc {
		st, err := a.Settings()
		if err != nil {
			return nil
		}
		read := a.cfg.ReadSystemProxy
		if read == nil {
			read = netproxy.ReadSystem
		}
		v, _, err := netproxy.Resolve(ctx, st.NetworkProxy, os.Environ(), read)
		if err != nil {
			return nil
		}
		return (&httpproxy.Config{HTTPProxy: v.HTTP, HTTPSProxy: v.HTTPS, NoProxy: v.NoProxy}).ProxyFunc()
	}
}

// ConnectorBot reports whether a bot can be reached from a chat platform: one
// of this device's own, not the organisation's and not a local agent.
func (a *App) ConnectorBot(id string) bool {
	if id == bots.IndexID {
		return true
	}
	bot, ok := a.localBot(id)
	return ok && !isOrgBot(id) && bot.Home == a.Identity.ID && bot.Source != bots.SourceLocalAgent &&
		bot.Source != bots.SourceOrg && !strings.HasPrefix(id, bots.TrialPrefix)
}

var errConnectorTurn = errors.New("Bot 没有正常结束，请在 Alcove 检查 Bot 和模型设置")

// connectorTurn runs one turn for an external chat. What it returns as an
// error is shown in that chat, so the causes stay in the host's log.
func (a *App) connectorTurn(ctx context.Context, t connectors.Turn) (string, error) {
	text, err := a.connectorRun(ctx, t)
	if err != nil && ctx.Err() == nil {
		a.pluginLog("host", "warn", "external chat turn failed: "+err.Error())
		return "", errConnectorTurn
	}
	return text, err
}

// connectorRun uses the bot's own persona and model with an independent Index
// home: the contact inbox has no thread key, and what is said there must not
// turn up in a chat platform, nor the other way round.
func (a *App) connectorRun(ctx context.Context, t connectors.Turn) (string, error) {
	st, err := a.Settings()
	if err != nil || st.Bots.Allow == "off" || a.cfg.Node == "" || a.cfg.IndexBin == "" {
		return "", errors.New("本机 Bot 不可用")
	}
	var persona, brain string
	tools := []string{"ask_user_question"}
	if t.Bot == bots.IndexID {
		soul, err := a.Personal.Soul()
		if err != nil {
			return "", err
		}
		persona = bots.Persona(soul.Text)
		brain = filepath.Join(a.Layout.Root, "bot")
		if t.Owner {
			tools = append(tools, "bash", "read_file", "write_file", "edit_file")
		}
	} else {
		bot, ok := a.localBot(t.Bot)
		if !ok || !a.ConnectorBot(t.Bot) {
			return "", errors.New("仅支持本机个人 Bot")
		}
		persona, brain = bot.Persona(), bot.Dir
		if t.Owner {
			for _, name := range []string{"web_search", "web_fetch", "read_file", "write_file", "edit_file", "bash"} {
				if slices.Contains(bot.Tools, name) {
					tools = append(tools, name)
				}
			}
		}
	}
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{Plugin: dailyBrain, Profile: "daily", Cwd: brain})
	if owner, err := a.runtimeOwner("daily", brain, hooks); err != nil || owner != "" {
		return "", errors.New("组织托管的 Bot 不可外接")
	}
	dir := filepath.Join(a.Layout.Root, "connector-sessions", t.Bot)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	rc := runtimeCmd{kind: alrt.KindIndex, command: a.cfg.Node, args: []string{a.cfg.IndexBin, "--home", filepath.Join(dir, ".alcove-index")}, botBrain: true}
	if model, ok := a.BotModelOf(t.Bot); ok {
		rc.botModel = &model
	}
	p, err := a.launchWith(ctx, rc, "connector", dir, nil, nil, "", true, "", "", false)
	if err != nil {
		return "", err
	}
	key := reviewKey{p.ID, t.Session}
	if _, busy := a.ChatLinks.active.LoadOrStore(key, t); busy {
		return "", errors.New("会话忙")
	}
	defer a.ChatLinks.active.Delete(key)
	s := &pluginSession{id: t.Session, runtime: p.ID, view: events.NewSession(t.Session)}
	a.sessions.mu.Lock()
	if a.sessions.byID == nil {
		a.sessions.byID = map[string]*pluginSession{}
	}
	a.sessions.byID["\x00"+t.Session] = s
	a.sessions.mu.Unlock()
	defer func() {
		a.sessions.mu.Lock()
		delete(a.sessions.byID, "\x00"+t.Session)
		a.sessions.mu.Unlock()
		if ctx.Err() != nil {
			stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = a.Bridge.Call(stop, p.ID, "session.cancel", map[string]string{"sessionId": t.Session}, nil)
		}
	}()
	text := t.Text
	if !t.Owner {
		who := t.Sender
		if t.Name != "" {
			who = t.Name + "，" + who
		}
		persona += "\n发言的是主人允许的其他人，不是主人本人。每条消息开头注明了是谁。"
		text = "［" + who + "］\n" + text
	}
	agent, _ := json.Marshal(map[string]any{"systemPrompt": persona + "\n这是聊天软件里的对话。直接用最终消息回复，不要包含密钥、私有文件或其他会话的内容。", "tools": tools})
	opts := alrt.PromptOptions{MessageID: t.MessageID, Agent: agent, PermissionMode: permission.Ask}
	if _, err = p.PromptWith(ctx, t.Session, []any{map[string]string{"type": "text", "text": text}}, opts); err != nil {
		return "", err
	}
	if err = p.Wait(ctx, t.Session); err != nil {
		return "", err
	}
	a.settle(p, s)
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	answer, failed := lastAnswer(s.view)
	if failed != "" {
		return "", errors.New(failed)
	}
	if s.view.Running() {
		return "", errors.New("the turn did not settle")
	}
	return answer, nil
}

// connectorReview answers the approvals and questions of an external chat's
// turn in that chat. Every other session goes where it always did.
func (a *App) connectorReview(ctx context.Context, rt, sid string, ap *alrt.ApprovalRequest, q *alrt.QuestionRequest) alrt.ReviewResult {
	value, ok := a.ChatLinks.active.Load(reviewKey{rt, sid})
	if !ok {
		return a.reviewRequest(ctx, rt, sid, ap, q)
	}
	t := value.(connectors.Turn)
	result := alrt.ReviewResult{By: "connector:" + sid, Outcome: alrt.Rejected}
	if ap != nil {
		reason := ap.DisplayReason.Text("zh")
		if reason == "" {
			reason = ap.Reason
		}
		// Nobody can approve what is not said.
		if !t.Owner || strings.TrimSpace(reason) == "" {
			return result
		}
		v, err := t.Ask(ctx, connectors.Prompt{Title: "需要你审批（" + ap.ToolName + "）", Text: reason, Approval: true})
		if err == nil && v.Allowed {
			result.Outcome = alrt.AllowedOnce
		}
		return result
	}
	if q == nil {
		return result
	}
	for _, question := range q.Questions {
		p := connectors.Prompt{Title: question.Question, Text: question.Detail, Multi: question.MultiSelect}
		for _, o := range question.Options {
			p.Options = append(p.Options, connectors.Option{Label: o.Label, Detail: o.Description})
		}
		v, err := t.Ask(ctx, p)
		if err != nil {
			return result
		}
		result.Answers = append(result.Answers, chatAnswer(question, v))
	}
	return result
}

// chatAnswer is a chat reply as the runtime takes it: the options picked, or
// the person's own words.
func chatAnswer(q alrt.Question, v connectors.Reply) alrt.Answer {
	a := alrt.Answer{ID: q.ID, Selected: []string{}}
	for _, i := range v.Selected {
		if i >= 0 && i < len(q.Options) {
			a.Selected = append(a.Selected, q.Options[i].Label)
		}
	}
	if len(a.Selected) == 0 {
		a.Custom = v.Text
	}
	return a
}
