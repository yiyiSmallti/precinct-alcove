package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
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
}

// The contact inbox has no thread key. Use the bot's own persona and model
// with an independent Index home, never forward unsolicited contact posts.
func (a *App) connectorTurn(ctx context.Context, t connectors.Turn) (string, error) {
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
		if !ok || isOrgBot(t.Bot) || bot.Home != a.Identity.ID || bot.Source == bots.SourceLocalAgent || bot.Source == bots.SourceOrg || strings.HasPrefix(t.Bot, bots.TrialPrefix) {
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
	agent, _ := json.Marshal(map[string]any{"systemPrompt": persona + "\n这是外部聊天。直接用最终消息回复，不包含密钥、私有文件或其他会话内容。", "tools": tools})
	opts := alrt.PromptOptions{MessageID: t.MessageID, Agent: agent, PermissionMode: permission.Ask}
	if _, err = p.PromptWith(ctx, t.Session, []any{map[string]string{"type": "text", "text": t.Text}}, opts); err != nil {
		return "", err
	}
	if err = p.Wait(ctx, t.Session); err != nil {
		return "", err
	}
	a.settle(p, s)
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	text, failed := lastAnswer(s.view)
	if failed != "" || s.view.Running() {
		return "", errors.New("Bot 未完成回复")
	}
	return text, nil
}

func (a *App) connectorReview(ctx context.Context, rt, sid string, ap *alrt.ApprovalRequest, q *alrt.QuestionRequest) alrt.ReviewResult {
	value, ok := a.ChatLinks.active.Load(reviewKey{rt, sid})
	if !ok {
		return a.reviewRequest(ctx, rt, sid, ap, q)
	}
	t := value.(connectors.Turn)
	result := alrt.ReviewResult{By: "connector:" + sid, Outcome: alrt.Rejected}
	if ap != nil {
		if !t.Owner {
			return result
		}
		reason := ap.DisplayReason.Text("zh")
		if reason == "" {
			reason = ap.Reason
		}
		if strings.TrimSpace(reason) == "" {
			return result
		}
		v, err := t.Ask(ctx, "审批请求 · "+ap.ToolName+"\n"+reason, true, func(s string) bool { return s == "允许" || s == "拒绝" })
		if err == nil && v == "允许" {
			result.Outcome = alrt.AllowedOnce
		}
	} else if q != nil {
		for _, question := range q.Questions {
			prompt := question.Question
			if question.Detail != "" {
				prompt += "\n" + question.Detail
			}
			for i, option := range question.Options {
				prompt += fmt.Sprintf("\n%d. %s %s", i+1, option.Label, option.Description)
			}
			if question.MultiSelect {
				prompt += "\n多选请用逗号分隔序号。"
			} else if len(question.Options) > 0 {
				prompt += "\n请填写选项序号。"
			}
			v, err := t.Ask(ctx, prompt, false, func(v string) bool { _, ok := chatAnswer(question, v); return ok })
			if err != nil {
				return result
			}
			answer, ok := chatAnswer(question, v)
			if !ok {
				return result
			}
			result.Answers = append(result.Answers, answer)
		}
	}
	return result
}
func chatAnswer(q alrt.Question, v string) (alrt.Answer, bool) {
	a := alrt.Answer{ID: q.ID}
	if len(q.Options) == 0 {
		a.Custom = strings.TrimSpace(v)
		return a, a.Custom != ""
	}
	for _, part := range strings.Split(strings.ReplaceAll(v, "，", ","), ",") {
		i, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || i < 1 || i > len(q.Options) {
			return a, false
		}
		label := q.Options[i-1].Label
		if slices.Contains(a.Selected, label) {
			return a, false
		}
		a.Selected = append(a.Selected, label)
	}
	return a, len(a.Selected) == 1 || q.MultiSelect
}
