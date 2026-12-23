package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func (a *App) dailyCardGrant(g TaskGrant, c board.Card) bool {
	return g.Plugin == dailyBrain && g.ReviewCard == c.ID && g.Bot != "" && g.Bot == c.Assignee &&
		c.Home == a.Identity.ID && !c.FromPeer && !c.Pending && c.Project == nil && !isOrgBot(c.Assignee) &&
		(c.WorkspaceID == "" || c.WorkspaceID == g.Workspace) && taskOf(dailyBrain, g.Session)
}

// The device can have more runtimes installed than this bot may use.
// Match Daily's runtime.providers and hands.executors filters. An empty
// hands list allows all ready providers. An unknown bot gets no snapshot.
func (a *App) dailyExecutors(bot string) ([]string, bool) {
	var allowed []string
	if bot != bots.IndexID {
		b, err := a.Bots.Get(bot)
		if err != nil || b.Home != a.Identity.ID {
			return nil, false
		}
		allowed = b.Hands.Executors
	}
	runtimes := a.runtimeProviders()
	var ready []string
	if runtimes.LocalEnabled {
		for _, p := range runtimes.Providers {
			if p.Ready && (len(allowed) == 0 || slices.Contains(allowed, p.Kind)) {
				ready = append(ready, p.Kind)
			}
		}
	}
	return ready, true
}

// Daily receives the worker's report on session idle. Until then the
// runtime can already be waiting for the owner. Include only live status
// in Index's non-persisted context, never the actual questions or commands.
func (a *App) dailyDispatchContext(bot string, raw json.RawMessage) json.RawMessage {
	var agent map[string]json.RawMessage
	if json.Unmarshal(raw, &agent) != nil || agent == nil || a.remote == nil {
		return raw
	}
	var existing string
	if val, ok := agent["context"]; ok && json.Unmarshal(val, &existing) != nil {
		return raw
	}
	var note strings.Builder
	note.WriteString("任务状态为运行中、记录为空时，仍可能在等待用户处理。提出切换执行器之前，用 orchestrator_read 查询 executors，仅推荐本次查到的选项。")
	if ready, ok := a.dailyExecutors(bot); ok {
		if len(ready) == 0 {
			note.WriteString("当前没有可供你在本机派单的执行器。")
		} else {
			fmt.Fprintf(&note, "你当前在本机可用的执行器为 %q。", ready)
		}
	}
	add := func(ws, rt, sid, kind string) {
		a.sessions.mu.Lock()
		if parent := a.sessions.parents[reviewKey{rt, sid}]; parent != "" {
			sid = parent
		}
		a.sessions.mu.Unlock()
		if !taskOf(dailyBrain, sid) {
			return
		}
		g, ok := a.grantFor(dailyBrain, sid)
		if !ok || g.Workspace != ws || g.Bot != bot || g.ReviewCard == "" {
			return
		}
		c, err := a.Board.Get(g.ReviewCard)
		if err != nil || !a.dailyCardGrant(g, c) || board.Terminal(c.State) {
			return
		}
		fmt.Fprintf(&note, "\n卡片 %q（assignment %q）的执行器正在等用户%s。请引导用户点击卡片上的「去处理」或打开「待处理」，无需停止或重派。", c.ID, strings.TrimPrefix(sid, TaskSessionID(dailyBrain, "")), kind)
	}
	approvals, questions := a.remote.pending()
	for _, p := range approvals {
		add(p.WorkspaceID, p.RuntimeID, p.Request.SessionID, "审批")
	}
	for _, p := range questions {
		add(p.WorkspaceID, p.RuntimeID, p.Request.SessionID, "回答问题")
	}
	ctx := note.String()
	if existing != "" {
		ctx = existing + "\n\n" + ctx
	}
	// Index limits agent.context to 24000 UTF-16 code units.
	if len(utf16.Encode([]rune(ctx))) > 24000 {
		return raw
	}
	agent["context"], _ = json.Marshal(ctx)
	out, _ := json.Marshal(agent)
	return out
}
