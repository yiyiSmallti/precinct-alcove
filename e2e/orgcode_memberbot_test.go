//go:build e2e

// A member's own bot taking the organisation's code Issues (Charter ADR
// 0012 design 8 with ADR 0011 C5), behind the organisation policy's switch
// alcove_bots.member_bots_take_code_issues, on the same real pieces as
// TestOrgCode: Alcove's core, the daily, cloister and pstack plugins, a real
// Cloister with its stand-in Gitea and a real Gatehouse. B makes a bot of
// their own, 阿桂, whose bot.json takes the Issues of repositories app*
// (orgIssues.repos) and which has a skill of its own. With the switch on,
// B's organisation Index lists 阿桂 as an executor with its patterns and
// gives it A's code Issue on acme/app; 阿桂's card runs its own executors in
// B's clone of acme/app on the organisation's gateway route; the push,
// the pull request and the rework go as they do for 编码（组织）.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - the switch does nothing: before it is on (and after it is off)
//     Alcove sends the daily plugin no repositories for 阿桂, the
//     organisation's Index lists no bot:agui, and an Issue goes to
//     编码（组织）; while it is on they are app* and the plan names 阿桂;
//   - the Index gives 阿桂 any Issue: once 阿桂 takes only gxqt*, an Issue
//     on acme/app goes to 编码（组织）, and Alcove refuses to make 阿桂 a
//     card of a repository its patterns do not match;
//   - 阿桂 is only a label and the coding bot does the work: the card is on
//     B's own board, assigned to 阿桂, none on the organisation's board, and
//     the executors' briefs carry 阿桂's persona and its skill;
//   - 阿桂's executors reach the model on B's own credential, or with
//     something of the organisation's: every request with 阿桂's brief went
//     through the gateway (captured in front of it) with the gateway token,
//     none bore B's personal key, an org_token, the plugin's refresh token
//     or B's git password, and the provider never saw one with B's key;
//   - the executors cannot read 阿桂's skill in the organisation worktree:
//     the lead reads the copy its brief names and gets the skill's marker;
//     reading the same skill in 阿桂's own folder is refused, so the
//     executor did run in the bot sandbox;
//   - 阿桂 hands the Issue on (to the coding bot): its card cannot be
//     reassigned and gets no child card;
//   - turning the switch off kills the running card or still lets new ones
//     in: after it is off Alcove refuses 阿桂 a new Issue card, and A's
//     request for changes still reaches the same card, which pushes the
//     rework to the same branch;
//   - 阿桂's passing implementation still waits for a reviewer before the
//     push (there is none since precinct-dovetail#159): its executors in
//     B's workspace are the lead's alone, and the briefs before the push
//     are the plan and the implementation;
//   - 主 Bot 代审 does nothing and a click starts the Ticket: nobody
//     clicks MEMBOT1's 开工; its card comes only after B's Index read the
//     plan (the row meanwhile not waiting on B) and passed it;
//   - the main bot starts a plan it is unsure of: MEMBOT2 and MEMBOT3 get
//     escalate, stay startable and wait for B's click;
//   - B is notified of one step several times (12-20: five notifications
//     when 阿桂 took an Issue, three when it opened the pull request), or of
//     one not at all: B's window in the background is told of MEMBOT1 once
//     each when it comes, when its pull request is open, when A asks for
//     changes and when the rework is pushed, each time by 阿桂;
//   - the conversation reaches Cloister without the Issue: 阿桂's lead
//     session is listed under it as code-owner (orgTaskLink → orgCardOf),
//     with no code-review beside it.
//
// e2e/org.sh starts the cloud with CLOISTER_E2E_GITEA=1 for this test.
// Writes e2e/report/org-code-memberbot.md.
package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// memberBotMarker, with the Issue's number, starts each Issue's title.
const memberBotMarker = "MEMBOT"

func TestOrgCodeMemberBot(t *testing.T) {
	cloud, pstackCheckout := orgCodeCloud(t)
	access, admin, projectAPI := cloud["CLOISTER_E2E_ACCESS"], cloud["CLOISTER_E2E_ADMIN"], cloud["CLOISTER_E2E_PROJECT"]
	repoName, appProject := cloud["CLOISTER_E2E_REPO"], cloud["CLOISTER_E2E_APP_PROJECT"]
	memberB := cloud["CLOISTER_E2E_MEMBER_ID"]
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "成员自己的 bot 接组织代码 Issue（组织策略开关）：开关与仓库决定谁接 → 阿桂的卡片 → 自己的执行者走组织网关、读得到自己的技能 → 推代次分支 → 开 PR → 关开关后返工照旧回到同一张卡片；不能改派、不能开子卡", file: "org-code-memberbot.md"}
	defer func() {
		deviceReport(r, work, fmt.Sprintf("%s/%s · %s · %s · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · %s", runtime.GOOS, runtime.GOARCH,
			filepath.Base(cloud["DOVETAIL_DAILY_TGZ"]), filepath.Base(cloud["DOVETAIL_CLOISTER_TGZ"]), time.Now().UTC().Format(time.RFC3339)), true)
	}()

	const botID, botName, helperID = "agui", "阿桂", "bangshou"
	stamp := fmt.Sprintf("%x", time.Now().UnixNano())
	personaMark, skillMark, personalKey := "AGUI-PERSONA-"+stamp, "AGUI-SKILL-"+stamp, "sk-e2e-memberbot-"+stamp
	planLine := "执行者：" + botName + "（bot:" + botID + "，接仓库 app* 的代码 Issue）"

	var a *app.App
	var wsID, botDir string
	var mu sync.Mutex
	// What the organisation's Index saw of its executors when it routed
	// each Issue, what it expects to see, the triggers it routed, and what
	// 阿桂's executors read and were briefed.
	seen := map[string]string{}
	expect := map[string]func(executors string) bool{}
	routed := map[string]bool{}
	var skillReads, ownReads, aguiBriefs, allBriefs []string

	// 阿桂's worktree in B's clone: its executors' tasks are its hand's.
	worktreeDir := func() string {
		if a == nil || wsID == "" {
			return ""
		}
		list, _ := a.Tasks.List(wsID)
		for _, task := range list {
			if task.Worktree != nil && task.Worktree.Path != "" && strings.HasSuffix(task.Source, ":"+botID) {
				return task.Worktree.Path
			}
		}
		return ""
	}
	greet := func(text string) {
		wt := worktreeDir()
		if wt == "" {
			t.Logf("model: no worktree of %s to edit", botID)
			return
		}
		os.WriteFile(filepath.Join(wt, "greet.go"), []byte("package app\n\n// Greet says hello.\nfunc Greet() string { return \""+text+"\" }\n"), 0o644)
	}
	pass := func(stage, what string) string {
		return "阶段：" + stage + " · 结论：PASS\n改了什么：" + what + "\n证据：go test ./... 通过"
	}
	userTexts := func(msgs []fakeopenai.Message) (first, last string, lastAt int) {
		lastAt = -1
		for i, m := range msgs {
			if m.Role != "user" {
				continue
			}
			text := strings.Join(m.Texts, "\n")
			if first == "" {
				first = text
			}
			if isBrief(text) {
				last, lastAt = text, i
			}
		}
		return first, last, lastAt
	}
	toolResults := func(msgs []fakeopenai.Message, after int) []string {
		var out []string
		for _, m := range msgs[after+1:] {
			if m.Role == "tool" {
				out = append(out, strings.Join(m.Texts, "\n"))
			}
		}
		return out
	}

	provider, err := fakeopenai.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()
	// 主 Bot 代审 is on (the default): B's Index reads each plan waiting for
	// 开工. It passes MEMBOT1's once the test has seen that plan wait on the
	// bot, not on B, and is unsure of the others, which then wait for B.
	const startReview = "代成员确认组织 Issue 的执行方案"
	releaseStart := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseStart) })
	defer release()
	startReviews := map[string]string{} // marker -> the main bot's decision
	reviewStart := func(msgs []fakeopenai.Message) (string, bool) {
		system, body := "", ""
		for _, m := range msgs {
			switch m.Role {
			case "system":
				system += strings.Join(m.Texts, "\n")
			case "user":
				body += strings.Join(m.Texts, "\n")
			}
		}
		if !strings.Contains(system, startReview) {
			return "", false
		}
		decision := `{"decision":"escalate"}`
		if strings.Contains(body, memberBotMarker+"1") {
			select {
			case <-releaseStart:
				decision = `{"decision":"allow"}`
			case <-time.After(2 * time.Minute):
			}
		}
		mu.Lock()
		for _, n := range []string{"1", "2", "3"} {
			if strings.Contains(body, memberBotMarker+n) {
				startReviews[memberBotMarker+n] = decision
			}
		}
		mu.Unlock()
		return decision, true
	}
	// The executors: 阿桂's lead plans, implements and takes the rework A
	// asks for on the pull request. The Issues that only show who takes
	// them stop at once, touching nothing.
	provider.Answer = func(msgs []fakeopenai.Message) (string, bool) {
		if decision, ok := reviewStart(msgs); ok {
			return decision, true
		}
		first, last, _ := userTexts(msgs)
		if !isBrief(first) || !isBrief(last) {
			return "好", true
		}
		mu.Lock()
		allBriefs = append(allBriefs, last)
		if strings.Contains(last, "bot-skills/"+botID) {
			aguiBriefs = append(aguiBriefs, last)
		}
		mu.Unlock()
		switch {
		case strings.Contains(last, memberBotMarker+"2") || strings.Contains(last, memberBotMarker+"3"):
			return "阶段：计划 · 结论：BLOCKED\n这个 Issue 只看谁接", true
		case strings.Contains(last, "你好，世界"):
			greet("你好，世界")
			return pass("跟进", "按评审意见把问候改成「你好，世界」"), true
		case strings.Contains(last, "/poteto-mode"):
			return "阶段：计划\n目标：Greet 说你好\nplaybook：feature\n检查：go test\n完成条件：Greet() == \"你好\"", true
		case strings.Contains(last, "阶段：实现与自检"):
			greet("你好")
			return pass("实现与自检", "Greet 说你好"), true
		}
		return "阶段：未知 · 结论：BLOCKED", true
	}
	skillPath := regexp.MustCompile("`(/[^`\\n]+/bot-skills/" + botID + "/[^`\\n]+/SKILL\\.md)`")
	markerRe := regexp.MustCompile(memberBotMarker + `\d`)
	ticketRe := regexp.MustCompile(`tkt_[A-Za-z0-9_-]+`)
	readExecutors := &fakeopenai.ToolCall{Name: "orchestrator_read", Args: map[string]any{"resource": "executors"}}
	provider.Turn = func(msgs []fakeopenai.Message) *fakeopenai.ToolCall {
		if first, _, at := userTexts(msgs); isBrief(first) {
			// An executor briefed with 阿桂's skills reads the copy its brief
			// names, then the same skill in 阿桂's own folder.
			path := skillPath.FindStringSubmatch(strings.Join(msgs[at].Texts, "\n"))
			if path == nil {
				return nil
			}
			results := toolResults(msgs, at)
			switch len(results) {
			case 0:
				return &fakeopenai.ToolCall{Name: "read", Args: map[string]any{"file_path": path[1]}}
			case 1:
				mu.Lock()
				skillReads = append(skillReads, results[0])
				mu.Unlock()
				return &fakeopenai.ToolCall{Name: "read", Args: map[string]any{"file_path": filepath.Join(botDir, "skills", "app-dev", "SKILL.md")}}
			case 2:
				mu.Lock()
				ownReads = append(ownReads, results[1])
				mu.Unlock()
			}
			return nil
		}
		// The organisation's Index: it reads its executors, then accepts the
		// Issue for 编码（组织） ("code"); the engine gives it to the
		// executor whose repositories match. A review that comes as a card
		// of its own goes to the Issue's ticket.
		at, id, text := -1, "", ""
		for i, m := range msgs {
			for _, p := range m.Texts {
				if card, ok := candidateCard(p); m.Role == "user" && ok {
					at, id, text = i, card.TriggerID, card.Text
				}
			}
		}
		if at < 0 {
			return nil
		}
		mu.Lock()
		done := routed[id]
		mu.Unlock()
		if done {
			return nil
		}
		if strings.Contains(text, "你好，世界") {
			ticket := ""
			for _, m := range msgs {
				for _, p := range m.Texts {
					if x := ticketRe.FindString(p); x != "" {
						ticket = x
					}
				}
			}
			if ticket == "" {
				return nil
			}
			mu.Lock()
			routed[id] = true
			mu.Unlock()
			return &fakeopenai.ToolCall{Name: "orchestrator_route", Args: map[string]any{"decisions": []any{map[string]any{
				"kind": "attach", "trigger_id": id, "ticket_id": ticket}}}}
		}
		marker := markerRe.FindString(strings.Join(msgs[at].Texts, "\n"))
		if marker == "" {
			return nil
		}
		results := toolResults(msgs, at)
		if len(results) == 0 {
			return readExecutors
		}
		// The plugin tells the Index its executors a moment after Alcove's
		// bot list changed: read again until they are as this Issue expects.
		last := results[len(results)-1]
		mu.Lock()
		want := expect[marker]
		mu.Unlock()
		if want != nil && !want(last) && len(results) < 20 {
			time.Sleep(250 * time.Millisecond)
			return readExecutors
		}
		mu.Lock()
		routed[id], seen[marker] = true, last
		mu.Unlock()
		return &fakeopenai.ToolCall{Name: "orchestrator_route", Args: map[string]any{"decisions": []any{map[string]any{
			"kind": "accept", "trigger_id": id, "title": marker + " 让 Greet 说你好", "acknowledgement": "接了：让 Greet 说你好",
			"plan": orgCodePlan, "worktree_name": "greet-" + strings.ToLower(marker), "executor": "code"}}}}
	}

	rig, ok := startOrgCode(t, r, work, cloud, pstackCheckout, provider)
	defer rig.close(t)
	if !ok {
		return
	}
	a, wsID = rig.a, rig.wsID
	creator := func() string { return rig.creator(t) }
	home := a.Identity.ID
	window := openNoticeWindow(a, rig.view)

	// B's own model credential, for the bots' brains: never for an
	// organisation Issue's executors.
	cred, err := a.Creds.Add("假模型", "deepseek-official", provider.URL, personalKey, "")
	if err == nil {
		var st app.Settings
		if st, err = a.Settings(); err == nil {
			st.DefaultCredential = cred.ID
			err = a.SaveSettings(st)
		}
	}
	// 阿桂, B's own, with a skill and a persona that its executors' briefs
	// should carry; and another bot of B's to try to hand the Issue to.
	aguiDef := bots.Def{ID: botID, Name: botName, Version: 1, Source: bots.SourceSelf, Home: home,
		Brain:     bots.Brain{Runtime: "index", Credential: "default", Model: "default"},
		Triggers:  []bots.Trigger{{Kind: "chat"}, {Kind: "card"}},
		Hands:     bots.Hands{Executors: []string{"codex"}, Devices: "home", Workspaces: "ask", Concurrency: 1},
		OrgIssues: &bots.OrgIssues{Repos: []string{"app*"}}}
	aguiSoul := "---\nname: " + botName + "\n---\n你是阿桂，写 acme 的应用。" + personaMark
	var b bots.Bot
	if err == nil {
		b, err = a.PutBot(aguiDef, aguiSoul)
	}
	if err == nil {
		botDir = b.Dir
		skill := filepath.Join(botDir, "skills", "app-dev")
		if err = os.MkdirAll(skill, 0o755); err == nil {
			err = os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: app-dev\ndescription: acme 应用的写法\n---\n改 acme 应用先读这里。"+skillMark+"\n"), 0o644)
		}
	}
	if err == nil {
		_, err = a.PutBot(bots.Def{ID: helperID, Name: "帮手", Version: 1, Source: bots.SourceSelf, Home: home,
			Triggers: []bots.Trigger{{Kind: "chat"}, {Kind: "card"}}, Hands: bots.Hands{Executors: []string{"codex"}, Devices: "home"}}, "---\nname: 帮手\n---\n你是帮手。")
	}
	botRepos := func() ([]string, bool) {
		list, _ := a.BotInfos()
		for _, info := range list {
			if info.ID == botID {
				return info.OrgIssueRepos, true
			}
		}
		return nil, false
	}
	listed := func(want []string, on bool) func() bool {
		return func() bool {
			repos, ok := botRepos()
			p, pok := a.BotProfile(botID)
			return ok && slices.Equal(repos, want) && pok && p.OrgIssuesOn == on
		}
	}
	if err == nil {
		err = waitFor(listed(nil, false), 20*time.Second)
	}
	prof, _ := a.BotProfile(botID)
	repos, _ := botRepos()
	if err == nil && !slices.Equal(prof.OrgIssues, []string{"app*"}) {
		err = fmt.Errorf("阿桂's profile shows orgIssues %v, want [app*]", prof.OrgIssues)
	}
	r.step("B 自建 bot 阿桂：bot.json 写着接 app* 仓库的组织代码 Issue，带一个自己的技能；组织策略的开关没开：Alcove 发给插件的 bot 列表里阿桂没有可接仓库，资料卡写着策略没开", err,
		fmt.Sprintf("列表里的可接仓库 %v；资料卡 %v（开着：%t）", repos, prof.OrgIssues, prof.OrgIssuesOn))
	if err != nil {
		return
	}

	// The organisation's switch: the served edition layer of Cloister's policy.
	setSwitch := func(on bool) error {
		var layers []struct {
			Level  string         `json:"level"`
			Target string         `json:"target"`
			Rules  map[string]any `json:"rules"`
		}
		if _, err := adminCall(http.MethodGet, access+"/v1/admin/policy/layers", admin, nil, &layers); err != nil {
			return err
		}
		for _, l := range layers {
			if l.Level != "edition" {
				continue
			}
			rules := l.Rules
			if rules == nil {
				rules = map[string]any{}
			}
			ab, _ := rules["alcove_bots"].(map[string]any)
			if ab == nil {
				ab = map[string]any{}
			}
			ab["member_bots_take_code_issues"] = on
			rules["alcove_bots"] = ab
			_, err := adminCall(http.MethodPut, access+"/v1/admin/policy/layers/edition/"+url.PathEscape(l.Target), admin, map[string]any{"rules": rules}, nil)
			return err
		}
		return errors.New("Cloister serves no edition layer")
	}
	err = setSwitch(true)
	if err == nil {
		err = waitFor(listed([]string{"app*"}, true), 60*time.Second)
	}
	repos, _ = botRepos()
	r.step("管理员在组织策略里打开 alcove_bots.member_bots_take_code_issues：策略同步到 B 的设备，Alcove 发给插件的列表里阿桂带上 app*，资料卡写着可接", err, fmt.Sprintf("%v", repos))
	if err != nil {
		return
	}

	// An Issue of A's for B, and how it goes.
	issuePath := func(id string) string { return fmt.Sprintf("%s/v1/projects/%s/issues/%s", projectAPI, appProject, id) }
	newIssue := func(marker string) (string, error) {
		var made struct {
			ID string `json:"id"`
		}
		_, err := adminCall(http.MethodPost, fmt.Sprintf("%s/v1/projects/%s/issues", projectAPI, appProject), creator(), map[string]any{
			"title": marker + " 让 Greet 说你好", "body": marker + "：Greet() 返回 \"你好\"", "assignee": memberB, "kind": "code", "repo": repoName, "review": true}, &made)
		if err == nil && made.ID == "" {
			err = errors.New("the Issue came back without an id")
		}
		return made.ID, err
	}
	issueOf := func(id string) orgIssueView {
		var v orgIssueView
		adminCall(http.MethodGet, issuePath(id), creator(), nil, &v)
		return v
	}
	// plan is the Issue's plan for review: in 阿桂's conversation when 阿桂
	// takes the Issue (daily alpha.48 posts an owned Issue's notices to its
	// bot), in the Index's inbox when org:code does.
	plan := func(marker string) (title, text string, actions []string, ok bool) {
		var items []map[string]any
		if conv, err := a.BotConversation("", botID); err == nil {
			for _, m := range conv.Messages {
				var card map[string]any
				if json.Unmarshal(m.Card, &card) == nil && card != nil {
					items = append(items, map[string]any{"text": m.Text, "card": card})
				}
			}
		}
		rig.view.mu.Lock()
		for _, it := range rig.view.items {
			items = append(items, it)
		}
		rig.view.mu.Unlock()
		for _, it := range items {
			title, text, actions := inboxCard(it)
			if strings.Contains(title, "Issue 方案") && strings.Contains(text, marker) {
				return title, text, actions, true
			}
		}
		return "", "", nil, false
	}
	rowOf := func(marker string) (app.PanelTask, bool) {
		for _, p := range a.PanelTasks() {
			if p.Plugin == dailyPlugin && p.ParentID == "" && strings.Contains(p.Title, marker) {
				return p, true
			}
		}
		return app.PanelTask{}, false
	}
	startable := func(marker string) func() bool {
		return func() bool {
			row, ok := rowOf(marker)
			return ok && slices.ContainsFunc(row.Actions, func(act sidecar.PanelAction) bool { return act.ID == "start" })
		}
	}
	// askedB is whether B was ever shown MEMBOT1 waiting on B's 开工, as the
	// shell reads the panel (taskWaitsForChoice) on every change, in a
	// goroutine of its own: while B's Index reads the plan, and once it has
	// started it, B has nothing to click and hears nothing (Alcove 0.1.214
	// showed 等你确认开工 for a moment before the review began).
	// askedOnCard is the same for 阿桂's card of MEMBOT1, from the card on to
	// the organisation's review of its pull request: that review is the
	// organisation's (评审中 on 连廊), not something B decides in Alcove.
	var askedB, watchB, askedOnCard atomic.Bool
	var watchCard atomic.Value // the card's id while it is watched
	watchCard.Store("")
	waitsOnB := func(row app.PanelTask) bool {
		return !row.Offline && !row.Restored && !row.BotReviewing && len(row.Actions) > 0 && (row.State == board.Waiting || row.State == board.AwaitingStart)
	}
	a.OnPanelTasks = func() {
		window.shell.PanelTasksChanged()
		if !watchB.Load() && watchCard.Load().(string) == "" {
			return
		}
		go func() {
			if row, ok := rowOf(memberBotMarker + "1"); ok && watchB.Load() && waitsOnB(row) && startable(memberBotMarker+"1")() {
				askedB.Store(true)
			}
			if id := watchCard.Load().(string); id != "" {
				for _, row := range a.PanelTasks() {
					if row.Plugin == app.BoardPlugin && row.ID == id && waitsOnB(row) && watchCard.Load().(string) == id {
						askedOnCard.Store(true)
					}
				}
			}
		}()
	}
	// cardsOf are the Issue's cards on a board.
	cardsOf := func(s *board.Store, issueID string) []board.Card {
		list, _ := s.List()
		var out []board.Card
		for _, c := range list {
			if c.Project != nil && c.Project.IssueID == issueID {
				out = append(out, c)
			}
		}
		return out
	}
	// takes routes an Issue to its plan for review, B's 待确认 row and
	// the plan in the organisation chat; the Index read its executors as
	// want says before it routed.
	takes := func(marker string, want func(string) bool) (issueID, planText string, err error) {
		mu.Lock()
		expect[marker] = want
		mu.Unlock()
		if issueID, err = newIssue(marker); err != nil {
			return "", "", err
		}
		if err = waitFor(startable(marker), 3*time.Minute); err != nil {
			return issueID, "", err
		}
		var title string
		var actions []string
		err = waitFor(func() bool {
			var ok bool
			title, planText, actions, ok = plan(marker)
			return ok && strings.Contains(title, "待审核") && strings.Contains(planText, orgCodePlan) && slices.Contains(actions, "通过并开工")
		}, 60*time.Second)
		if err != nil {
			return issueID, planText, fmt.Errorf("%w; plan %q %q %v", err, title, planText, actions)
		}
		mu.Lock()
		executors := seen[marker]
		mu.Unlock()
		if !want(executors) {
			return issueID, planText, fmt.Errorf("the Index routed with executors %s", executors)
		}
		return issueID, planText, nil
	}
	start := func(marker string) error {
		row, ok := rowOf(marker)
		if !ok {
			return fmt.Errorf("no panel row for %s", marker)
		}
		return a.EditPanelTask(ctx, dailyPlugin, row.ID, map[string]any{"action": "start"})
	}
	withBot := func(patterns string) func(string) bool {
		return func(executors string) bool {
			return strings.Contains(executors, `"bot:`+botID+`"`) && strings.Contains(executors, patterns)
		}
	}

	// toldOnce is a step of MEMBOT1 over: B's window told the system of it
	// once, as 阿桂's.
	toldOnce := func(node string, told []string) {
		var err error
		if len(told) != 1 {
			err = fmt.Errorf("B was notified %d times, want once", len(told))
		} else if !strings.HasPrefix(told[0], "["+botName+" · "+memberBotMarker+"1") {
			err = errors.New("the notification is not 阿桂's")
		}
		r.step("系统通知 · "+node+"：只弹一条，由阿桂发", err, fmt.Sprintf("%d 条：%s", len(told), strings.Join(told, "；")))
	}

	// MEMBOT1 on acme/app with the switch on: 阿桂 takes it.
	window.take(t)
	watchB.Store(true)
	issueID, planText, err := takes(memberBotMarker+"1", withBot(`"app*"`))
	if err == nil && !strings.Contains(planText, planLine) {
		err = fmt.Errorf("the plan does not name 阿桂: %q", planText)
	}
	if err == nil {
		err = waitFor(func() bool { return issueOf(issueID).Issue.State == "awaiting" }, 60*time.Second)
	}
	mu.Lock()
	executors1 := seen[memberBotMarker+"1"]
	mu.Unlock()
	r.step("A 建 acme/app 的代码类 Issue 派给 B：组织的 Index 的执行者里有 bot:agui（接 app*），方案写明执行者是阿桂，面板上待确认，连廊上方案待审核、Issue 为 awaiting", err,
		fmt.Sprintf("Issue %s；执行者 %s；方案 %q", issueID, executors1, lineWith(planText, "执行者：")))
	if err != nil {
		return
	}
	branch := "issue-" + issueID

	startedAt := len(giteaRequests(t, cloud["CLOISTER_E2E_GITEA"]))
	// Nobody clicks 开工: B's Index reads the plan (the row does not wait on
	// B meanwhile), passes it, and starts the Ticket for B.
	err = waitFor(func() bool {
		row, ok := rowOf(memberBotMarker + "1")
		return ok && row.BotReviewing
	}, 60*time.Second)
	release()
	var card board.Card
	if err == nil {
		err = waitFor(func() bool {
			if cs := cardsOf(a.Board, issueID); len(cs) == 1 {
				card = cs[0]
				return true
			}
			return false
		}, 2*time.Minute)
	}
	watchB.Store(false)
	mu.Lock()
	decision1 := startReviews[memberBotMarker+"1"]
	mu.Unlock()
	switch {
	case err != nil:
	case decision1 != `{"decision":"allow"}`:
		err = fmt.Errorf("the card came without B's Index passing the plan (%q)", decision1)
	case askedB.Load():
		err = fmt.Errorf("B was shown MEMBOT1 waiting for 开工 while B's Index had it")
	case card.Assignee != botID || card.WorkspaceID != wsID || card.Origin != "org:index":
		err = fmt.Errorf("the card is %+v, want it for %s from org:index in workspace %s", card, botID, wsID)
	case len(cardsOf(a.OrgBoard, issueID)) > 0:
		err = fmt.Errorf("the organisation's board holds %+v for the Issue too", cardsOf(a.OrgBoard, issueID))
	}
	watchCard.Store(card.ID)
	r.step("没人点开工：B 的主 Bot 审过方案代 B 开工（审的时候和开工后都不算等 B，B 收不到「等你确认开工」）；卡片在 B 自己的看板上、交给阿桂（来自组织的 Index），放在 acme/app 的工作区；组织的看板上没有这个 Issue 的卡片", err,
		fmt.Sprintf("%s %s %s %s", card.ID, card.Assignee, card.WorkspaceID, card.State))
	if err != nil {
		return
	}

	// 阿桂 cannot hand the Issue on, and Alcove gives it no card of a
	// repository it does not take.
	var refusals []string
	refused := func(what, want string, err error) error {
		if err == nil {
			return fmt.Errorf("%s was not refused", what)
		}
		refusals = append(refusals, what+"："+err.Error())
		if !strings.Contains(err.Error(), want) {
			return fmt.Errorf("%s was refused for another reason: %v", what, err)
		}
		return nil
	}
	_, aerr := a.CardAction(ctx, mesh.CardUpdateRequest{ID: card.ID, Action: "assign", Assignee: helperID, Force: true})
	err = refused("改派给帮手", "不能改派", aerr)
	if err == nil {
		_, cerr := a.CreateCard(ctx, app.CardInput{Title: "子卡：帮我写一半", Assignee: helperID, ParentID: card.ID})
		err = refused("开子卡给帮手", "不能再派子卡片", cerr)
	}
	if err == nil {
		_, oerr := a.CreateOrgCard(ctx, app.CardInput{Title: "别的仓库", Assignee: botID,
			Project: &board.Project{ProjectID: appProject, IssueID: "x-" + stamp, Repo: "acme/other"}})
		err = refused("给阿桂建 acme/other 的组织 Issue 卡片", "组织 Issue 的卡片要交给", oerr)
	}
	if cs := cardsOf(a.Board, issueID); err == nil && (len(cs) != 1 || cs[0].Assignee != botID) {
		err = fmt.Errorf("after the refusals the Issue's cards are %+v", cs)
	}
	r.step("阿桂的这张卡片不能改派、不能开子卡；Alcove 也不给阿桂建它不接的仓库（acme/other）的卡片", err, strings.Join(refusals, "；"))
	if err != nil {
		return
	}

	// The lead, briefed with 阿桂's persona and skills, reads the skill in
	// the bot sandbox as its first plan turn.
	var reads, own, briefs []string
	err = waitFor(func() bool {
		mu.Lock()
		defer mu.Unlock()
		reads, own, briefs = slices.Clone(skillReads), slices.Clone(ownReads), slices.Clone(aguiBriefs)
		return len(own) > 0 && len(briefs) > 0
	}, 3*time.Minute)
	switch {
	case err != nil:
		err = fmt.Errorf("%w: %d briefs with 阿桂's skills, %d reads of the copy, %d of its own folder", err, len(briefs), len(reads), len(own))
	case len(briefs) == 0:
		err = errors.New("no executor brief carried 阿桂's skills")
	case !slices.ContainsFunc(briefs, func(s string) bool { return strings.Contains(s, personaMark) && strings.Contains(s, "/poteto-mode") }):
		err = errors.New("the lead's /poteto-mode brief did not carry 阿桂's persona")
	case !slices.ContainsFunc(reads, func(s string) bool { return strings.Contains(s, skillMark) }):
		err = fmt.Errorf("no executor read 阿桂's skill: %q", reads)
	case len(own) == 0:
		err = errors.New("no executor tried 阿桂's own folder")
	case slices.ContainsFunc(own, func(s string) bool { return strings.Contains(s, skillMark) }):
		err = fmt.Errorf("an executor read 阿桂's own folder, so it ran outside the bot sandbox: %q", own)
	}
	firstRead, firstOwn := "", ""
	if len(reads) > 0 {
		firstRead = reads[0]
	}
	if len(own) > 0 {
		firstOwn = own[0]
	}
	r.step("阿桂的执行者的简报带着阿桂的设定和技能清单；在组织工作区的 worktree 里、bot 沙盒下读得到技能的副本（bot-skills/agui），读阿桂自己文件夹里的原件被沙盒挡住", err,
		fmt.Sprintf("带技能的简报 %d 份；读副本 %d 次，第一次：%.160q；读原件 %d 次，第一次：%.160q", len(briefs), len(reads), firstRead, len(own), firstOwn))
	if err != nil {
		return
	}

	// The push: issue-<id>, B's git.
	var head1, lastShow string
	err = waitFor(func() bool {
		out, gerr := rig.remoteGit("show", "refs/heads/"+branch+":greet.go")
		if gerr == nil && strings.Contains(out, `"你好"`) {
			head1, _ = rig.remoteGit("rev-parse", "refs/heads/"+branch)
			return true
		}
		lastShow = out
		if gerr != nil {
			lastShow = gerr.Error()
		}
		return false
	}, 6*time.Minute)
	if err != nil {
		err = fmt.Errorf("%w; last git show: %s", err, lastShow)
	}
	var receive []string
	if err == nil {
		receive, err = rig.pushes(t, startedAt)
	}
	// Straight from the lead's pass to the push, as for 编码（组织）.
	mu.Lock()
	stages := briefStages(allBriefs)
	mu.Unlock()
	if err == nil && strings.Join(stages, "→") != "计划→实现与自检" {
		err = fmt.Errorf("the briefs before the push asked for %v, want the plan and the implementation alone", stages)
	}
	executors, eerr := codeExecutors(a, wsID)
	if err == nil {
		err = eerr
	}
	r.step("阿桂的执行者计划 → 实现与自检通过后直接推到 "+branch+"（推之前只收到计划和实现两份简报，没有独立审查，编码任务只有主理一个执行者）：cloister 插件用 B 的 Gitea 令牌推，收下的推送认证身份都是 B 的账号、带的是令牌", err,
		fmt.Sprintf("head %s；简报 %s；执行者 %v；%s", head1, strings.Join(stages, "→"), executors, strings.Join(receive, "；")))
	if err != nil {
		return
	}

	// The executors' model traffic: the organisation's gateway, never B's key.
	aguiExecutor := func(body string) bool {
		return strings.Contains(body, "bot-skills/"+botID) && (strings.Contains(body, "/poteto-mode") || strings.Contains(body, "阶段："))
	}
	n, tokens, err := rig.gatewayOnly(aguiExecutor, personalKey)
	direct := 0
	auths := provider.Authorizations()
	for i, body := range provider.Bodies() {
		if i < len(auths) && aguiExecutor(body) && strings.Contains(auths[i], personalKey) {
			direct++
		}
	}
	if err == nil && direct > 0 {
		err = fmt.Errorf("%d of 阿桂's executor requests reached the provider with B's own key", direct)
	}
	r.step("抓包：阿桂的执行者发到模型的请求都经组织网关、只带网关令牌；没有 B 自己的模型密钥、组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌，模型那头也没收到带 B 密钥的执行者请求", err,
		fmt.Sprintf("执行者请求 %d 个，令牌 %d 种", n, tokens))
	if err != nil {
		return
	}

	// The plugin opened the pull request as B once it pushed; the Ticket's
	// delivery is that pull request.
	var delivered string
	err = waitFor(func() bool {
		row, _ := rowOf(memberBotMarker + "1")
		if row.Deliverable != nil && strings.Contains(row.Deliverable.URL, "/pulls/") {
			delivered = row.Deliverable.URL
			return true
		}
		return false
	}, 90*time.Second)
	var pull giteaPull
	var pullCalls string
	if err == nil {
		pull, pullCalls, err = rig.pluginPull(t, startedAt, branch, issueID)
	}
	if err == nil && delivered != pull.HTMLURL {
		err = fmt.Errorf("the panel's delivery is %s, want the pull request %s", delivered, pull.HTMLURL)
	}
	decisions := func() []map[string]any {
		var out []map[string]any
		b, _ := os.ReadFile(filepath.Join(rig.cfg.DataDir, "logs", "decisions.jsonl"))
		for _, line := range strings.Split(string(b), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil && m["kind"] == "code.publish" && m["issue"] == issueID {
				out = append(out, m)
			}
		}
		return out
	}
	if ds := decisions(); err == nil && (len(ds) != 1 || ds[0]["outcome"] != "pushed" || ds[0]["sessionId"] == nil || ds[0]["remoteBranch"] != branch) {
		err = fmt.Errorf("decisions.jsonl holds %v for the Issue", ds)
	}
	// 阿桂's card waits on the organisation's review: off 等你, under way.
	var inReview board.Card
	if err == nil {
		err = waitFor(func() bool {
			if cs := cardsOf(a.Board, issueID); len(cs) == 1 && cs[0].State == board.Waiting && cs[0].Review {
				inReview = cs[0]
				return true
			}
			return false
		}, 90*time.Second)
	}
	watchCard.Store("")
	if err == nil {
		row, ok := app.PanelTask{}, false
		for _, p := range a.PanelTasks() {
			if p.Plugin == app.BoardPlugin && p.ID == inReview.ID {
				row, ok = p, true
			}
		}
		switch {
		case inReview.Column() != board.ColDoing:
			err = fmt.Errorf("阿桂's card under review is in column %s", inReview.Column())
		case !ok || waitsOnB(row):
			err = fmt.Errorf("阿桂's card under review is on the panel as %+v", row)
		case askedOnCard.Load():
			err = fmt.Errorf("B was shown 阿桂's card waiting on B before or at the review")
		}
	}
	r.step("cloister 插件推完就用 B 的 Gitea 令牌开了 PR（作者是 B、进 main、只有这一个，PR 接口只收到 B 的一次 POST）；组织的 Index 的 Ticket 收到交付：面板上就是这个 PR；decisions.jsonl 记下这次推送；阿桂的卡片等组织评审：在进行中、不算等 B，B 收不到「等你做个决定」", err,
		fmt.Sprintf("PR #%d %s（作者 %s）；%s；卡片 %s review=%v", pull.Number, pull.HTMLURL, pull.User.Login, pullCalls, inReview.State, inReview.Review))
	if err != nil {
		return
	}

	// Cloister claims the plugin's pull request by its branch.
	var first orgIssueView
	err = waitFor(func() bool {
		first = issueOf(issueID)
		return len(first.Deliveries) == 1 && first.Issue.State == "review"
	}, 60*time.Second)
	if err == nil && (first.Deliveries[0].Reference.PR != pull.Number || first.Deliveries[0].Reference.SHA != head1) {
		err = fmt.Errorf("delivery round 1 is %+v, want PR %d at %s", first.Deliveries[0], pull.Number, head1)
	}
	r.step("连廊按分支认领插件开的 PR：第 1 轮交付单，Issue 进入评审", err, fmt.Sprintf("PR #%d %s", pull.Number, pull.HTMLURL))
	if err != nil {
		return
	}
	// The scripted model is quick: the two steps may be seconds apart, so
	// they are told apart by what they say.
	var took, opened []string
	for _, n := range window.take(t) {
		if strings.Contains(n, "PR") || strings.Contains(n, "请评审") {
			opened = append(opened, n)
		} else {
			took = append(took, n)
		}
	}
	toldOnce("接单", took)
	toldOnce("PR 开好", opened)
	ticket := first.Issue.TicketID

	// The organisation turns the switch off while 阿桂's card waits for the review.
	err = setSwitch(false)
	if err == nil {
		err = waitFor(listed(nil, false), 60*time.Second)
	}
	if err == nil {
		_, oerr := a.CreateOrgCard(ctx, app.CardInput{Title: "开关关了", Assignee: botID,
			Project: &board.Project{ProjectID: appProject, IssueID: "y-" + stamp, Repo: repoName}})
		err = refused("关开关后给阿桂建 "+repoName+" 的组织 Issue 卡片", "组织 Issue 的卡片要交给", oerr)
	}
	cur, _ := a.Board.Get(card.ID)
	if err == nil && board.Terminal(cur.State) {
		err = fmt.Errorf("阿桂's card ended when the switch went off: %s", cur.State)
	}
	r.step("组织关掉开关：列表里阿桂不再带可接仓库，Alcove 不再给阿桂建组织 Issue 卡片；正在等评审的那张卡片照旧", err, fmt.Sprintf("卡片 %s %s", cur.ID, cur.State))
	if err != nil {
		return
	}

	// A requests changes: the same Ticket, 阿桂's same card, the same branch.
	_, err = rig.gitea(http.MethodPost, fmt.Sprintf("/_e2e/pulls/%d/reviews", pull.Number), map[string]any{"user": "alice", "state": "REQUEST_CHANGES", "body": "请改成「你好，世界」"}, nil)
	var second orgIssueView
	var head2 string
	if err == nil {
		err = waitFor(func() bool {
			out, gerr := rig.remoteGit("show", "refs/heads/"+branch+":greet.go")
			if gerr != nil || !strings.Contains(out, "你好，世界") {
				return false
			}
			head2, _ = rig.remoteGit("rev-parse", "refs/heads/"+branch)
			second = issueOf(issueID)
			return len(second.Deliveries) == 2
		}, 6*time.Minute)
	}
	if err == nil {
		switch cs := cardsOf(a.Board, issueID); {
		case len(cs) != 1 || cs[0].ID != card.ID || cs[0].Assignee != botID:
			err = fmt.Errorf("the board holds %+v for the Issue, want 阿桂's one card %s", cs, card.ID)
		case len(cardsOf(a.OrgBoard, issueID)) > 0:
			err = fmt.Errorf("the organisation's board holds %+v for the Issue", cardsOf(a.OrgBoard, issueID))
		case second.Issue.TicketID != ticket:
			err = fmt.Errorf("the Issue moved to ticket %s from %s", second.Issue.TicketID, ticket)
		case second.Deliveries[1].Round != 2 || second.Deliveries[1].Reference.SHA != head2:
			err = fmt.Errorf("delivery round 2 is %+v, want head %s", second.Deliveries[1], head2)
		}
	}
	if err == nil {
		if base, _ := rig.remoteGit("merge-base", "--is-ancestor", head1, head2); base != "" {
			err = fmt.Errorf("the rework is not a fast-forward of %s: %s", head1, base)
		}
	}
	if ds := decisions(); err == nil && (len(ds) != 2 || ds[1]["update"] != true || ds[1]["outcome"] != "pushed") {
		err = fmt.Errorf("decisions.jsonl holds %v for the Issue, want the push and the rework's", ds)
	}
	// The rework's push kept the pull request: still the one, and no second POST.
	if err == nil {
		var again giteaPull
		again, pullCalls, err = rig.pluginPull(t, startedAt, branch, issueID)
		if err == nil && (again.Number != pull.Number || again.Head.Sha != head2) {
			err = fmt.Errorf("after the rework the pull request is #%d at %s, want #%d at %s", again.Number, again.Head.Sha, pull.Number, head2)
		}
	}
	r.step("开关已关，A 在 PR 上要求修改：同一 Ticket、阿桂的同一张卡片返工，快进推到同一分支，第 2 轮交付单；沿用同一个 PR，PR 接口仍只收到那一次 POST", err,
		fmt.Sprintf("ticket %s；head %s → %s；%s", ticket, head1, head2, pullCalls))
	if err != nil {
		return
	}
	err = waitFor(func() bool { c, _ := a.Board.Get(card.ID); return c.State == board.Waiting && c.Review }, 90*time.Second)
	told := window.take(t)
	if err == nil && len(told) != 2 {
		err = fmt.Errorf("B was notified %d times, want once of each", len(told))
	}
	for i, want := range []string{"收到修改意见", "改好了"} {
		if err == nil && (!strings.HasPrefix(told[i], "["+botName+" · "+memberBotMarker+"1") || !strings.Contains(told[i], want)) {
			err = fmt.Errorf("notification %d is %q, want 阿桂's 「%s」", i+1, told[i], want)
		}
	}
	r.step("系统通知 · 需要修改、再推送：各弹一条，由阿桂发", err, fmt.Sprintf("%d 条：%s", len(told), strings.Join(told, "；")))

	detail, err := rig.issueSessions(issueID, pull.Number)
	r.step("阿桂的主理会话挂在这个 Issue 上进了会话仓库（code-owner；没有 code-review，编码任务不再有独立审查），里面有两次推送的 approval 和 PR 的 artifact", err, detail)
	if err != nil {
		return
	}

	// toCode: an Issue the Index routes to 编码（组织） after 开工 is a card
	// of org:code on the organisation's board, none of 阿桂's; it is
	// cancelled at once (only who takes it matters here).
	toCode := func(marker, issueID, planText string) error {
		if strings.Contains(planText, "bot:"+botID) {
			return fmt.Errorf("the plan names 阿桂: %q", planText)
		}
		// B's Index was unsure of this plan: it waits for B, who starts it.
		if err := waitFor(func() bool {
			mu.Lock()
			decided := startReviews[marker] != ""
			mu.Unlock()
			return decided && startable(marker)() && func() bool { row, _ := rowOf(marker); return !row.BotReviewing }()
		}, 2*time.Minute); err != nil {
			return fmt.Errorf("B's Index did not leave %s to B after its review: %w", marker, err)
		}
		if err := start(marker); err != nil {
			return err
		}
		var c board.Card
		err := waitFor(func() bool {
			if cs := cardsOf(a.OrgBoard, issueID); len(cs) == 1 {
				c = cs[0]
				return true
			}
			return false
		}, 2*time.Minute)
		if err == nil && (c.Assignee != app.OrgCodeID || c.WorkspaceID != wsID) {
			err = fmt.Errorf("the card is %+v, want it for %s in workspace %s", c, app.OrgCodeID, wsID)
		}
		if err == nil && len(cardsOf(a.Board, issueID)) > 0 {
			err = fmt.Errorf("B's own board holds %+v for the Issue", cardsOf(a.Board, issueID))
		}
		if c.ID != "" {
			if _, cerr := a.CardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "cancel"}); cerr != nil && err == nil {
				err = cerr
			}
		}
		return err
	}

	// MEMBOT2 on acme/app with the switch off: 编码（组织） takes it.
	issue2, plan2, err := takes(memberBotMarker+"2", func(executors string) bool { return !strings.Contains(executors, "bot:"+botID) })
	if err == nil {
		err = toCode(memberBotMarker+"2", issue2, plan2)
	}
	mu.Lock()
	executors2 := seen[memberBotMarker+"2"]
	mu.Unlock()
	r.step("开关关着，A 再派一个 acme/app 的代码 Issue：组织的 Index 的执行者里没有阿桂，开工后卡片照旧交给编码（组织）", err, fmt.Sprintf("Issue %s；执行者 %s", issue2, executors2))
	if err != nil {
		return
	}

	// MEMBOT3 with the switch on, but 阿桂 now takes gxqt* only.
	aguiDef.OrgIssues = &bots.OrgIssues{Repos: []string{"gxqt*"}}
	err = setSwitch(true)
	if err == nil {
		_, err = a.PutBot(aguiDef, aguiSoul)
	}
	if err == nil {
		err = waitFor(listed([]string{"gxqt*"}, true), 60*time.Second)
	}
	var issue3, plan3 string
	if err == nil {
		issue3, plan3, err = takes(memberBotMarker+"3", withBot(`"gxqt*"`))
	}
	if err == nil {
		err = toCode(memberBotMarker+"3", issue3, plan3)
	}
	mu.Lock()
	executors3 := seen[memberBotMarker+"3"]
	mu.Unlock()
	r.step("开关打开、阿桂改成只接 gxqt*：执行者里的阿桂带着 gxqt*，acme/app 的 Issue 不归它，开工后交给编码（组织）", err, fmt.Sprintf("Issue %s；执行者 %s", issue3, executors3))

	// Minutes later, past every hold: nothing more came of MEMBOT1.
	late := slices.DeleteFunc(window.take(t), func(n string) bool {
		return strings.Contains(n, memberBotMarker+"2") || strings.Contains(n, memberBotMarker+"3") || !strings.Contains(n, memberBotMarker+"1") && !strings.Contains(n, botName)
	})
	err = nil
	if len(late) > 0 {
		err = fmt.Errorf("B was notified of MEMBOT1 again: %s", strings.Join(late, "；"))
	}
	r.step("系统通知 · 之后几分钟没有再补弹这个 Issue 的", err, "")
}

// noticeWindow is B's window in the background: what it hands to the system
// to show.
type noticeWindow struct {
	shell *shell.Shell
	mu    sync.Mutex
	told  []string
}

func openNoticeWindow(a *app.App, view *inboxView) *noticeWindow {
	w := &noticeWindow{shell: shell.New(nil)}
	w.shell.App = a
	w.shell.Post = func(fn func()) { go fn() }
	w.shell.Active = func() bool { return false }
	w.shell.DesktopNotify = func(n shell.DesktopNotification) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.told = append(w.told, strings.ReplaceAll(strings.TrimSpace("["+n.Title+"] "+strings.TrimSpace(n.Subtitle+" "+n.Body)), "\n", " "))
		return nil
	}
	w.shell.Load()
	view.mu.Lock()
	view.also = w.shell.Inbox
	view.mu.Unlock()
	return w
}

// take gives what was shown since the last take, once it has been quiet for
// longer than the window's cooldown (shell.notificationCooldown, 5 seconds):
// the scripted model pushes the rework so soon that its news would count as
// a repeat of the pull request's.
func (w *noticeWindow) take(t *testing.T) []string {
	t.Helper()
	for n, quiet := -1, time.Now(); time.Since(quiet) < 6*time.Second; time.Sleep(100 * time.Millisecond) {
		w.mu.Lock()
		if len(w.told) != n {
			n, quiet = len(w.told), time.Now()
		}
		w.mu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.told
	w.told = nil
	return out
}
