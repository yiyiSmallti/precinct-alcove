package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Options live outside bot.json. Importing a bot must never install a shell
// command, a result destination or access to a local account.
type AutomationOptions struct {
	Once                                          time.Time
	GraceMinutes                                  int
	Precheck                                      string
	TimeoutSeconds                                int
	Runtime, Credential, Model, Effort            string
	Worktree                                      bool
	Results                                       string
	Event, Place, Subject, Contains, From, Except string
	Project                                       string
	// IncludeSelf takes the signed-in account's own events: new PRs on
	// GitHub, and issue activity on Linear.
	IncludeSelf bool
	// Realtime has GitHub say when to look (automation_live.go).
	Realtime bool
}

func (o AutomationOptions) direct() bool {
	return o.Runtime != "" || o.Credential != "" || o.Worktree || o.Effort != ""
}

type localRule struct {
	AutomationOptions
	Bot, Revision, TokenKey, URLKey string
	Trigger                         bots.Trigger
	Created                         time.Time
	// Dir is the workspace's folder when the rule was saved (ruleFolder).
	Dir string
}

type automationState struct {
	edit     sync.Mutex
	mu       sync.Mutex
	busy     map[string]bool
	next     map[string]time.Time
	problems map[string]string
	cancel   map[string]context.CancelFunc
	server   *http.Server
	runs     sync.WaitGroup // local runs, so that Close can wait for their records
	closed   bool
	// direct holds the lease of each local direct run in flight, by task id.
	direct  map[string]string
	pending map[string]autoDelivery
	sending map[string]bool
	// lanes are the processes automations' tasks run on, by task.
	lanes map[string]*alrt.Process
	swept sync.Once
	// watch is what each polled rule's source last said, by revision; live
	// are the connections GitHub tells of changes on, by repository.
	watch map[string]*autoWatch
	live  map[string]*autoLive
}

func (a *App) autoPath(group, id string) string {
	return filepath.Join(a.Layout.Root, "board", "automation", group, fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
}
func (a *App) findRuleTrigger(bot, id string) (bots.Trigger, bool) {
	if id != "" {
		for i, tr := range a.scheduleTriggers(bot) {
			if triggerID(bot, tr, i) == id {
				return tr, true
			}
		}
	}
	return bots.Trigger{}, false
}

func (a *App) loadRule(bot string, tr bots.Trigger) (localRule, error) {
	var r localRule
	err := fsutil.ReadJSON(a.autoPath("rules", tr.LocalRule), &r)
	t := r.Trigger
	if err != nil || r.Bot != bot || r.Revision == "" || r.Revision != tr.LocalRule || t.ID != tr.ID || t.Workspace != tr.Workspace || t.Prompt != tr.Prompt || t.Card != tr.Card || t.Cron != tr.Cron || t.TZ != tr.TZ {
		return localRule{}, errors.New("本机规则缺失或已变更，请重新编辑保存")
	}
	r.Trigger = tr
	return r, nil
}

func (a *App) describeRule(at *Automation, tr bots.Trigger) {
	if tr.LocalRule == "" {
		return
	}
	r, err := a.loadRule(at.Bot, tr)
	if err != nil {
		at.Problem = err.Error()
		return
	}
	at.Options = r.AutomationOptions
	if !at.Paused {
		at.Next = r.Once
	}
	if r.Event == "webhook" {
		at.HookURL = hookURL(tr.ID)
	}
	st := &a.bots.auto
	st.mu.Lock()
	at.Problem = st.problems[r.Revision]
	if !at.Paused {
		at.Check = st.checkLocked(r)
	}
	st.mu.Unlock()
	if r.needsFolder() {
		if _, err := a.ruleFolder(r); err != nil {
			at.Problem = err.Error()
		}
	}
}

var repoName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)
var autoPRNumber = regexp.MustCompile(`^[1-9][0-9]*$`)

func (o *AutomationOptions) validate(now time.Time, tr bots.Trigger, trial bool) error {
	if o.TimeoutSeconds == 0 {
		o.TimeoutSeconds = 60
	}
	if o.GraceMinutes == 0 {
		o.GraceMinutes = 720
	}
	if o.TimeoutSeconds < 1 || o.TimeoutSeconds > 3600 {
		return errors.New("前置检查超时应为 1 到 3600 秒")
	}
	if o.GraceMinutes < 1 || o.GraceMinutes > 525600 {
		return errors.New("宽限时间应为 1 到 525600 分钟")
	}
	if o.Results == "" {
		o.Results = "chat"
	}
	if !slices.Contains([]string{"chat", "notify", "webhook"}, o.Results) {
		return errors.New("请选择结果去处")
	}
	if (o.Credential == "") != (o.Model == "") {
		return errors.New("请选择已启用的模型")
	}
	if (o.Precheck != "" || o.direct() || o.Event == "file") && tr.Workspace == "" {
		return errors.New("请先指定本机个人工作区")
	}
	if tr.TZ != "" {
		if _, err := time.LoadLocation(tr.TZ); err != nil {
			return errors.New("时区无效，请填写 Asia/Shanghai 这样的名称")
		}
	}
	if tr.Cron != "" && (o.Event != "" || !o.Once.IsZero()) {
		return errors.New("定时和事件请分开创建")
	}
	if o.Event != "" && o.Precheck != "" {
		return errors.New("前置检查只适用于定时任务")
	}
	if !o.Once.IsZero() && o.Event != "" && o.Event != "github.watch" {
		return errors.New("此事件无需截止时间")
	}
	if o.Event == "github.watch" && o.Once.IsZero() {
		o.Once = now.Add(2 * time.Hour)
	}
	if !trial && !o.Once.IsZero() && (!o.Once.After(now) || o.Once.After(now.Add(365*24*time.Hour))) {
		return errors.New("一次性时间应在未来一年内")
	}
	o.Place = strings.TrimSpace(o.Place)
	o.Subject = strings.TrimSpace(o.Subject)
	o.Project = strings.TrimSpace(o.Project)
	for _, filter := range []string{o.Project, o.From, o.Except} {
		if filter == "" {
			continue
		}
		list := strings.Split(filter, ",")
		if len(list) > 10 {
			return errors.New("每项筛选最多填写 10 个值")
		}
		for _, name := range list {
			if strings.TrimSpace(name) == "" || len([]rune(name)) > 128 {
				return errors.New("请检查筛选列表，每个值需为 1 到 128 个字符")
			}
		}
	}
	if len([]rune(o.Subject)) > 200 || len([]rune(o.Contains)) > 200 {
		return errors.New("对象和包含文本各最多 200 个字符")
	}
	if o.Project != "" && !strings.HasPrefix(o.Event, "linear.") {
		return errors.New("项目筛选仅用于 Linear")
	}
	if o.Realtime && liveEvents[o.Event] == nil {
		return errors.New("实时接收仅用于 GitHub 事件")
	}
	switch o.Event {
	case "":
		if !trial && tr.Cron == "" && o.Once.IsZero() {
			return errors.New("请选择触发时间")
		}
	case "github.pr_opened", "github.pr_merged", "github.review", "github.ci_failed", "github.comment", "github.tag", "github.issue_opened", "github.watch":
		ref := strings.TrimPrefix(strings.TrimSuffix(o.Place, "/"), "https://github.com/")
		ref = strings.Replace(ref, "/pull/", "#", 1)
		o.Place = ref
		if repo, n, ok := strings.Cut(ref, "#"); ok {
			o.Place, o.Subject = repo, n
		}
		o.Subject = strings.TrimPrefix(o.Subject, "#")
		if o.Event == "github.tag" && o.Subject != "" {
			return errors.New("请用包含文本筛选标签")
		}
		if !repoName.MatchString(o.Place) || ((o.Subject != "" || o.Event == "github.watch") && !autoPRNumber.MatchString(o.Subject)) {
			return errors.New("请填写 owner/repo，盯 PR 时需附上 #编号或粘贴 PR 链接")
		}
	case "linear.issue_created", "linear.issue_moved", "linear.assigned", "linear.mentioned":
		if o.Place == "" && o.Event != "linear.mentioned" {
			return errors.New("请填写 Linear 团队代号")
		}
	case "file":
		o.Place = filepath.ToSlash(o.Place)
		if !filepath.IsLocal(o.Place) || strings.HasPrefix(o.Place, "../") {
			return errors.New("请输入工作区内的相对路径或通配符")
		}
		for _, part := range strings.Split(o.Place, "/") {
			if _, err := filepath.Match(part, ""); err != nil || part == "" || part == ".." || part == "." {
				return errors.New("文件匹配规则无效")
			}
		}
	case "webhook":
	default:
		return errors.New("请选择事件类型")
	}
	return board.CheckText(tr.Card, tr.Prompt)
}

// CheckEventInput checks what can be checked of a new event automation before
// there is a bot to give it to.
func CheckEventInput(in AutomationInput) error {
	if strings.TrimSpace(in.Token) == "" && strings.HasPrefix(in.Options.Event, "linear.") {
		return errors.New("请先填写事件密钥")
	}
	return in.Options.validate(time.Now(), bots.Trigger{Card: in.Name, Prompt: in.Prompt, Workspace: in.Workspace}, false)
}

func (a *App) prepareRule(in AutomationInput, tr, old bots.Trigger, trial bool) (localRule, error) {
	r := localRule{AutomationOptions: in.Options, Bot: in.Bot, Trigger: tr, Revision: shortRandHex(16), Created: a.now()}
	if err := r.validate(r.Created, tr, trial); err != nil {
		return r, err
	}
	if r.needsFolder() {
		w, err := a.autoFolder(tr.Workspace)
		if err != nil {
			return r, err
		}
		if in.Folder != "" && in.Folder != w.Dir {
			return r, errors.New("工作区文件夹刚刚更换，请重新确认后保存")
		}
		r.Dir = w.Dir
	}
	if r.Worktree {
		if _, err := a.WorktreeAvailable(tr.Workspace); err != nil {
			return r, err
		}
	}
	if r.direct() {
		if err := a.checkAutoModel(r); err != nil {
			return r, err
		}
	}
	prev, _ := a.loadRule(in.Bot, old)
	if prev.Event == r.Event || strings.HasPrefix(prev.Event, "linear.") && strings.HasPrefix(r.Event, "linear.") {
		r.TokenKey = prev.TokenKey
	}
	secrets := map[string]string{}
	if r.Results == "webhook" {
		r.URLKey = prev.URLKey
		if in.ResultURL != "" {
			u, err := url.Parse(strings.TrimSpace(in.ResultURL))
			if err != nil || u.Hostname() == "" || u.User != nil || !(u.Scheme == "https" || u.Scheme == "http" && slices.Contains([]string{"127.0.0.1", "::1", "localhost"}, u.Hostname())) {
				return r, errors.New("结果地址需要 HTTPS 或本机 HTTP")
			}
			prefix := "automation-result-"
			if trial {
				prefix = "automation-trial-"
			}
			r.URLKey = prefix + shortRandHex(16)
			secrets[r.URLKey] = u.String()
		}
		if r.URLKey == "" {
			return r, errors.New("请填写结果 Webhook 地址")
		}
	}
	if !trial {
		if r.Event == "webhook" || strings.HasPrefix(r.Event, "linear.") {
			if in.Token != "" {
				if r.Event == "webhook" && len(in.Token) < 16 {
					return r, errors.New("签名密钥至少 16 字节")
				}
				r.TokenKey = "automation-event-" + shortRandHex(16)
				secrets[r.TokenKey] = in.Token
			}
			if r.TokenKey == "" {
				return r, errors.New("请先填写事件密钥")
			}
		}
		r.Trigger.LocalRule = r.Revision
		// Before the secrets: sweepRules finds them through the rule.
		if err := fsutil.WriteJSON(a.autoPath("rules", r.Revision), r, 0600); err != nil {
			return r, err
		}
	}
	for key, value := range secrets {
		if err := a.Creds.Secrets.Set(key, []byte(value)); err != nil {
			return r, err
		}
	}
	return r, nil
}

func (a *App) autoFolder(ws string) (*workspace.Workspace, error) {
	w, err := a.Workspaces.Find(ws)
	if err != nil || w.OwnerName() != workspace.Personal || w.Missing() {
		return nil, errors.New("自动化需要可用的本机个人文件夹")
	}
	return w, nil
}
