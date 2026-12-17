package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/vault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// The password editors never bind to a conversation draft.
type vaultForm struct {
	owner                  *deskWindow
	ask                    *vaultAsk
	bind                   string
	visible                bool
	ws                     string
	input                  *string
	create, unlocked, busy bool
	master, repeat, secret string
	rows                   []vault.Entry
	edit, replace          bool
	entry                  vault.Entry
	kind                   int
	remove, err            string
	generation             int
}

var vaultKinds = []string{vault.Bearer, vault.Basic, vault.APIKey, vault.Password}

func (s *Shell) canVault(v *wsView, tk *taskView) bool {
	return s.App != nil && s.App.Vault != nil && v.ws.ID != "" && v.ws.OwnerName() == workspace.Personal && s.showsWorkMode(v, tk) && s.indexTask(v, tk)
}

func (s *Shell) openVault(v *wsView, input *string) {
	store := s.App.Vault
	if f := s.vault; f != nil {
		if f.owner != nil {
			f.owner.focus()
		}
		s.notice = tx("请先完成已打开的保险库表单")
		return
	}
	f := &vaultForm{owner: s.deskFrame, visible: true, ws: v.ws.ID, input: input, create: !store.Exists()}
	s.vault = f
	if store.Unlocked() {
		f.reload(store)
	}
}

func (f *vaultForm) reload(store *vault.Store) {
	rows, err := store.List(f.ws)
	*f = vaultForm{owner: f.owner, ask: f.ask, visible: true, ws: f.ws, input: f.input, rows: rows, unlocked: err == nil, generation: f.generation + 1}
	if err != nil {
		f.err = tx(err.Error())
	}
}

func (s *Shell) unlockVault(f *vaultForm) {
	if f.create && f.master != f.repeat {
		f.err = tx("两次输入的主密码不一致")
		return
	}
	key := []byte(f.master)
	f.master, f.repeat, f.err = "", "", ""
	f.generation++
	f.busy = true
	store := s.App.Vault
	open := store.Unlock
	if f.create {
		open = store.Create
	}
	go func() {
		err := open(key)
		clear(key)
		s.post(func() {
			if f != s.vault {
				if err == nil {
					store.Lock()
				}
				return
			}
			f.busy = false
			if err != nil {
				f.err = tx(err.Error())
				return
			}
			f.reload(store)
			if f.ask != nil && f.ask.review.UnlockOnly && f.unlocked {
				s.closeVault(true)
				return
			}
			if f.ask == nil && len(f.rows) == 0 {
				f.startEdit(vault.Entry{})
			}
		})
	}()
}

func (f *vaultForm) startEdit(e vault.Entry) {
	f.entry, f.kind = e, max(0, slices.Index(vaultKinds, e.Auth))
	f.edit, f.replace = true, e.Name != ""
	f.err, f.remove, f.secret = "", "", ""
	f.generation++
}

func (s *Shell) vaultComposer(c *ui.Context, pal *palette, f *vaultForm, stop func()) {
	f.visible = true
	store := s.App.Vault
	if f.unlocked {
		c.After(time.Second)
		if !store.Unlocked() {
			*f = vaultForm{owner: f.owner, ask: f.ask, visible: true, ws: f.ws, input: f.input, generation: f.generation + 1, err: vault.ErrLocked.Error()}
		}
	}
	open := true
	accepted := false
	_, height := c.Size()
	box := cardBox(c, pal, cardPlain).Key("vault").Width(pal.chatW()).MaxWidthPercent(100).AlignSelf(ui.Center).Label(tx("保险库"))
	castShadow(box, pal, shadowRest)
	box.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Padding(16, 20, 12).Gap(8).Children(func() {
			ui.Icon(c, icShield).Size(16, 16).TextColor(c.Theme().Accent)
			title := tx("保险库")
			if f.ask != nil {
				title = tx("Index 需要凭证 · ") + f.ask.review.Entry.Name
				if f.ask.review.UnlockOnly {
					title = tx("解锁保险库 · ") + f.ask.review.Entry.Name
				}
			}
			ui.Text(c, title).FontSize(15).FontWeight(600).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
			ui.Spacer(c)
			if stop != nil && smallButton(c, btnGhost, tx("停止任务")).Clicked() {
				open = false
				stop()
			}
			if f.unlocked && smallButton(c, btnGhost, tx("立即锁定")).Clicked() {
				store.Lock()
				open = false
			}
			if !f.busy && iconButton(c, pal, icClose, tx("关闭保险库"), false).Clicked() {
				open = false
			}
		})
		if !open {
			return
		}
		ui.Scroll(c).Key(f.generation).MaxHeight(max(140, min(420, height*0.55))).MinHeight(0).Shrink(1).Children(func() {
			ui.Column(c).Key(struct {
				Form *vaultForm
				Gen  int
			}{f, f.generation}).Padding(0, 20, 16).Gap(12).Children(func() {
				note := func(text string) { ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted) }
				field := func(label, hint string, p *string, hidden bool) {
					ui.Column(c).Key(label).Gap(4).Children(func() {
						ui.Text(c, label).FontSize(13).FontWeight(500)
						in := textField(c, pal, p, btnM, !f.busy).Label(fmt.Sprintf(tx("%s输入框"), label)).Placeholder(hint)
						if hidden {
							in.Password()
						}
					})
				}
				switch {
				case !f.unlocked:
					action := tx("解锁")
					if f.create {
						action = tx("创建保险库")
						note(tx("凭证加密保存在本机，仅供当前工作区使用。请记住主密码，丢失后无法找回。"))
					} else {
						note(tx("输入本机保险库的主密码。闲置 15 分钟后自动锁定。"))
					}
					field(tx("主密码"), tx("至少 12 个字符"), &f.master, true)
					if f.create {
						field(tx("确认主密码"), tx("再次输入主密码"), &f.repeat, true)
					}
					if f.busy {
						ui.Spinner(c)
					} else if usableButton(c, btnPrimary, action, f.master != "").Clicked() {
						s.unlockVault(f)
					}
				case f.ask != nil:
					accepted, open = f.collect(c, store, note, field)
				case f.bind != "":
					note(fmt.Sprintf(tx("为「%s」绑定固定地址。调用时仍需你确认。"), f.bind))
					field(tx("HTTPS 接口地址"), "https://api.example.com/orders", &f.entry.URL, false)
					if button(c, btnPrimary, tx("绑定地址")).Clicked() {
						if err := store.Bind(f.ws, f.bind, strings.TrimSpace(f.entry.URL)); err != nil {
							f.err = tx(err.Error())
						} else {
							f.reload(store)
						}
					}
				case f.edit:
					note(tx("只有名称会插入聊天。每次调用前，你都可以检查请求地址。"))
					if f.replace {
						ui.Text(c, fmt.Sprintf(tx("更新「%s」"), f.entry.Name)).FontWeight(600)
					} else {
						field(tx("凭证名称"), tx("例如 订单查询"), &f.entry.Name, false)
					}
					field(tx("HTTPS 接口地址"), tx("可选，仅保存时留空"), &f.entry.URL, false)
					segmentPick(c, pal, "vault-kind", tx("凭证类型"), &f.kind, tx("Bearer 令牌"), tx("账号密码"), "X-API-Key", tx("密码"))
					f.fields(vaultKinds[f.kind], field)
					ui.Row(c).Gap(8).Wrap().Justify(ui.End).Children(func() {
						if button(c, btnSecondary, tx("取消")).Clicked() {
							open = false
							return
						}
						save := usableButton(c, btnSecondary, tx("保存凭证"), f.secret != "").Clicked()
						insert := usableButton(c, btnPrimary, tx("保存并插入"), f.secret != "" && strings.TrimSpace(f.entry.URL) != "").Clicked()
						if save || insert {
							e := f.entry
							e.Name, e.URL, e.Auth = strings.TrimSpace(e.Name), strings.TrimSpace(e.URL), vaultKinds[f.kind]
							if e.Auth != vault.Basic {
								e.User = ""
							}
							value := []byte(f.secret)
							err := store.Save(f.ws, e, value, f.replace)
							clear(value)
							if err != nil {
								f.err = tx(err.Error())
							} else if insert {
								f.insert(e.Name)
								open = false
							} else {
								f.reload(store)
							}
						}
					})
				default:
					note(tx("仅限当前工作区 · 闲置 15 分钟后自动锁定。插入名称后，发送消息让 Index 申请调用。"))
					for _, e := range f.rows {
						ui.Column(c).Key(e.Name).Gap(4).Padding(12).Radius(radL).Border(1, pal.hairline).Children(func() {
							ui.Text(c, e.Name).FontSize(14).FontWeight(600)
							if e.URL == "" {
								note(e.Auth + tx(" · 仅保存"))
							} else {
								note(e.Auth + "   ·   GET " + e.URL)
							}
							ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
								if f.remove == e.Name {
									if smallButton(c, btnSecondary, tx("取消")).Clicked() {
										f.remove = ""
									}
									if smallButton(c, btnDanger, tx("确认删除")).Clicked() {
										if err := store.Delete(f.ws, e.Name); err != nil {
											f.err = tx(err.Error())
										} else {
											f.reload(store)
										}
									}
									return
								}
								if e.URL == "" {
									if smallButton(c, btnSecondary, tx("绑定地址")).Clicked() {
										f.bind = e.Name
										f.generation++
									}
								} else if smallButton(c, btnSecondary, tx("插入名称")).Clicked() {
									f.insert(e.Name)
									open = false
								}
								if smallButton(c, btnGhost, tx("更新")).Clicked() {
									f.startEdit(e)
								}
								if smallButton(c, btnGhost, tx("删除")).Clicked() {
									f.remove = e.Name
								}
							})
						})
					}
					if button(c, btnPrimary, tx("添加凭证")).Clicked() {
						f.startEdit(vault.Entry{})
					}
				}
				if f.err != "" {
					errorNote(c, f.err)
				}
			})
		})
	})
	if !open && !f.busy {
		s.closeVault(accepted)
	}
}

func (s *Shell) closeVault(ok bool) {
	f := s.vault
	if f.ask != nil {
		f.ask.finish(ok)
	}
	*f = vaultForm{}
	s.vault = nil
}

type vaultField func(label, hint string, p *string, hidden bool)

// The runtime selects a credential kind. The client owns the labels, field
// count, masking and submission, including which values are never returned.
func (f *vaultForm) fields(kind string, field vaultField) {
	label := tx("密钥")
	switch kind {
	case vault.Basic:
		field(tx("用户名"), tx("HTTP Basic 账号"), &f.entry.User, false)
		label = tx("密码")
	case vault.Password:
		label = tx("密码")
	case vault.Bearer:
		label = tx("令牌")
	}
	field(label, tx("加密保存在本机"), &f.secret, true)
}

func (f *vaultForm) collect(c *ui.Context, store *vault.Store, note func(string), field vaultField) (accepted, open bool) {
	e := f.ask.review.Entry
	if e.URL != "" {
		note(tx("请核对接口 · GET ") + e.URL)
	}
	note(tx("保存后，Index 只收到凭证名称。每次使用都需要你确认。"))
	for _, row := range f.rows {
		if row.Name != e.Name {
			continue
		}
		if row.Auth != e.Auth || e.URL != "" && row.URL != e.URL {
			errorNote(c, tx("已有同名凭证，类型或地址不同。请取消后使用其他名称。"))
			return false, !button(c, btnSecondary, tx("取消")).Clicked()
		}
		note(tx("本工作区已有匹配的凭证，无需重新输入。"))
		if button(c, btnPrimary, tx("使用已有凭证")).Clicked() {
			return true, false
		}
		return false, true
	}
	f.fields(e.Auth, field)
	open = true
	ui.Row(c).Gap(8).Wrap().Justify(ui.End).Children(func() {
		if button(c, btnSecondary, tx("取消")).Clicked() {
			open = false
			return
		}
		if usableButton(c, btnPrimary, tx("保存并继续"), f.secret != "").Clicked() {
			e.User = f.entry.User
			secret := []byte(f.secret)
			err := store.Save(f.ws, e, secret, false)
			clear(secret)
			if err != nil {
				f.err = tx(err.Error())
				return
			}
			accepted, open = true, false
		}
	})
	return accepted, open
}

func (f *vaultForm) insert(name string) {
	text := "请调用 alcove_vault_get，使用保险库凭证「" + name + "」。"
	if *f.input != "" {
		text = *f.input + "\n\n" + text
	}
	setDraft(f.input, text)
}

type vaultAsk struct {
	task   *taskView
	ctx    context.Context
	review vault.Review
	answer chan bool
	turn   time.Time
}

func (ask *vaultAsk) finish(ok bool) {
	if ask.task.vaultAsk == ask {
		ask.task.vaultAsk = nil
		ask.answer <- ok
	}
}

// ConfirmVault is local-only. The ordinary approval broker also accepts
// remote answers, so vault requests never enter that broker or transcript.
func (s *Shell) ConfirmVault(ctx context.Context, r vault.Review) bool {
	ask := &vaultAsk{ctx: ctx, review: r, answer: make(chan bool, 1)}
	var tk *taskView
	s.now(func() {
		v := s.views[r.Workspace]
		if v == nil || ctx.Err() != nil {
			return
		}
		t := v.tasks[r.Session]
		if t == nil || t.vaultAsk != nil || !s.canReviewVault(v, t) {
			return
		}
		tk = t
		ask.task = t
		ask.turn = t.turnAt
		t.vaultAsk = ask
	})
	if tk == nil {
		return false
	}
	defer s.now(func() {
		if s.vault != nil && s.vault.ask == ask {
			s.closeVault(false)
		}
		if tk.vaultAsk == ask {
			tk.vaultAsk = nil
		}
	})
	select {
	case ok := <-ask.answer:
		return ok
	case <-ctx.Done():
		return false
	}
}

func (s *Shell) canReviewVault(v *wsView, t *taskView) bool {
	tier := s.taskPermission(v, t)
	return s.canVault(v, t) && t.session.Running() && !t.stopping && tier != permission.Plan && tier != permission.ReadOnly
}

func (s *Shell) vaultCard(c *ui.Context, pal *palette, v *wsView, t *taskView) {
	ask := t.vaultAsk
	if ask == nil {
		return
	}
	answer := ask.finish
	if ask.ctx.Err() != nil || !s.canReviewVault(v, t) || !t.turnAt.Equal(ask.turn) || !ask.review.Collect && !ask.review.UnlockOnly && !s.App.Vault.Unlocked() {
		if s.vault != nil && s.vault.ask == ask {
			s.closeVault(false)
		}
		answer(false)
		return
	}
	r := ask.review
	if r.UnlockOnly && (s.vault == nil || s.vault.ask != ask) && s.App.Vault.Unlocked() {
		answer(true)
		return
	}
	if r.Collect || r.UnlockOnly {
		if s.vault == nil {
			s.openVault(v, &t.input)
			s.vault.ask = ask
		}
		return
	}
	slip(c, pal, ask).Children(func() {
		deny, allow := tx("拒绝"), tx("允许一次")
		ui.Text(c, tx("保险库 · ")+r.Entry.Name+" · "+r.Entry.Auth).FontSize(14).FontWeight(600)
		ui.Text(c, "GET "+r.Entry.URL).FontSize(13).Selectable()
		if r.Preview != "" {
			deny, allow = tx("仅返回状态码"), tx("分享正文")
			ui.Text(c, tx("以下内容将进入对话，请先检查是否含敏感信息。")).FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Scroll(c).MaxHeight(144).Children(func() { ui.Text(c, r.Preview).FontSize(13).Selectable() })
		} else {
			ui.Text(c, tx("Alcove 将携带凭证请求此地址。返回的正文由你决定是否分享给 Index。")).FontSize(12).TextColor(c.Theme().TextMuted)
		}
		ui.Row(c).Gap(8).Children(func() {
			if button(c, btnSecondary, deny).Clicked() {
				answer(false)
			} else if button(c, btnPrimary, allow).Clicked() {
				answer(true)
			}
		})
	})
}
