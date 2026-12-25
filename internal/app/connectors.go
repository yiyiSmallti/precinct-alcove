package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	active    sync.Map   // reviewKey -> connectors.Turn, only during the originating prompt
	reporting sync.Mutex // connectortasks.go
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

// connectorProfile names the runtimes of external chats.
const connectorProfile = "connector"

var (
	errConnectorTurn = errors.New("Bot 没有正常结束，请在 Alcove 检查 Bot 和模型设置")
	errConnectorCut  = errors.New("Bot 的运行时中途重启了，请重新发送这条消息")
)

// connectorTurn runs one turn for an external chat. What it returns as an
// error is shown in that chat, so the causes stay in the host's log.
func (a *App) connectorTurn(ctx context.Context, t connectors.Turn) (string, error) {
	text, err := a.connectorRun(ctx, t)
	if err != nil && ctx.Err() == nil {
		a.pluginLog("host", "warn", "external chat turn failed: "+err.Error())
		if errors.Is(err, errConnectorCut) {
			return "", errConnectorCut
		}
		return "", errConnectorTurn
	}
	return text, err
}

// chatBot is a bot as an external chat runs it.
type chatBot struct {
	persona string
	// steward marks Index's own external chats, the one place the house
	// persona runs beside bot_task.
	steward bool
	// context is what its brain also gets and only the owner may see: their
	// notes to the bot and the skills picked for it (botContext).
	context string
	dir     string // its own folder
	tools   []string
	skills  []Skill
	// brainOnly are the tools of its whitelist that only its brain has.
	brainOnly []string
}

// indexTools are what Index herself offers in an external chat: she looks
// and searches, and hands work that changes files or runs commands to her
// brain with bot_task.
var indexTools = []string{"read", "glob", "grep", "web_search", "web_fetch"}

// botToolNames are all tool names Index's runtime knows (precinct-index
// lib/tools.js, lib/web.js): it drops a name it does not know without a
// word. Other bots' whitelists are matched against these names.
var botToolNames = []string{"read", "glob", "grep", "write", "edit", "bash", "web_search", "web_fetch"}

// chatTools are the tools of the owner's chat with a bot of whitelist allowed
// on goos. Looking at files is every bot's, as in its main session; the
// runtime keeps the other bots' folders shut. Other bots run commands beside
// isolated bot memory on macOS only and refuse each one elsewhere.
func chatTools(allowed []string, goos string) (tools, brainOnly []string) {
	tools = []string{"ask_user_question"}
	covers := func(pattern, name string) bool {
		prefix, wild := strings.CutSuffix(pattern, "*")
		return pattern == name || wild && strings.HasPrefix(name, prefix)
	}
	const looking = 3 // the first of botToolNames
	for i, name := range botToolNames {
		if i >= looking && !slices.ContainsFunc(allowed, func(p string) bool { return covers(p, name) }) || name == "bash" && goos != "darwin" {
			continue
		}
		tools = append(tools, name)
	}
	for _, p := range allowed {
		if !slices.ContainsFunc(tools, func(name string) bool { return covers(p, name) }) {
			brainOnly = append(brainOnly, p)
		}
	}
	return tools, brainOnly
}

// ChatCommands reports whether a bot can run commands in an external chat on
// this device.
func ChatCommands() bool {
	tools, _ := chatTools(botToolNames, runtime.GOOS)
	return slices.Contains(tools, "bash")
}

func (a *App) chatBot(id string) (chatBot, error) {
	if id == bots.IndexID {
		soul, err := a.Personal.Soul()
		if err != nil {
			return chatBot{}, err
		}
		b := chatBot{persona: bots.Persona(soul.Text), steward: true, dir: filepath.Join(a.Layout.Root, "bot")}
		b.tools, b.brainOnly = chatTools(indexTools, runtime.GOOS)
		b.skills = a.chatSkills(b.dir, nil)
		return b, os.MkdirAll(b.dir, 0o700)
	}
	bot, ok := a.localBot(id)
	if !ok || !a.ConnectorBot(id) {
		return chatBot{}, errors.New("仅支持本机个人 Bot")
	}
	b := chatBot{persona: bot.Persona(), context: a.botContext(bot), dir: bot.Dir}
	b.tools, b.brainOnly = chatTools(bot.Tools, runtime.GOOS)
	b.skills = a.chatSkills(bot.Dir, bot.Skills)
	return b, nil
}

// chatSkills are the skills of the bot in dir: those it came with, those the
// owner gave it, and the shared ones its brain reads too. The first of a name
// wins.
func (a *App) chatSkills(dir string, declared []string) []Skill {
	var all []Skill
	for _, rel := range declared {
		if rel = filepath.FromSlash(rel); filepath.IsLocal(rel) {
			all = append(all, a.skillOf(skillRoot{}, filepath.Join(dir, rel), filepath.Base(rel), true, nil))
		}
	}
	roots := []string{filepath.Join(dir, "skills"), filepath.Join(dir, ".dsh", "skills")}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".agents", "skills"))
	}
	for _, root := range roots {
		all = append(all, a.readSkillRoot(skillRoot{dir: root}, nil)...)
	}
	var out []Skill
	for _, s := range all {
		file := filepath.Join(s.Dir, "SKILL.md")
		if !s.Enabled || !fileExists(file) || strings.EqualFold(readSkillFrontFields(file)["disable-model-invocation"], "true") ||
			slices.ContainsFunc(out, func(x Skill) bool { return x.Name == s.Name }) {
			continue
		}
		s.Description = chatClip(s.Description, 200)
		out = append(out, s)
	}
	return out[:min(len(out), 60)]
}

// prompt is the system prompt of a chat with the bot.
func (b chatBot) prompt(owner, brain bool) string {
	text := b.persona
	if owner {
		text += b.context
	} else {
		text += "\n发言的是允许加入的其他人，不是本人。每条消息开头注明了是谁。"
	}
	text += "\n这是聊天软件里的对话。直接用最终消息回复，不要包含密钥、私有文件或其他会话的内容。"
	if !owner {
		return text
	}
	text += "\n\n你的文件夹是 " + b.dir + "，相对路径从这里算。"
	if b.steward {
		text += "这个对话里不能改文件或运行命令。"
		if brain {
			text += "要动手的事用 " + chatTaskTool + " 交给本体，由它派给合适的 Bot 或执行者，写清目标和做到什么算完。"
		}
	} else {
		text += "改文件、运行命令和上网会先在聊天里请求批准。"
		if !slices.Contains(b.tools, "bash") {
			text += "这个对话里不能运行命令。"
		}
	}
	rest := ""
	if len(b.brainOnly) > 0 {
		rest = "（" + strings.Join(b.brainOnly, "、") + "）"
	}
	text += "\n你的长期记忆、待办、日程、看板、编码任务和沙盒" + rest + "在你的本体那里，这个对话不能直接用。"
	if brain {
		text += "需要它们时，用 " + chatTaskTool + " 把事情交给本体，结果会自动发回这个线程。"
	} else {
		text += "本体现在没有运行：需要它们时，要先在 Alcove 启用 Index 助手插件。"
	}
	text += "不要假装已经记住或做完。"
	if len(b.skills) > 0 {
		text += "\n\n## 技能\n和事情有关时，先用 read 读它的 SKILL.md 再照做：\n"
		for _, s := range b.skills {
			text += "- " + s.Name + "（" + filepath.Join(s.Dir, "SKILL.md") + "）：" + s.Description + "\n"
		}
	}
	return strings.TrimSpace(text)
}

// connectorLaunch is the runtime of bot's external chats. The owner's work in
// the bot's own folder, so its files and skills are at hand and the owner's
// setting about bot memory holds as it does for its brain. Other people's run
// in a process and a folder of their own inside it. Either way the sessions
// are kept apart from the brain's: what is said in the bot's conversation in
// Alcove must not turn up in a chat platform, nor the other way round.
func (a *App) connectorLaunch(ctx context.Context, id string, owner bool, dir string) (*alrt.Process, error) {
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{Plugin: dailyBrain, Profile: "daily", Cwd: dir})
	if holder, err := a.runtimeOwner("daily", dir, hooks); err != nil || holder != "" {
		return nil, errors.New("组织托管的 Bot 不可外接")
	}
	home := filepath.Join(dir, ".alcove-chats")
	if !owner {
		dir = filepath.Join(home, "members")
		home = filepath.Join(dir, ".alcove-index")
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	rc := runtimeCmd{kind: alrt.KindIndex, command: a.cfg.Node, args: []string{a.cfg.IndexBin, "--home", home}, botBrain: true}
	// Index's model choice is scoped to its personal inbox.
	if id == bots.IndexID {
		ctx = withStewardSoul(ctx)
	} else if model, ok := a.BotModelOf(id); ok {
		rc.botModel = &model
	}
	return a.launchWith(ctx, rc, connectorProfile, dir, nil, nil, "", true, "", "", false)
}

// whenFree calls launch until the runtime it needs is free to restart: the
// threads of a bot share one, and a new one (a plugin was updated, say) has to
// wait for the turns on the old.
func whenFree(ctx context.Context, launch func() (*alrt.Process, error)) (*alrt.Process, error) {
	for {
		p, err := launch()
		var busy *alrt.BusyRestart
		if !errors.As(err, &busy) && !errors.Is(err, alrt.ErrRestarted) {
			return p, err
		}
		for wait := true; wait; wait = busy != nil && len(busy.Occupants()) > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
}

// connectorRun runs the turn, again when the runtime was replaced before it
// took the message.
func (a *App) connectorRun(ctx context.Context, t connectors.Turn) (string, error) {
	st, err := a.Settings()
	if err != nil || st.Bots.Allow == "off" || a.cfg.Node == "" || a.cfg.IndexBin == "" {
		return "", errors.New("本机 Bot 不可用")
	}
	b, err := a.chatBot(t.Bot)
	if err != nil {
		return "", err
	}
	for {
		p, err := whenFree(ctx, func() (*alrt.Process, error) { return a.connectorLaunch(ctx, t.Bot, t.Owner, b.dir) })
		if err != nil {
			return "", err
		}
		text, err := a.connectorPrompt(ctx, p, b, t)
		if err == nil || ctx.Err() != nil {
			return text, err
		}
		if !errors.Is(err, alrt.ErrRestarted) {
			select {
			case <-p.Exited():
				return "", errors.Join(errConnectorCut, err)
			default:
				return "", err
			}
		}
	}
}

func (a *App) connectorPrompt(ctx context.Context, p *alrt.Process, b chatBot, t connectors.Turn) (string, error) {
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
	tools := []string{"ask_user_question"}
	agent := map[string]any{}
	if t.Owner {
		tools = b.tools
		if t.Mixed {
			tools = mixedTools(tools)
		}
		brain := a.Sidecars.HasBotsBrain()
		if brain {
			tools = append(slices.Clone(tools), chatTaskTool, chatAnswerTool)
		}
		system := b.prompt(true, brain)
		if t.Mixed {
			system += mixedNote
		}
		agent["systemPrompt"] = system
		if about := a.chatTaskContext(t); about != "" {
			agent["context"] = about
		}
	} else {
		who := t.Sender
		if t.Name != "" {
			who = t.Name + "，" + who
		}
		agent["systemPrompt"] = b.prompt(false, false)
		text = "［" + who + "］\n" + text
	}
	text = chatMaterial(t, text, chatFilesDir(filepath.Join(b.dir, ".alcove-chats"), t.Session), slices.Contains(tools, "read"))
	agent["tools"] = tools
	raw, _ := json.Marshal(agent)
	opts := alrt.PromptOptions{MessageID: t.MessageID, Agent: raw, PermissionMode: permission.Ask}
	if _, err := p.PromptWith(ctx, t.Session, []any{map[string]string{"type": "text", "text": text}}, opts); err != nil {
		return "", err
	}
	if err := p.Wait(ctx, t.Session); err != nil {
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
		p := connectors.Prompt{Title: "需要你审批（" + ap.ToolName + "）", Text: reason, Approval: true}
		switch {
		case ap.ToolName == chatTaskTool || ap.ToolName == chatAnswerTool:
			if p, ok = a.chatTaskApproval(ctx, rt, ap); !ok {
				return result
			}
		case strings.EqualFold(ap.ToolName, "write") || strings.EqualFold(ap.ToolName, "edit"):
			if p, ok = a.chatToolApproval(ctx, rt, ap); !ok {
				return result
			}
		}
		v, err := t.Ask(ctx, p)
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
