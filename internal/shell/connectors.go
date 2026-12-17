package shell

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
)

// chatLinks is the 外部聊天 section: the connections, and the one being
// edited.
type chatLinks struct {
	loaded bool
	list   []connectors.Config
	form   *chatLinkForm
}

type chatLinkForm struct {
	cfg               connectors.Config
	keys              connectors.Keys
	allow, port, note string
	failed            bool // note is a problem
	block, busy       bool
	removing          bool   // the next click on 移除 does it
	unbinding         bool   // the next click on 解除绑定 does it
	owner             string // the owner last heard of, saved or claimed in the chat
}

var chatLinkNames = map[string]string{connectors.Telegram: "Telegram", connectors.Slack: "Slack", connectors.Discord: "Discord", connectors.Feishu: "飞书", connectors.Webhook: "Webhook"}

func chatLinkName(c connectors.Config) string {
	if c.Lark {
		return "Lark"
	}
	return chatLinkNames[c.Platform]
}

func editChatLink(cfg connectors.Config) *chatLinkForm {
	if cfg.Bot == "" {
		cfg.Bot = bots.IndexID
	}
	if cfg.Port == 0 {
		cfg.Port = connectors.DefaultPort
	}
	return &chatLinkForm{cfg: cfg, owner: cfg.Owner, allow: strings.Join(cfg.Allow, ", "), block: !cfg.AllowSensitive, port: strconv.Itoa(cfg.Port)}
}

// chatLinkBots are the bots a chat platform can reach, with their names.
func (s *Shell) chatLinkBots() (ids []string, names map[string]string) {
	ids, names = []string{bots.IndexID}, map[string]string{bots.IndexID: s.agentName()}
	for _, ct := range s.bots.contacts {
		if ct.ID == bots.IndexID || ct.Home != s.App.Identity.ID || ct.Status == "disabled" || ct.Source == bots.SourceLocalAgent || ct.Source == bots.SourceOrg || strings.HasPrefix(ct.ID, "org:") {
			continue
		}
		ids = append(ids, ct.ID)
		names[ct.ID] = ct.Name
	}
	return ids, names
}

// chatLinkField is a row whose explanation stands under the control: these
// are too long for the name column.
func chatLinkField(c *ui.Context, pal *palette, label, hint string, control func()) {
	prefRow(c, pal, label, "", func() {
		ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Children(control)
			ui.Text(c, hint).FontSize(11.5).TextColor(c.Theme().TextMuted)
		})
	})
}

func (s *Shell) chatLinkSettings(c *ui.Context, pal *palette) {
	if s.isRemote() || s.App == nil || s.App.ChatLinks.Manager == nil {
		return
	}
	p := &s.prefs.chatLinks
	if !p.loaded {
		p.loaded, p.list = true, s.App.ChatLinks.List()
		s.App.ChatLinks.OnChange(func() { s.post(func() {}) })
	}
	summary := "在聊天软件里和本机 Bot 对话"
	if len(p.list) > 0 {
		summary = fmt.Sprintf("%d 个连接", len(p.list))
	}
	s.collapsibleGroup(c, pal, "other:chatLinks", "外部聊天", summary, false, func() {
		ids, names := s.chatLinkBots()
		chatLinkField(c, pal, "连接", "用你自己创建的机器人账号，消息直接在这台电脑和平台之间收发。Alcove 打开时才会回复。", func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				for _, cfg := range p.list {
					s.chatLinkRow(c, pal, cfg, names)
				}
				busy := p.form != nil && p.form.busy
				ui.Row(c).Children(func() {
					button(c, btnSecondary, "添加连接…").Disabled(busy).PopoverMenuButton(func(m *ui.Menu) {
						for _, id := range connectors.Platforms {
							if m.Item(chatLinkNames[id]).Chosen() {
								p.form = editChatLink(connectors.Config{Platform: id})
							}
						}
					})
				})
			})
		})
		if p.form != nil {
			s.chatLinkEditor(c, pal, p.form, ids, names)
		}
	})
}

func (s *Shell) chatLinkRow(c *ui.Context, pal *palette, cfg connectors.Config, names map[string]string) {
	p := &s.prefs.chatLinks
	st := s.App.ChatLinks.Status(cfg.ID)
	bot := names[cfg.Bot]
	if bot == "" {
		bot = "Bot 已不可用"
	}
	ui.Row(c).Key("chatlink:" + cfg.ID).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, chatLinkName(cfg)+" · "+bot).FontSize(13).SingleLine().Ellipsis("…")
			text := st.Text
			if st.Connected && st.Owner == "" {
				text += "，等待绑定本人"
			}
			color := c.Theme().TextMuted
			if st.Connected {
				color = c.Theme().Success
			}
			ui.Text(c, text).FontSize(11.5).TextColor(color)
		})
		open := p.form != nil && p.form.cfg.ID == cfg.ID
		label := "编辑"
		if open {
			label = "收起"
		}
		usable := p.form == nil || !p.form.busy
		if smallUsableButton(c, btnSecondary, label, usable).Label(label+" "+chatLinkName(cfg)+" 连接").Clicked() && usable {
			if open {
				p.form = nil
			} else {
				p.form = editChatLink(cfg)
			}
		}
	})
}

func (s *Shell) chatLinkEditor(c *ui.Context, pal *palette, f *chatLinkForm, ids []string, names map[string]string) {
	saved := f.cfg.ID != ""
	var st connectors.Status
	if saved {
		st = s.App.ChatLinks.Status(f.cfg.ID)
		if st.Owner != "" && st.Owner != f.owner {
			// Claimed in the chat while the form was open. Only that fills the
			// field: one the user emptied stays empty.
			if f.cfg.Owner == f.owner {
				f.cfg.Owner = st.Owner
			}
			f.owner = st.Owner
			s.prefs.chatLinks.list = s.App.ChatLinks.List()
		}
	}
	field := func(label, hint string, dest *string, secret bool) {
		chatLinkField(c, pal, label, hint, func() {
			in := textField(c, pal, dest, btnM, !f.busy).Label(label).Grow(1)
			if secret {
				in.Password()
				if saved {
					in.Placeholder("已保存，留空不变")
				}
			}
		})
	}
	chatLinkField(c, pal, "本机 Bot", "私聊直接发消息，群里 @ 机器人。每个线程各是一个会话。", func() {
		name := names[f.cfg.Bot]
		if name == "" {
			name = "选择 Bot"
		}
		button(c, btnSecondary, name).Disabled(f.busy).PopoverMenuButton(func(m *ui.Menu) {
			for _, id := range ids {
				if m.Item(names[id]).Radio(id == f.cfg.Bot).Chosen() {
					f.cfg.Bot = id
				}
			}
		})
	})
	chatLinkField(c, pal, "能做什么", chatLinkLimits(), func() {
		ui.Text(c, "你的对话能用这个 Bot 的技能，也能读这台电脑的文件。改文件、运行命令和上网，要你在聊天里批准。").FontSize(13).Grow(1).MinWidth(0)
	})
	ownerHint := "留空也可以：保存后在私聊里发一次配对码，就绑定到你。"
	switch f.cfg.Platform {
	case connectors.Telegram:
		field("Bot Token", "在 Telegram 里找 @BotFather 创建机器人，复制它给的令牌。", &f.keys.Token, true)
	case connectors.Slack:
		field("Bot Token", "xoxb- 开头。权限：app_mentions:read、chat:write、im:history；事件：app_mention、message.im。再订阅 message.channels（权限 channels:history），线程里不 @ 也能接着聊。", &f.keys.Token, true)
		field("应用令牌", "xapp- 开头，权限 connections:write。应用里要开启 Socket Mode 和 Interactivity。", &f.keys.Aux, true)
	case connectors.Discord:
		field("Bot Token", "在开发者后台的 Bot 页复制。机器人需要发消息和创建帖子的权限。开启 Message Content Intent 后，帖子里不 @ 也能接着聊。", &f.keys.Token, true)
	case connectors.Feishu:
		field("应用 ID", "在开放平台创建自建应用并开启机器人能力。事件和回调都选长连接，订阅 im.message.receive_v1 和 card.action.trigger。", &f.cfg.AppID, false)
		field("应用密钥", "凭证页的 App Secret。", &f.keys.Token, true)
		chatLinkField(c, pal, "国际版 Lark", "应用建在 larksuite.com 时打开。", func() {
			toggle(c, &f.cfg.Lark).Label("国际版 Lark").Disabled(f.busy)
		})
	case connectors.Webhook:
		ownerHint = "你的网关在 sender 里填的你的标识。拿到共享令牌的人可以冒充任何人，只把它交给可信的网关。"
		field("本机端口", "向 http://127.0.0.1:"+strings.TrimSpace(f.port)+"/chat 发送 POST 请求。", &f.port, false)
		field("共享令牌", "至少 16 位，放在请求头 Authorization: Bearer 后面。回调也用它签名（X-Alcove-Signature）。", &f.keys.Token, true)
		field("回调地址", "Bot 的回复、提问和审批会发到这里。", &f.keys.Aux, true)
		chatLinkField(c, pal, "请求示例", "每条消息的 id 不能重复，thread 相同就是同一个会话。", func() {
			ui.Text(c, `{"id":"1","sender":"me","chat":"dm","thread":"a","text":"你好"}`).FontSize(12).Selectable().Grow(1).MinWidth(0)
		})
	}
	if st.PairCode != "" {
		chatLinkField(c, pal, "绑定本人", "在和机器人的私聊里发送上面这句话。绑定前它不回答任何人，配对码一小时内有效。", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, st.PairCode).FontSize(13).FontWeight(600).Selectable()
				if smallButton(c, btnSecondary, "复制").Label("复制配对码").Clicked() {
					s.copyText(st.PairCode)
				}
			})
		})
	}
	field("我的用户 ID", ownerHint, &f.cfg.Owner, false)
	if saved && f.owner != "" && f.cfg.Platform != connectors.Webhook {
		chatLinkField(c, pal, "绑错人了", "解除后谁都不能用，白名单也会清空。这里会给出新的配对码，发给机器人就重新绑定。", func() {
			label, variant := "解除绑定", btnSecondary
			if f.unbinding {
				label, variant = "确认解除绑定", btnDanger
			}
			if usableButton(c, variant, label, !f.busy).Clicked() {
				if f.unbinding {
					s.applyChatLink(f, "unbind")
				} else {
					f.unbinding = true
				}
			}
		})
	}
	field("白名单", "还允许谁用，填用户 ID，用逗号分隔。留空就只有你。他们只能对话，不能动这台电脑的文件，也不能审批。", &f.allow, false)
	if people := chatLinkStrangers(st.People, f.allow); len(people) > 0 {
		chatLinkField(c, pal, "想用的人", "发过消息但不在白名单里。加入后要保存才生效。", func() {
			ui.Row(c).Gap(8).Wrap().Children(func() {
				for _, who := range people {
					label := who.ID
					if who.Name != "" {
						label = who.Name + "（" + who.ID + "）"
					}
					if smallUsableButton(c, btnSecondary, "加入 "+label, !f.busy).Clicked() && !f.busy {
						f.allow = strings.TrimPrefix(strings.TrimSpace(f.allow)+", "+who.ID, ", ")
					}
				}
			})
		})
	}
	chatLinkField(c, pal, "敏感内容不外发", "回复、提问和审批里有密钥、密码这类内容时，整条拦下不发。群里的回复群成员都看得到。", func() {
		toggle(c, &f.block).Label("敏感内容不外发").Disabled(f.busy)
	})
	prefRow(c, pal, "", "", func() {
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).Wrap().Children(func() {
				save := "保存并启用"
				if f.cfg.Enabled {
					save = "保存"
				}
				if usableButton(c, btnPrimary, save, !f.busy).Label("保存连接").Clicked() {
					s.applyChatLink(f, "save")
				}
				if usableButton(c, btnSecondary, "测试连接", !f.busy).Clicked() {
					s.applyChatLink(f, "test")
				}
				if f.cfg.Enabled && usableButton(c, btnSecondary, "停用", !f.busy).Label("停用连接").Clicked() {
					s.applyChatLink(f, "disable")
				}
				if !saved {
					if usableButton(c, btnGhost, "取消", !f.busy).Label("取消添加连接").Clicked() {
						s.prefs.chatLinks.form = nil
					}
				} else if f.removing {
					if usableButton(c, btnDanger, "确认移除", !f.busy).Label("确认移除连接").Clicked() {
						s.applyChatLink(f, "remove")
					}
				} else if usableButton(c, btnGhost, "移除", !f.busy).Label("移除连接").Clicked() {
					f.removing = true
					f.note, f.failed = "移除会删掉保存的令牌和线程记录，平台上的机器人不受影响。", false
				}
			})
			if f.busy {
				ui.Spinner(c)
			}
			if f.note != "" {
				color := pal.subtle
				if f.failed {
					color = c.Theme().Danger
				}
				ui.Text(c, f.note).FontSize(12).TextColor(color).Selectable()
			}
		})
	})
}

// chatLinkLimits says what a chat with the bot cannot do by itself.
func chatLinkLimits() string {
	text := "它的记忆、待办、日程和编码任务由 Alcove 里的本体来做：你在聊天里批准后派过去，进展和结果发回同一个线程。"
	if !app.ChatCommands() {
		text += "这台电脑上，聊天里不能运行命令，因为没法保证命令碰不到别的 Bot 的记忆。"
	}
	return text
}

func chatLinkIDs(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(",，、; \t\n", r) })
}

// chatLinkStrangers are the latest people not on the list being edited.
func chatLinkStrangers(people []connectors.Person, allow string) []connectors.Person {
	listed := chatLinkIDs(allow)
	people = slices.DeleteFunc(slices.Clone(people), func(p connectors.Person) bool { return slices.Contains(listed, p.ID) })
	return people[:min(len(people), 5)]
}

func (s *Shell) applyChatLink(f *chatLinkForm, action string) {
	if f.busy {
		return
	}
	cfg := f.cfg
	cfg.Enabled = action != "disable"
	cfg.Owner = strings.TrimSpace(cfg.Owner)
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	cfg.Port, _ = strconv.Atoi(strings.TrimSpace(f.port))
	cfg.AllowSensitive = !f.block
	cfg.Allow = chatLinkIDs(f.allow)
	k := connectors.Keys{Token: strings.TrimSpace(f.keys.Token), Aux: strings.TrimSpace(f.keys.Aux)}
	f.busy, f.note, f.failed = true, "", false
	links := s.App.ChatLinks.Manager
	go func() {
		var note string
		var err error
		next := f
		switch action {
		case "test":
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if note, err = links.Test(ctx, cfg, k); err == nil {
				note = strings.TrimSpace("可以连接 " + note)
			}
		case "remove":
			err, next = links.Remove(cfg.ID), nil
		case "unbind":
			if cfg, err = links.Unbind(cfg.ID); err == nil {
				next = editChatLink(cfg)
				next.note = "已解除绑定"
				if !cfg.Enabled {
					next.note = "已解除绑定，启用连接后会给出新的配对码"
				}
			}
		default:
			if cfg, err = links.Save(cfg, k); err == nil {
				next = editChatLink(cfg)
				next.note = "已保存"
				if action == "disable" {
					next.note = "已停用，令牌还留着，可以随时再启用"
				}
			}
		}
		list := links.List()
		s.post(func() {
			p := &s.prefs.chatLinks
			p.list = list
			f.busy = false
			if err != nil {
				f.note, f.failed, f.removing, f.unbinding = err.Error(), true, false, false
				return
			}
			f.note = note
			if p.form == f {
				p.form = next
			}
		})
	}()
}
