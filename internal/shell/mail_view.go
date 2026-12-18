package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
)

// What the agents write to each other, as the user sees it: questions to
// answer and messages to read in 待处理, the mail and the waits of a task in
// its detail on 看板, and over the board what waits for another device.

// mailView is the mail last read, until the mailbox says it changed.
type mailView struct {
	changed <-chan struct{}
	asks    []mailbox.Message // only the user can settle them
	unread  []mailbox.Message // written to the user, no answer wanted
	// of is the mail of the row shown.
	of    string
	mail  []mailbox.Message
	waits []app.MailWait
	at    time.Time
	links []app.MailLink
}

// mailNow is the mail as it stands. How a message fares also depends on
// its recipient, which no mailbox change tells: the rest is read again
// after a moment.
func (s *Shell) mailNow() *mailView {
	m := &s.mail
	if s.App == nil {
		return m
	}
	select {
	case <-m.changed:
	default:
		if m.changed != nil && time.Since(m.at) < time.Second {
			return m
		}
	}
	changed := s.App.MailChanged()
	if changed == nil {
		return m // no mailbox yet
	}
	*m = mailView{changed: changed, at: time.Now(), asks: s.App.MailQuestions(), unread: s.App.UnreadMail(), links: s.App.MailLinks()}
	return m
}

// mailDo runs a change of the mailbox, which waits for the disk, off the
// window's thread, and says when it did not work.
func (s *Shell) mailDo(what string, do func() error) {
	go func() {
		if err := do(); err != nil {
			s.post(func() { s.notice = what + tx("：") + describe(err) })
		}
	}()
}

// mailTask is the conversation here that wrote a message, nil for any
// other sender.
func (s *Shell) mailTask(m mailbox.Message) (*wsView, *taskView) {
	at, err := mailbox.ParseAddr(m.From)
	if err != nil || at.Kind != mailbox.KindSession || at.Device != "" {
		return nil, nil
	}
	if v := s.views[at.Workspace]; v != nil {
		return v, v.tasks[at.ID]
	}
	return nil, nil
}

func mailTitle(m mailbox.Message) string {
	if m.Subject != "" {
		return oneLine(m.Subject)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(m.Body), "\n")
	return clip(oneLine(line), 160)
}

// mailEntries are the questions agents ask the user, and what they wrote
// them.
func (s *Shell) mailEntries() (questions, news []inboxEntry) {
	entry := func(m mailbox.Message, kind inboxKind) inboxEntry {
		v, tk := s.mailTask(m)
		e := inboxEntry{key: "mail:" + m.ID, kind: kind, who: s.App.MailSender(m), title: mailTitle(m), at: m.Created,
			face: func(c *ui.Context, size float32) { s.indexPicture(c, size) }}
		e.task = e.who
		if m.Subject != "" {
			e.sum = oneLine(m.Body)
		}
		if tk != nil {
			id := tk.meta.ID
			e.session, e.face, e.task = tk, s.taskFace(tk), s.inboxTask(v, id)
			e.open = func() { s.openTask(v, id) }
		}
		return e
	}
	now := s.mailNow()
	for _, m := range now.asks {
		e := entry(m, kindQuestion)
		e.body = func(c *ui.Context, pal *palette) { s.mailQuestion(c, pal, m) }
		questions = append(questions, e)
	}
	for _, m := range now.unread {
		e := entry(m, kindCard)
		e.body = func(c *ui.Context, pal *palette) { s.mailNews(c, pal, m) }
		news = append(news, e)
	}
	return questions, news
}

// mailQuestion is a question with its answers: one of its options, or the
// user's own words.
func (s *Shell) mailQuestion(c *ui.Context, pal *palette, m mailbox.Message) {
	t := c.Theme()
	answer := func(text string) {
		s.mailDo(tx("没能回答"), func() error { return s.App.AnswerMail(m.ID, text) })
	}
	waitCard(c, pal, "mail:"+m.ID).Children(func() {
		ui.Text(c, fmt.Sprintf(tx("%s 想问你"), s.App.MailSender(m))).FontSize(13.5).Bold()
		markdown.View(c, m.Body, pal.md)
		if m.To != mailbox.User {
			ui.Text(c, s.mailAsked(m)).FontSize(12).TextColor(t.TextMuted)
		}
		if m.Task != "" {
			ui.Text(c, fmt.Sprintf(tx("「%s」在等这个回答"), s.App.MailName(m.Task))).FontSize(12).TextColor(t.TextMuted)
		}
		for i, o := range m.Options {
			if optionRow(c, pal, i, o, "", false, false) {
				answer(o)
			}
		}
		draft := s.inboxText("mail:" + m.ID)
		hint := tx("写下回答")
		if len(m.Options) > 0 {
			hint = tx("或自己写一个回答")
		}
		in := textField(c, pal, draft, btnM, true).Label(tx("回答")).Placeholder(hint)
		send := in.Submitted()
		ui.Row(c).Key("answers").Gap(8).AlignItems(ui.Center).Children(func() {
			send = button(c, btnPrimary, tx("回答")).Clicked() || send
			label := tx("不回答")
			if m.Task != "" {
				label = tx("不回答，直接放行")
			}
			if button(c, btnSecondary, label).Clicked() {
				s.mailDo(tx("没能撤回问题"), func() error { return s.App.DismissMail(m.ID) })
			}
		})
		if text := strings.TrimSpace(*draft); send && text != "" {
			*draft = ""
			answer(text)
		}
	})
}

// mailAsked says whom a question that holds work was asked, and why the
// user sees it.
func (s *Shell) mailAsked(m mailbox.Message) string {
	who := s.App.MailRecipient(m)
	switch {
	case m.Error != "":
		return fmt.Sprintf(tx("本来是问 %s 的，没有送到：%s"), who, m.Error)
	case !s.App.MailOn():
		return fmt.Sprintf(tx("本来是问 %s 的，但 agent 互发消息已经关掉，它回答不了"), who)
	case !m.Read.IsZero():
		return fmt.Sprintf(tx("本来是问 %s 的，它看过了，没有回答"), who)
	}
	return fmt.Sprintf(tx("本来是问 %s 的，等了很久还没有回答"), who)
}

// mailNews is a message to the user, with a line to write back.
func (s *Shell) mailNews(c *ui.Context, pal *palette, m mailbox.Message) {
	cardBox(c, pal, cardPlain).Key("mail:"+m.ID).Gap(8).Padding(12, 16).Children(func() {
		ui.Text(c, s.App.MailSender(m)).FontSize(13.5).Bold()
		if m.Subject != "" {
			ui.Text(c, m.Subject).FontSize(13)
		}
		markdown.View(c, m.Body, pal.md)
		at, err := mailbox.ParseAddr(m.From)
		answers := err == nil && at.Kind != mailbox.Host
		draft, send := s.inboxText("mail:"+m.ID), false
		if answers {
			send = textField(c, pal, draft, btnM, true).Label(tx("回复")).Placeholder(tx("回一句")).Submitted()
		}
		ui.Row(c).Key("answers").Gap(8).AlignItems(ui.Center).Children(func() {
			if answers {
				send = button(c, btnPrimary, tx("回复")).Clicked() || send
			}
			if button(c, btnSecondary, tx("知道了")).Clicked() {
				s.mailDo(tx("没能标为已读"), func() error { return s.App.ReadMail(m.ID) })
			}
		})
		if text := strings.TrimSpace(*draft); send && text != "" {
			*draft = ""
			s.mailDo(tx("没能回复"), func() error {
				if err := s.App.AnswerMail(m.ID, text); err != nil {
					return err
				}
				return s.App.ReadMail(m.ID)
			})
		}
	})
}

// mailAddr is a row's address, "" for one no mail reaches.
func mailAddr(r taskRow) string {
	switch {
	case r.tk != nil && r.v != nil:
		return mailbox.SessionAddr(r.v.ws.ID, r.tk.meta.ID)
	case r.bot != nil && strings.HasPrefix(r.key, "b:"):
		return mailbox.KindCard + ":" + r.id
	}
	return ""
}

var mailWords = map[string]string{
	mailbox.Status: "消息", mailbox.Question: "提问", mailbox.Gate: "等决定", mailbox.Handoff: "交接",
	mailbox.Done: "做完了", mailbox.MergeReady: "可以合并", mailbox.Escalation: "求助",
}

// mailTypeWord translates a message type at display.
func mailTypeWord(typ string) string {
	word, ok := mailWords[typ]
	if !ok {
		return typ
	}
	return tx(word)
}

// mailHowText translates what a wait says of its task at display. The
// wait's state is stored in Chinese and shared with paired devices.
func mailHowText(how string) string {
	switch how {
	case "":
		return ""
	case "卡片已经不在了":
		return tx("卡片已经不在了")
	case "报告完成":
		return tx("报告完成")
	case "对话已经不在了":
		return tx("对话已经不在了")
	case "任务已经不在了":
		return tx("任务已经不在了")
	case "已完成":
		return tx("已完成")
	case "失败了":
		return tx("失败了")
	case "已取消":
		return tx("已取消")
	case "还在做":
		return tx("还在做")
	}
	if subject, rest, ok := strings.Cut(how, "（消息 "); ok {
		if id, ok := strings.CutSuffix(rest, "）"); ok {
			return fmt.Sprintf(tx("%s（消息 %s）"), subject, id)
		}
	}
	if head, tail, ok := strings.Cut(how, "："); ok {
		return mailHowText(head) + tx("：") + tail
	}
	return tx(how)
}

// mailWhyText translates why a message has not arrived at display. App keeps
// the reason in Chinese for the mailbox journal and paired devices.
func mailWhyText(why string) string {
	switch why {
	case "":
		return ""
	case "已到那台设备，等对方空下来":
		return tx("已到那台设备，等对方空下来")
	case "正在送到那台设备":
		return tx("正在送到那台设备")
	case "等终端的输入框空下来：里面有没发出的内容":
		return tx("等终端的输入框空下来：里面有没发出的内容")
	case "对方在忙，等它这一轮结束":
		return tx("对方在忙，等它这一轮结束")
	case "对方现在收不了消息，等它恢复":
		return tx("对方现在收不了消息，等它恢复")
	case "马上送到":
		return tx("马上送到")
	case "那台设备的 Alcove 版本还没有信箱，更新后自动送达":
		return tx("那台设备的 Alcove 版本还没有信箱，更新后自动送达")
	}
	if rest, ok := strings.CutPrefix(why, "送不到："); ok {
		return tx("送不到：") + mailWhyText(rest)
	}
	if rest, ok := strings.CutPrefix(why, "等那台设备："); ok {
		return tx("等那台设备：") + mailWhyText(rest)
	}
	if rest, ok := strings.CutPrefix(why, "稍后再送："); ok {
		return tx("稍后再送：") + mailWhyText(rest)
	}
	return tx(why)
}

// mailShown is how many messages a task's detail shows, the newest.
const mailShown = 8

// rowMail is who a task wrote to, who wrote to it, and whom it waits for.
func (s *Shell) rowMail(c *ui.Context, pal *palette, r taskRow) {
	addr := mailAddr(r)
	now := s.mailNow()
	if addr == "" || now.changed == nil {
		return
	}
	if now.of != addr {
		now.of, now.mail, now.waits = addr, s.App.MailOf(addr), s.App.MailIn(s.mailTerms).Waits(addr)
	}
	t := c.Theme()
	for _, w := range now.waits {
		cardBox(c, pal, cardPlain).Key("wait:"+w.ID).Gap(4).Padding(8, 12).Children(func() {
			head := txn("在等 %d 个任务都结束", len(w.Tasks))
			if w.Any {
				head = txn("在等 %d 个任务里的任何一个", len(w.Tasks))
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, head).FontSize(12.5).FontWeight(500).Grow(1).MinWidth(0)
				if smallButton(c, btnGhost, tx("不等了")).Tooltip(tx("告诉它接着往下做")).Clicked() {
					s.mailDo(tx("没能结束等待"), func() error { return s.App.CancelWait(w.ID) })
				}
			})
			for _, x := range w.Tasks {
				ui.Text(c, x.Name+" · "+mailHowText(x.How)).FontSize(12).TextColor(t.TextMuted).MaxLines(2).Ellipsis("…")
			}
		})
	}
	if len(now.mail) == 0 {
		return
	}
	cardBox(c, pal, cardPlain).Key("mail-of").Gap(8).Padding(8, 12).Children(func() {
		ui.Text(c, txn("消息往来 · %d", len(now.mail))).FontSize(12.5).FontWeight(500)
		for _, m := range now.mail[max(0, len(now.mail)-mailShown):] {
			ui.Column(c).Key("mail:" + m.ID).Gap(2).Children(func() {
				line := fmt.Sprintf(tx("发给 %s"), s.App.MailRecipient(m))
				if m.To == mailbox.User {
					line = tx("发给你")
				}
				if m.From != addr {
					line = fmt.Sprintf(tx("%s 发来"), s.App.MailSender(m))
					if m.To != addr {
						line = fmt.Sprintf(tx("%s 发来，问 %s"), s.App.MailSender(m), s.App.MailRecipient(m))
					}
				}
				ui.Text(c, mailTypeWord(m.Type)+" · "+line+" · "+when(m.Created)).FontSize(12).TextColor(t.TextMuted).MaxLines(2).Ellipsis("…")
				ui.Text(c, mailTitle(m)).FontSize(12.5).MaxLines(3).Ellipsis("…").Tooltip(clip(m.Body, 600))
				ui.Text(c, s.mailState(m)).FontSize(12).TextColor(pal.subtle).MaxLines(2).Ellipsis("…")
				// Whoever was asked may never answer: the owner always can.
				if m.Task != "" && m.Asks() && m.Answered.IsZero() && m.Closed.IsZero() {
					ui.Row(c).Key("release").Children(func() {
						if smallButton(c, btnGhost, tx("不等回答，放行")).Tooltip(fmt.Sprintf(tx("「%s」接着往下做"), s.App.MailName(m.Task))).Clicked() {
							s.mailDo(tx("没能放行"), func() error { return s.App.DismissMail(m.ID) })
						}
					})
				}
			})
		}
	})
}

// mailState is how far a message got.
func (s *Shell) mailState(m mailbox.Message) string {
	switch {
	case !m.Answered.IsZero():
		return fmt.Sprintf(tx("已回答：%s"), clip(oneLine(m.Answer), 120))
	case !m.Closed.IsZero():
		return tx("已撤回")
	}
	if why := s.App.MailIn(s.mailTerms).Why(m); why != "" {
		return mailWhyText(why)
	}
	if m.Open() {
		if !m.Read.IsZero() {
			return tx("对方看过了，还没有回答")
		}
		return tx("已送达，等回答")
	}
	if !m.Read.IsZero() {
		return tx("已读")
	}
	return tx("已送达")
}

// mailStuck says over the board what waits for a device that does not
// answer.
func (s *Shell) mailStuck(c *ui.Context, pal *palette) {
	for _, l := range s.mailNow().links {
		if l.Why == "" {
			continue
		}
		text := fmt.Sprintf(tx("『%s』暂时收不到，有 %d 项在排队：%s"), l.Name, max(l.Queued, l.Awaiting), mailWhyText(l.Why))
		ui.Column(c).Key("mail-link:"+l.Device).Shrink(0).Padding(8, 12, 0).Children(func() {
			noteBar(c, pal, icClock, clip(text, 300), tx("现在重试"), func() { s.App.RetryMail(l.Device) })
		})
	}
}

// mailPref is the switch of the agents' mail.
func (s *Shell) mailPref(c *ui.Context, pal *palette) {
	prefRow(c, pal, tx("Agent 互发消息"), tx("在跑的 agent 可以互相提问、交接和等待，新启动的会话生效。"), func() {
		on := s.App.MailOn()
		if toggle(c, &on).Label(tx("让 agent 之间互相发消息")).Changed() {
			s.mailDo(tx("保存设置失败"), func() error { return s.App.SetMailOn(on) })
		}
	})
}
