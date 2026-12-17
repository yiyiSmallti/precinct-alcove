package shell

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
)

type chatLinkForm struct {
	cfg               connectors.Config
	keys              connectors.Keys
	allow, port, note string
	block, busy       bool
}

var chatLinkNames = map[string]string{connectors.Telegram: "Telegram", connectors.Slack: "Slack", connectors.Discord: "Discord", connectors.Feishu: "飞书", connectors.Webhook: "Webhook"}

func (s *Shell) loadChatLink(p string) {
	cfg, err := s.App.ChatLinks.Load(p)
	if err != nil {
		s.prefs.chatLink = chatLinkForm{cfg: connectors.Config{Platform: p}, note: err.Error()}
		return
	}
	if cfg.Bot == "" {
		cfg.Bot = bots.IndexID
	}
	s.prefs.chatLink = chatLinkForm{cfg: cfg, allow: strings.Join(cfg.Allow, ", "), block: !cfg.AllowSensitive, port: strconv.Itoa(cfg.Port)}
}

func (s *Shell) chatLinkSettings(c *ui.Context, pal *palette) {
	if s.isRemote() || s.App == nil || s.App.ChatLinks.Manager == nil {
		return
	}
	s.collapsibleGroup(c, pal, "other:chatLinks", "外部聊天", "在聊天平台与本机 Bot 对话", false, func() {
		f := &s.prefs.chatLink
		if f.cfg.Platform == "" {
			s.loadChatLink(connectors.Telegram)
		}
		prefRow(c, pal, "平台", "每个平台可连接一个账号。", func() {
			ui.Row(c).Gap(4).Wrap().Children(func() {
				for _, p := range connectors.Platforms {
					style := btnGhost
					if p == f.cfg.Platform {
						style = btnSecondary
					}
					if smallButton(c, style, chatLinkNames[p]).Disabled(f.busy).Clicked() && !f.busy && p != f.cfg.Platform {
						s.loadChatLink(p)
					}
				}
			})
		})
		p := f.cfg.Platform
		prefRow(c, pal, "本机 Bot", "私聊直接发送，群聊请 @机器人。不同发件人和线程各有独立会话。", func() {
			name := f.cfg.Bot
			choices := []string{bots.IndexID}
			labels := map[string]string{bots.IndexID: "Index"}
			for _, ct := range s.bots.contacts {
				if ct.Home != s.App.Identity.ID || ct.Status == "disabled" || ct.Source == bots.SourceLocalAgent || ct.Source == bots.SourceOrg || strings.HasPrefix(ct.ID, "org:") {
					continue
				}
				if ct.ID != bots.IndexID {
					choices = append(choices, ct.ID)
				}
				labels[ct.ID] = ct.Name
			}
			if labels[name] != "" {
				name = labels[name]
			}
			button(c, btnSecondary, name).Disabled(f.busy).PopoverMenuButton(func(m *ui.Menu) {
				for _, id := range choices {
					if m.Item(labels[id]).Radio(id == f.cfg.Bot).Chosen() {
						f.cfg.Bot = id
					}
				}
			})
		})
		field := func(label, hint string, dest *string, secret bool) {
			prefRow(c, pal, label, hint, func() {
				in := textField(c, pal, dest, btnM, !f.busy).Label(label).Grow(1)
				if secret {
					in.Password().Placeholder("已保存的凭据留空即可沿用")
				}
			})
		}
		ownerHint := "平台数字 ID，请勿填昵称。"
		switch p {
		case connectors.Telegram:
			field("Bot Token", "使用 BotFather 的令牌，长轮询需要停用其他轮询和 Webhook。", &f.keys.Token, true)
		case connectors.Slack:
			ownerHint = "填写 Slack 成员 ID。"
			field("Bot Token", "需要 chat:write，订阅 app_mention 和 message.im。", &f.keys.Token, true)
			field("应用令牌", "开启 Socket Mode，使用有 connections:write 权限的 xapp 令牌。", &f.keys.Aux, true)
		case connectors.Discord:
			field("Bot Token", "开启 Gateway 消息事件，允许机器人在频道与帖子中发言。", &f.keys.Token, true)
		case connectors.Feishu:
			ownerHint = "填写此应用下的用户 open_id。"
			field("应用 ID", "开启机器人能力，订阅长连接接收消息事件。", &f.cfg.AppID, false)
			field("应用密钥", "飞书自建应用的 App Secret。", &f.keys.Token, true)
		case connectors.Webhook:
			ownerHint = "填写可信网关提供的 sender。持令牌者可声明任意身份，仅交给可信网关。"
			field("本机端口", "向 http://127.0.0.1:"+f.port+"/chat 发送 POST 请求。", &f.port, false)
			field("共享令牌", "至少 16 位。请求头使用 Authorization: Bearer 加空格和令牌。", &f.keys.Token, true)
			field("回调地址", "测试会发送测试事件。回调带 X-Alcove-Signature 签名。", &f.keys.Aux, true)
			prefRow(c, pal, "请求示例", "每条消息使用不同的 id。", func() {
				ui.Text(c, `{"id":"1","sender":"me","chat":"dm","thread":"a","text":"你好"}`).FontSize(12).Selectable().Grow(1).MinWidth(0)
			})
		}
		field("我的用户 ID", ownerHint+" 仅本人可审批。", &f.cfg.Owner, false)
		field("额外白名单", "留空仅本人可用。多个用户 ID 用逗号分隔，成员仅可对话和回答自己的问题。", &f.allow, false)
		prefRow(c, pal, "拦截敏感内容", "检测到已知密钥或敏感信息时拦截整条回复，包括审批和提问。群聊回复对群成员可见。", func() {
			toggle(c, &f.block).Label("拦截敏感内容").Disabled(f.busy)
		})
		prefRow(c, pal, "连接状态", s.App.ChatLinks.Status(p), func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if usableButton(c, btnSecondary, "测试连接", !f.busy).Clicked() {
						s.applyChatLink("test")
					}
					if usableButton(c, btnPrimary, "保存并启用", !f.busy).Clicked() {
						s.applyChatLink("save")
					}
					if f.cfg.Enabled && usableButton(c, btnSecondary, "停用", !f.busy).Clicked() {
						s.applyChatLink("disable")
					}
				})
				if f.busy {
					ui.Spinner(c)
				}
				if f.note != "" {
					ui.Text(c, f.note).FontSize(12).TextColor(pal.subtle).Selectable()
				}
			})
		})
	})
}
func (s *Shell) applyChatLink(action string) {
	f := &s.prefs.chatLink
	if f.busy {
		return
	}
	cfg := f.cfg
	cfg.Enabled = action != "disable"
	cfg.Owner = strings.TrimSpace(cfg.Owner)
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	cfg.Port, _ = strconv.Atoi(strings.TrimSpace(f.port))
	cfg.AllowSensitive = !f.block
	cfg.Allow = strings.FieldsFunc(f.allow, func(r rune) bool { return strings.ContainsRune(",， \t\n", r) })
	k := connectors.Keys{Token: strings.TrimSpace(f.keys.Token), Aux: strings.TrimSpace(f.keys.Aux)}
	f.busy = true
	f.note = ""
	go func() {
		var err error
		if action == "test" {
			err = s.App.ChatLinks.Test(context.Background(), cfg, k)
		} else {
			err = s.App.ChatLinks.Save(cfg, k)
		}
		s.post(func() {
			f.busy = false
			if err != nil {
				f.note = err.Error()
				return
			}
			if action == "test" {
				f.note = "连接测试通过"
				return
			}
			s.loadChatLink(cfg.Platform)
			if action == "disable" {
				f.note = "已停用，凭据已保留"
			} else {
				f.note = "已保存"
			}
		})
	}()
}
