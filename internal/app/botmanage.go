package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type botManager struct {
	mu      sync.Mutex
	running map[string]bool
	// cancels are the group replies under way, by room, so that a phone can
	// stop one (remote.room.stop) as the window's stop button does.
	cancels map[string]context.CancelFunc
}

func (a *App) managedBot(id string) (bots.Bot, error) {
	b, ok := a.localBot(id)
	if !ok || b.Home != a.Identity.ID || isOrgBot(id) || b.Source == bots.SourceOrg || b.Source == bots.SourceLocalAgent {
		return bots.Bot{}, errors.New("只能管理本机可用的个人 Bot")
	}
	return b, nil
}
func (a *App) NewContact(src bots.DirectoryBot) (bots.Bot, error) {
	pol := a.botPolicy()
	if src.Imported && !pol.Import {
		return bots.Bot{}, errors.New("当前策略不允许导入 Bot")
	}
	if !pol.Own {
		return bots.Bot{}, errors.New("当前策略不允许创建个人 Bot")
	}
	b, err := a.Bots.CreateFrom("bot-"+shortRandHex(6), src)
	if err == nil {
		a.registryChanged()
	}
	return b, err
}

type BotSettingsPage struct {
	bots.Editor
	skillSizes             map[string]int64
	SkillOptions           []Skill
	Servers, OriginalTools []string
	Notes                  bots.OwnerNotes
	Patrol                 Patrol
	// OrgIssuesOn is whether the organisation's policy lets the bot take
	// the code Issues its orgIssues names, here and now.
	OrgIssuesOn bool
}

func (a *App) BotSettingsPage(id string) (BotSettingsPage, error) {
	var p BotSettingsPage
	if _, err := a.managedBot(id); err != nil {
		return p, err
	}
	e, err := a.Bots.Editor(id)
	if err != nil {
		return p, err
	}
	p.Editor = e
	p.OrgIssuesOn = a.orgIssueRepos(a.botPolicy(), e.Bot) != nil
	p.OriginalTools = slices.Clone(e.Tools)
	p.Notes, err = a.Bots.Notes(id)
	if err != nil {
		return p, err
	}
	p.Patrol, err = a.BotPatrol(id)
	if err != nil {
		return p, err
	}
	if err := a.loadBotSkills(&p); err != nil {
		return p, err
	}
	servers, err := a.MCPServers("")
	if err != nil {
		return p, err
	}
	for _, srv := range servers {
		if srv.Enabled {
			p.Servers = append(p.Servers, mcpKey(srv.Plugin, srv.Name))
		}
	}
	return p, nil
}

func (a *App) SaveBotEditor(e bots.Editor) error {
	defer a.useBot(e.ID)()
	if _, err := a.managedBot(e.ID); err != nil {
		return err
	}
	if _, err := a.Bots.SaveEditor(e); err != nil {
		return err
	}
	a.registryChanged()
	return nil
}

func (a *App) ChangeBotNote(id string, rev int, act string, target int, text string) (bots.OwnerNotes, error) {
	defer a.useBot(id)()
	if _, err := a.managedBot(id); err != nil {
		return bots.OwnerNotes{}, err
	}
	n, err := a.Bots.ChangeNote(id, rev, act, target, text)
	if err == nil {
		a.registryChanged()
	}
	return n, err
}

// Feed the same selected instructions to the sidecar and independent group turns.
// Never put private notes in SOUL.md or a shareable bot archive.
func (a *App) botContext(b bots.Bot) string {
	notes, _ := a.Bots.Notes(b.ID)
	result := notes.Context()
	shared := sync.OnceValue(func() map[string]Skill {
		skills, _ := a.Skills("")
		return sharedBotSkills(skills)
	})
	for _, name := range botSkillNames(b.Skills) {
		sk, size := resolveBotSkill(b.Dir, name, shared)
		if !sk.Enabled || size > int64(botContextLimit-len(result)) {
			continue
		}
		raw, err := a.SkillFileText(sk.Dir, "SKILL.md")
		if err == nil && len(raw)+len(result) <= botContextLimit {
			result += botSkillHeader(name) + raw
		}
	}
	return result
}

func (a *App) filterBotMCP(cwd, wsID string, settings *mcpFile) error {
	if a.Bots == nil || filepath.Dir(cwd) != a.Bots.Dir {
		return nil
	}
	b, err := a.Bots.Get(filepath.Base(cwd))
	if errors.Is(err, bots.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if b.Hands.Workspaces == bots.WorkspaceIsolated {
		// Local MCP servers run outside the task sandbox.
		settings.Servers = nil
	}
	for _, key := range b.MCPOff {
		if strings.Contains(key, "|") {
			if settings.PluginOff == nil {
				settings.PluginOff = map[string][]string{}
			}
			settings.PluginOff[key] = append(settings.PluginOff[key], wsID)
		}
	}
	settings.Servers = slices.DeleteFunc(settings.Servers, func(s MCPServer) bool { return slices.Contains(b.MCPOff, s.Name) })
	return nil
}

const discussionProfile = "bot-discussion-"

// An independent tool-free Index session keeps private replies out of rooms.
// No daily session history, MCP, workspace commands or delegated approvals.
func (a *App) discuss(ctx context.Context, b bots.Bot, mode, input string) (string, error) {
	return a.readOnlyReply(ctx, b, b.Persona()+a.botContext(b), mode, input)
}

func (a *App) groupReply(ctx context.Context, b bots.Bot, mode, input string) (string, error) {
	// A member's private notes and personal skill files are not group history.
	return a.readOnlyReply(ctx, b, b.Persona(), mode, input)
}

func (a *App) readOnlyReply(ctx context.Context, b bots.Bot, persona, mode, input string) (string, error) {
	if a.cfg.Node == "" || a.cfg.IndexBin == "" {
		return "", errors.New("内置执行者运行时不可用")
	}
	// Members already get their persona in the prompt; never inject Index's
	// house persona into these independent replies.
	ctx = withoutStewardSoul(ctx)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	rc := runtimeCmd{kind: alrt.KindIndex, command: a.cfg.Node, args: []string{a.cfg.IndexBin, "--home", filepath.Join(b.Dir, ".discussion")}, botBrain: true, botModel: a.botModelForDir(b.Dir), readOnly: true, permission: permission.ReadOnly}
	p, err := a.launchWith(ctx, rc, discussionProfile+b.ID, b.Dir, []string{"ALCOVE_READ_ONLY=1"}, nil, "", false, "", "", false)
	if err != nil {
		return "", err
	}
	answer := strings.TrimSpace(a.reviewTurn(ctx, p, persona+"\n\n"+mode, input))
	if answer == "" {
		return "", errors.New("未收到回复，请检查模型设置或稍后重试")
	}
	return answer, nil
}

func (a *App) roomPath() string { return filepath.Join(a.contactsDir(), "rooms.json") }
func (a *App) BotRooms() ([]bots.Room, error) {
	a.bots.manager.mu.Lock()
	defer a.bots.manager.mu.Unlock()
	var rooms []bots.Room
	err := fsutil.ReadJSON(a.roomPath(), &rooms)
	return rooms, err
}
func (a *App) storeRoom(room bots.Room) error {
	m := &a.bots.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	room.SyncPause()
	var list []bots.Room
	if err := fsutil.ReadJSON(a.roomPath(), &list); err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(r bots.Room) bool { return r.ID == room.ID })
	if i < 0 {
		list = append(list, room)
	} else {
		list[i] = room
	}
	if err := fsutil.WriteJSON(a.roomPath(), list, 0600); err != nil {
		return err
	}
	// A phone showing the rooms reads them again.
	a.broadcastStateChanged("rooms")
	return nil
}
func (a *App) CreateRoom(name string, ids []string, all bool) (bots.Room, error) {
	r, err := a.roomOf(bots.Room{ID: shortRandHex(10)}, name, ids, all)
	if err != nil {
		return r, err
	}
	return r, a.storeRoom(r)
}

// roomOf is r with a new name, members and reply mode, its messages kept.
func (a *App) roomOf(r bots.Room, name string, ids []string, all bool) (bots.Room, error) {
	r.Name, r.All, r.Members = strings.TrimSpace(name), all, nil
	if r.Name == "" || len(ids) < 2 || len(ids) > 12 {
		return r, errors.New("请填写群名，选择 2 到 12 个 Bot")
	}
	for _, id := range ids {
		b, err := a.groupMember(id)
		if err != nil {
			return r, err
		}
		if strings.EqualFold(b.SoulName, "everyone") || b.SoulName == "所有人" || b.SoulName == "我" {
			return r, errors.New("群成员名称不能使用我、所有人或 everyone")
		}
		if slices.ContainsFunc(r.Members, func(m bots.Member) bool { return m.ID == id || strings.EqualFold(m.Name, b.SoulName) }) {
			return r, errors.New("群成员不能同名")
		}
		r.Members = append(r.Members, bots.Member{ID: id, Name: b.SoulName})
	}
	return r, nil
}

// groupMember is a room member as its reply runs: a managed bot, or Index
// herself with her current persona and the brain folder her own chats use.
func (a *App) groupMember(id string) (bots.Bot, error) {
	if id != bots.IndexID {
		return a.managedBot(id)
	}
	soul, err := a.Personal.Soul()
	if err != nil {
		return bots.Bot{}, err
	}
	dir := filepath.Join(a.Layout.Root, "bot")
	return bots.Bot{Def: bots.Def{ID: bots.IndexID, Name: soul.Name, Source: bots.SourceFirstParty, Home: a.Identity.ID}, Dir: dir, SoulName: soul.Name, Soul: soul.Text}, nil
}

// mutateRoom edits the stored rooms; structural edits wait while a room's
// member is replying, while state updates (goal, rules, pause, milestones)
// only merge into the room and keep the reply's posts.
func (a *App) mutateRoom(id string, allowRunning bool, change func(list []bots.Room, i int) ([]bots.Room, error)) error {
	m := &a.bots.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if !allowRunning && m.running[id] {
		return errors.New("群成员正在回复，请先停止")
	}
	var list []bots.Room
	if err := fsutil.ReadJSON(a.roomPath(), &list); err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(r bots.Room) bool { return r.ID == id })
	if i < 0 {
		return errors.New("没有这个群聊")
	}
	list, err := change(list, i)
	if err != nil {
		return err
	}
	for j := range list {
		list[j].SyncPause()
	}
	if err := fsutil.WriteJSON(a.roomPath(), list, 0600); err != nil {
		return err
	}
	a.broadcastStateChanged("rooms")
	return nil
}

// changeRoom edits the stored rooms while no member of room id is replying.
func (a *App) changeRoom(id string, change func(list []bots.Room, i int) ([]bots.Room, error)) error {
	return a.mutateRoom(id, false, change)
}

// roomByID reads one room from disk.
func (a *App) roomByID(id string) (bots.Room, bool, error) {
	rooms, err := a.BotRooms()
	if err != nil {
		return bots.Room{}, false, err
	}
	i := slices.IndexFunc(rooms, func(r bots.Room) bool { return r.ID == id })
	if i < 0 {
		return bots.Room{}, false, nil
	}
	return rooms[i], true, nil
}

// appendRoomPost adds a committed post to the room on disk without writing
// back a stale copy of fields another call changed meanwhile (goal, rules,
// pause, project or milestones).
func (a *App) appendRoomPost(id string, p bots.Post) error {
	m := &a.bots.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []bots.Room
	if err := fsutil.ReadJSON(a.roomPath(), &list); err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(r bots.Room) bool { return r.ID == id })
	if i < 0 {
		return errors.New("没有这个群聊")
	}
	list[i].Posts = append(list[i].Posts, p)
	list[i].Posts = list[i].Posts[max(0, len(list[i].Posts)-bots.MaxMessages):]
	if err := fsutil.WriteJSON(a.roomPath(), list, 0600); err != nil {
		return err
	}
	a.broadcastStateChanged("rooms")
	return nil
}

// UpdateRoom renames a room or changes who is in it.
func (a *App) UpdateRoom(id, name string, ids []string, all bool) (bots.Room, error) {
	var out bots.Room
	err := a.changeRoom(id, func(list []bots.Room, i int) ([]bots.Room, error) {
		r, err := a.roomOf(list[i], name, ids, all)
		list[i], out = r, r
		return list, err
	})
	return out, err
}

// tellCard passes what the owner added to a card its bot already holds on
// as a message in their conversation, queued like any other while the brain
// is away.
func (a *App) tellCard(ctx context.Context, c board.Card, id, what, text string) {
	if c.Home != a.Identity.ID || !c.Delivered || board.Terminal(c.State) {
		return
	}
	defer a.useBot(c.Assignee)()
	if !a.cardStillDue(c) {
		return // its bot was deleted since, or the card went elsewhere
	}
	m := bots.Message{ID: "m-" + id, From: "me", Kind: "message", Text: fmt.Sprintf("任务「%s」（%s）%s：\n%s", c.Title, c.ID, what, text), TS: a.now(), Status: "queued"}
	if _, err := a.upsertMessage(c.Home, c.Assignee, m); err != nil {
		a.pluginLog("host", "warn", "card comment of "+c.ID+": "+err.Error())
		return
	}
	a.broadcastBotMessage(c.Assignee, bots.Message{ID: m.ID, From: m.From, Kind: m.Kind, Text: m.Text, TS: m.TS})
	if s, ok := a.findContact(c.Assignee, c.Home); ok && s.Status != "disabled" {
		a.deliverInput(ctx, c.Assignee, m.ID, m.Text, m.TS)
	}
	a.botsChanged()
}

// tellMissed tells what was added between reading the card sent to the
// brain and marking it delivered.
func (a *App) tellMissed(ctx context.Context, sent, now board.Card) {
	if now.DoneMeans != sent.DoneMeans {
		a.tellCard(ctx, now, shortRandHex(8), "更新了完成标准", now.DoneMeans)
	}
	for _, v := range now.Comments[min(len(sent.Comments), len(now.Comments)):] {
		a.tellCard(ctx, now, v.ID, "的新评论", v.Text)
	}
}

type discussionTurn func(context.Context, bots.Bot, string, string) (string, error)

func (a *App) SendRoom(ctx context.Context, id, text string) error {
	return a.sendRoom(ctx, id, text, a.groupReply, nil)
}

// SendRoomUpdates reports only committed messages, including the owner's.
func (a *App) SendRoomUpdates(ctx context.Context, id, text string, update func(bots.Post)) error {
	return a.sendRoom(ctx, id, text, a.groupReply, update)
}

func (a *App) sendRoom(ctx context.Context, id, text string, turn discussionTurn, update func(bots.Post)) error {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 16384 {
		return errors.New("消息不能为空或超过 16 KiB")
	}
	m := &a.bots.manager
	m.mu.Lock()
	if m.running[id] {
		m.mu.Unlock()
		return errors.New("群成员正在回复")
	}
	m.start(id)
	// The reply runs under a context this device can cancel: the window
	// cancels its own, a phone asks remote.room.stop.
	ctx, cancel := context.WithCancel(ctx)
	if m.cancels == nil {
		m.cancels = map[string]context.CancelFunc{}
	}
	m.cancels[id] = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
	}()
	// Registered first, so it runs last: the room is no longer replying
	// when the devices are told, and they read replying=false. Every way
	// out is covered (answered, failed, stopped), whoever sent the message.
	defer func() {
		m.finish(id)
		a.broadcastStateChanged("rooms")
	}()
	rooms, err := a.BotRooms()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rooms, func(r bots.Room) bool { return r.ID == id })
	if i < 0 {
		return errors.New("没有这个群聊")
	}
	room := rooms[i]
	members, err := room.Recipients(text)
	if err != nil {
		return err
	}
	post := func(name, body string, failed bool) error {
		p := bots.Post{Sender: name, Text: body, At: a.now(), Failed: failed}
		room.Posts = append(room.Posts, p)
		room.Posts = room.Posts[max(0, len(room.Posts)-bots.MaxMessages):]
		if err := a.appendRoomPost(id, p); err != nil {
			return err
		}
		if update != nil {
			update(p)
		}
		a.botsChanged()
		return nil
	}
	if err = post("我", text, false); err != nil {
		return err
	}
	var names []string
	for _, v := range room.Members {
		names = append(names, v.Name)
	}
	for _, member := range members {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b, err := a.groupMember(member.ID)
		var answer string
		if err == nil {
			var history string
			for j := len(room.Posts) - 1; j >= 0; j-- {
				p := room.Posts[j]
				if p.Failed {
					continue
				}
				line := fmt.Sprintf("%s：%s\n", p.Sender, p.Text)
				if len(history)+len(line) > 48<<10 {
					break
				}
				history = line + history
			}
			answer, err = turn(ctx, b, "你是群聊成员 "+member.Name+"。成员有 "+strings.Join(names, "、")+"。只发自己的回复，不要替别人回答，也不要把事转给别的成员。不要透露私人记忆、私聊或凭据。当前不能操作工具。", history)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failed := err != nil
		if failed {
			answer = "回复失败：" + err.Error()
		}
		if err = post(member.Name, answer, failed); err != nil {
			return err
		}
	}
	return nil
}
