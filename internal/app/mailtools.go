package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

//go:embed mail_mcp.js
var mailAdapter string

// A distinct IPC target, outside the namespace of all plugin tokens.
const mailOwner = "mail:"

// mailTools reports whether the agents of a personal workspace get the
// mailbox's tools.
func (a *App) mailTools() bool {
	if a.cfg.Node == "" || !a.pluginChan.started || !a.MailOn() {
		return false
	}
	_, err := a.Mail()
	return err == nil
}

func (a *App) mailServer(ws string) mcpConfigServer {
	env := map[string]string{}
	for _, kv := range a.pluginChan.ownerEnv(mailOwner + ws) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, k := range mcpWithheldEnv {
		env[k] = ""
	}
	return mcpConfigServer{Command: a.cfg.Node, Args: []string{"--input-type=commonjs", "-e", mailAdapter}, Env: env}
}

type mailArgs struct {
	Self, To, Type, Priority, Subject, Body string
	ID, Question, Hold, Card                string
	Options, Ack, Tasks                     []string
	Any, Devices                            bool
	WaitSeconds                             *float64 `json:"wait_seconds"`
}

// mailCall is one tool call of an agent in ws.
func (a *App) mailCall(ctx context.Context, ws, method string, params json.RawMessage) (any, error) {
	var q struct {
		Tool, Session string
		Args          mailArgs
	}
	w, err := a.Workspaces.Find(ws)
	if method != "mail.call" || err != nil || w.OwnerName() != workspace.Personal || json.Unmarshal(params, &q) != nil {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "信箱现在不可用"}
	}
	text, err := a.mailTool(ctx, ws, q.Session, q.Tool, q.Args)
	if err != nil {
		text = err.Error()
	}
	return map[string]any{"ok": err == nil, "text": text}, nil
}

// mailSelf is the address of the agent that calls: the session its runtime
// names, the one it says, or the only one it can be.
func (a *App) mailSelf(ws, session, says string) (string, error) {
	if session != "" {
		if _, ok := a.Tasks.Get(ws, session); ok {
			return mailbox.SessionAddr(ws, session), nil
		}
	}
	list := a.MailContacts(ws)
	if says != "" {
		if !slices.ContainsFunc(list, func(c mesh.MailContact) bool { return c.Address == says }) {
			return "", fmt.Errorf("这个工作区里没有 %s", says)
		}
		return says, nil
	}
	var busy []string // who calls is at work
	for _, c := range list {
		if c.Busy {
			busy = append(busy, c.Address+"（"+c.Title+"）")
		}
	}
	if len(busy) == 1 {
		addr, _, _ := strings.Cut(busy[0], "（")
		return addr, nil
	}
	return "", errors.New("分不清你是哪个对话，请在 self 里写上你的地址。正在工作的有：" + strings.Join(busy, "、"))
}

func (a *App) mailTool(ctx context.Context, ws, session, tool string, in mailArgs) (string, error) {
	if !a.MailOn() {
		return "", errors.New("用户关掉了 agent 之间互发消息")
	}
	self, err := a.mailSelf(ws, session, in.Self)
	if tool == "alcove_mail_peers" {
		return a.mailPeers(ctx, self, in.Devices), nil
	}
	if err != nil {
		return "", err
	}
	db, err := a.Mail()
	if err != nil {
		return "", err
	}
	switch tool {
	case "alcove_mail_send":
		if in.Type == mailbox.Question || in.Type == mailbox.Gate {
			return "", errors.New("提问用 alcove_mail_ask")
		}
		sent, err := a.SendMail(MailInput{From: self, To: in.To, Type: in.Type, Priority: in.Priority, Subject: in.Subject, Body: in.Body})
		var lines []string
		for _, m := range sent {
			lines = append(lines, fmt.Sprintf("已存好 %s，发给 %s：%s", m.ID, a.MailRecipient(m), cmpOr(a.MailWhy(m), "已送达")))
		}
		return strings.Join(lines, "\n"), err
	case "alcove_mail_reply":
		sent, err := a.SendMail(MailInput{From: self, ReplyTo: in.ID, Body: in.Body})
		if err != nil {
			return "", err
		}
		return "已回复 " + a.MailRecipient(sent[0]), nil
	case "alcove_mail_check":
		got, err := db.Check(self, in.Ack)
		if err != nil {
			return "", err
		}
		if len(got) == 0 {
			return "没有新消息", nil
		}
		// What does not fit is shown by the next check.
		n := min(len(got), mailBatch)
		at, _ := mailbox.ParseAddr(self)
		return a.mailText(at, got[:n]) + "\n处理完的，下次调用 alcove_mail_check 时把编号放进 ack。", nil
	case "alcove_mail_ask":
		return a.mailAsk(ctx, db, self, in)
	case "alcove_mail_withdraw":
		if err := db.WithdrawQuestion(in.ID, self); err != nil {
			return "", err
		}
		return "已撤回", nil
	case "alcove_mail_wait":
		card, err := cardRef(in.Card)
		if err != nil {
			return "", err
		}
		w, err := a.WaitMail(self, card, in.Tasks, in.Any)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("在等 %d 个任务（%s），结束后会有消息送给你。现在可以结束这一轮。", len(w.Tasks), w.ID), nil
	}
	return "", errors.New("没有这个工具")
}

// cardRef is the id of "card:<id>"; "" stays so.
func cardRef(s string) (string, error) {
	id, ok := strings.CutPrefix(s, mailbox.KindCard+":")
	if s != "" && (!ok || id == "") {
		return "", errors.New("卡片要写成 card:<编号>")
	}
	return id, nil
}

func (a *App) mailAsk(ctx context.Context, db *mailbox.Store, self string, in mailArgs) (string, error) {
	typ := mailbox.Question
	if in.Hold != "" {
		if _, err := cardRef(in.Hold); err != nil {
			return "", err
		}
		typ = mailbox.Gate
	}
	sent, err := a.SendMail(MailInput{From: self, To: cmpOr(in.To, mailbox.User), Type: typ, Priority: in.Priority, Body: in.Question, Options: in.Options, Task: in.Hold})
	if err != nil {
		return "", err
	}
	id := sent[0].ID
	wait := 30.0
	if in.WaitSeconds != nil {
		wait = min(max(*in.WaitSeconds, 0), 45)
	}
	timer := time.NewTimer(time.Duration(wait * float64(time.Second)))
	defer timer.Stop()
	for {
		changed := db.Changed()
		m, _ := db.Get(id)
		switch {
		case !m.Answered.IsZero():
			if m.AnswerID != "" {
				// Told here: it need not come as mail too.
				a.scheduleError(nilUnlessStorage(db.MarkRead(m.AnswerID)))
			}
			return "回答：" + m.Answer, nil
		case !m.Closed.IsZero():
			return "这个问题被撤回了，没有回答", nil
		case m.Error != "":
			return "", errors.New("问题送不到：" + m.Error)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return "已经问了 " + a.MailRecipient(m) + "（" + id + "），还没有回答；回答会作为消息送给你。没有别的事可做就结束这一轮。", nil
		case <-changed:
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(50 * time.Millisecond): // a closed store keeps answering
			}
		}
	}
}

func (a *App) mailPeers(ctx context.Context, self string, devices bool) string {
	var b strings.Builder
	if self != "" {
		b.WriteString("你的地址：" + self + "\n")
	}
	write := func(list []mesh.MailContact, device string) {
		for _, c := range list {
			if device != "" {
				at, err := mailbox.ParseAddr(c.Address)
				if err != nil {
					continue
				}
				c.Address = at.On(device).String()
			}
			if c.Address == self {
				continue
			}
			state := "空闲"
			switch {
			case c.Busy:
				state = "在忙"
			case !c.Live && strings.HasPrefix(c.Address, mailbox.KindSession+":"):
				state = "没在运行，写给它会唤醒"
			}
			fmt.Fprintf(&b, "%s  %s  %s  %s\n", c.Address, c.Agent, state, strings.TrimSpace(c.Workspace+" "+truncateTitle(c.Title)))
		}
	}
	b.WriteString("这台设备：\n")
	write(a.MailContacts(""), "")
	if !devices || a.Mesh == nil {
		return b.String()
	}
	peers, err := a.Mesh.PluginPeers()
	if err != nil {
		return b.String()
	}
	lists, whys := make([][]mesh.MailContact, len(peers)), make([]string, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			rc, err := a.Mesh.Connect(cctx, p.DeviceID)
			if err == nil {
				err = rc.Call(cctx, mesh.MethodMailDirectory, nil, &lists[i])
			}
			var rpc *jsonrpc.Error
			switch {
			case errors.As(err, &rpc) && rpc.Code == jsonrpc.CodeMethodNotFound:
				whys[i] = "那台设备的 Alcove 版本还没有信箱"
			case err != nil:
				whys[i] = "现在连不上，发给它的消息会排队"
			}
		})
	}
	wg.Wait()
	for i, p := range peers {
		fmt.Fprintf(&b, "『%s』（%s）：%s\n", p.Name, p.DeviceID, whys[i])
		write(lists[i], p.DeviceID)
	}
	return b.String()
}
