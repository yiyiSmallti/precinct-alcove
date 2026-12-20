package shell

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
)

// 分享: skills out to a link in the user's own bucket or Gist, in from a link
// somebody else made, and the shares that are live. Both ways show every file
// first, and nothing is uploaded or installed before its button is pressed.

const (
	shareTabSend = iota
	shareTabReceive
	shareTabLive
)

// shareRow is one skill that can be shared.
type shareRow struct{ name, from, dir string }

// skillShareUI is the dialog's state.
type skillShareUI struct {
	*distribution
	tab int

	rows   []shareRow
	chosen map[string]bool // to share, by folder
	update string          // the share being updated, by ID
	plan   *app.SkillSharePlan
	name   string
	seen   bool // the findings were read and are fine

	link     string
	received *app.SharedSkills
	skip     map[string]bool // skills of the link left out

	shares []app.SkillShare
	stuck  string // the share whose 撤回 failed, by ID

	open string // the file shown, as skill/path
}

func (s *Shell) openSkillShare(tab int, sk *app.Skill) {
	st := &skillShareUI{distribution: newDistribution(tx("分享技能")), tab: tab, chosen: map[string]bool{}}
	s.skills.share = st
	s.reloadArtifactConfig()
	if sk != nil {
		st.chosen[sk.Dir] = true
	}
	s.loadShareRows(st)
	if sk != nil {
		s.planSkillShare(st)
	}
}

// loadShareRows lists what can be shared: this workspace's skills, the
// personal ones and the clients'. A plugin's go with their plugin.
func (s *Shell) loadShareRows(st *skillShareUI) {
	wsID := s.curWS
	go func() {
		var rows []shareRow
		have := map[string]bool{}
		add := func(r shareRow) {
			if !have[r.dir] {
				have[r.dir], rows = true, append(rows, r)
			}
		}
		own, err := s.App.Skills(wsID)
		for _, sk := range own {
			if sk.Scope != app.SkillPlugin {
				add(shareRow{sk.Name, scopeTitleOf(sk.Scope), sk.Dir})
			}
		}
		// A client's folder that cannot be read is said on 分发与 Git.
		clients, _ := s.App.ScanAgentSkills()
		for _, r := range clients {
			add(shareRow{r.Skill.Name, r.Target.Name, r.Skill.Dir})
		}
		shares, serr := s.App.SkillShares()
		s.post(func() {
			st.rows, st.shares = rows, shares
			if err == nil {
				err = serr
			}
			if err != nil {
				st.problem = describe(err)
			}
		})
	}()
}

// runSkillShare does work off the UI thread, with 取消, and done with its error after.
func (s *Shell) runSkillShare(st *skillShareUI, note string, work func(context.Context) error, done func()) {
	ctx, cancel := context.WithCancel(context.Background())
	st.busy, st.cancel, st.problem, st.note = true, cancel, "", note
	go func() {
		defer cancel()
		err := work(ctx)
		s.post(func() {
			st.busy, st.cancel, st.note = false, nil, ""
			if err != nil {
				st.problem = describe(err)
				return
			}
			done()
		})
	}()
}

// planSkillShare reads the chosen skills for review.
func (s *Shell) planSkillShare(st *skillShareUI) {
	var dirs []string
	for dir, on := range st.chosen {
		if on {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	wsID := s.curWS
	var plan *app.SkillSharePlan
	s.runSkillShare(st, tx("正在检查要分享的文件…"), func(context.Context) (err error) {
		plan, err = s.App.PlanSkillShare(wsID, dirs)
		return err
	}, func() {
		st.plan, st.seen, st.open = plan, false, ""
		if st.name == "" {
			st.name = plan.Bundles[0].Name
		}
		if i := st.live(st.update); i >= 0 && st.shares[i].Digest == plan.Digest {
			st.note = tx("内容和线上的一样，没有需要更新的。")
		}
	})
}

// live is where the share id is in the list, or -1.
func (st *skillShareUI) live(id string) int {
	return slices.IndexFunc(st.shares, func(v app.SkillShare) bool { return v.ID == id })
}

func (s *Shell) publishSkillShare(st *skillShareUI, cfg artifacts.PublishConfig) {
	plan, name, update := st.plan, st.name, st.update
	var share app.SkillShare
	var unread bool
	s.runSkillShare(st, tx("正在上传…"), func(ctx context.Context) (err error) {
		share, unread, err = s.App.PublishSkillShare(ctx, plan, name, cfg, update)
		return err
	}, func() {
		st.plan, st.update, st.name, st.chosen = nil, "", "", map[string]bool{}
		st.shares = slices.DeleteFunc(st.shares, func(v app.SkillShare) bool { return v.ID == share.ID })
		st.shares = append([]app.SkillShare{share}, st.shares...)
		st.tab, st.note = shareTabLive, tx("已分享，把链接发给别人就能安装。")
		if update != "" {
			st.note = tx("已更新，链接不变。")
		}
		if unread {
			st.problem = tx("已上传，但别人还打不开这个链接。请在存储服务里允许公开读取，或在发布设置里填写公开访问地址后重新分享。")
		}
	})
}

func (s *Shell) openSharedLink(st *skillShareUI) {
	link := st.link
	var got *app.SharedSkills
	var targets []app.AgentTarget
	wsID := s.curWS
	s.runSkillShare(st, tx("正在读取分享链接…"), func(ctx context.Context) (err error) {
		if got, err = s.App.OpenSkillShare(ctx, link); err != nil {
			return err
		}
		targets, err = s.App.SkillInstallTargets(wsID)
		return err
	}, func() {
		st.received, st.targets, st.picked, st.skip, st.open = got, targets, map[int]bool{}, map[string]bool{}, ""
	})
}

// OpenSkillLink shows what a share link holds, for review, after raise
// brings the window to the front: an alcove://skills/open link was opened.
func (s *Shell) OpenSkillLink(link string, raise func()) {
	s.post(func() {
		if raise != nil {
			raise()
		}
		s.page = pageSkills
		s.openSkillShare(shareTabReceive, nil)
		st := s.skills.share
		st.link = link
		s.openSharedLink(st)
	})
}

func (s *Shell) installSharedSkills(st *skillShareUI) {
	var report []string
	var bundles []*app.SkillBundle
	for _, b := range st.received.Bundles {
		if !st.skip[b.Name] {
			bundles = append(bundles, b)
		}
	}
	var targets []app.AgentTarget
	for i, t := range st.targets {
		if st.picked[i] {
			targets = append(targets, t)
		}
	}
	s.runSkillShare(st, tx("正在安装…"), func(context.Context) error {
		for _, t := range targets {
			for _, b := range bundles {
				backup, err := s.App.InstallSharedSkill(b, t)
				msg := tx("已安装")
				if err != nil {
					msg = describe(err)
				} else if backup != "" {
					msg = fmt.Sprintf(tx("已更新，原文件在 %s"), backup)
				}
				report = append(report, tx(t.Name)+" · "+b.Name+" · "+msg)
			}
		}
		return nil
	}, func() {
		st.received, st.link, st.note = nil, "", strings.Join(report, "\n")
		s.refreshSkills()
	})
}

func (s *Shell) retractSkillShare(st *skillShareUI, id string, forget bool) {
	s.runSkillShare(st, tx("正在撤回…"), func(ctx context.Context) error {
		if forget {
			return s.App.ForgetSkillShare(id)
		}
		err := s.App.RetractSkillShare(ctx, id)
		if err != nil {
			s.post(func() { st.stuck = id })
		}
		return err
	}, func() {
		st.shares = slices.DeleteFunc(st.shares, func(v app.SkillShare) bool { return v.ID == id })
		st.note = tx("已撤回，链接不能再打开。别人已经装好的不受影响。")
		if forget {
			st.note = tx("已删掉这条记录，线上的内容还在。")
		}
	})
}

func (s *Shell) skillShareDialog(c *ui.Context, pal *palette) {
	st := s.skills.share
	if st == nil {
		return
	}
	s.maybeLoadArtifactConfig()
	if s.artifacts.cfgOpen { // 发布设置, opened from here
		s.artifactConfigDialog(c, pal)
		return
	}
	st.dialog(c, pal, func() {
		switch {
		case st.plan != nil:
			s.shareReview(c, pal, st)
		case st.received != nil:
			s.receivedReview(c, pal, st)
		default:
			if segmentPick(c, pal, "skill-share-tab", tx("分享技能"), &st.tab, tx("分享给别人"), tx("从链接安装"), tx("已分享")) {
				st.problem, st.note = "", ""
				s.danger.close()
			}
			switch st.tab {
			case shareTabSend:
				s.sharePick(c, pal, st)
			case shareTabReceive:
				distributionHint(c, tx("粘贴别人给的分享链接（网页地址或 alcove:// 链接都行）。先看清里面有什么，再决定装不装。"))
				textField(c, pal, &st.link, btnM, true).Label(tx("分享链接")).Placeholder("https://")
			case shareTabLive:
				s.shareLive(c, pal, st)
			}
		}
	}, func() { s.shareFooter(c, st) }, func() { s.skills.share = nil })
}

// shareToggle is a row with a switch; it reports the new state.
func shareToggle(c *ui.Context, pal *palette, key, label, detail string, on bool) bool {
	row := ui.Row(c).Key(key).Gap(12).AlignItems(ui.Center).Radius(radL).Padding(4, 8).Cursor(ui.CursorPointer)
	if on {
		row.Background(pal.selected)
	} else if row.Hovered() {
		row.Background(pal.hover)
	}
	was := on
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, label).FontSize(13).FontWeight(500)
			distributionHint(c, detail)
		})
		toggle(c, &on).Label(fmt.Sprintf(tx("选择 %s"), label))
	})
	if on == was && row.Clicked() {
		on = !was
	}
	return on
}

func (s *Shell) sharePick(c *ui.Context, pal *palette, st *skillShareUI) {
	distributionHint(c, tx("选好技能后生成一个链接。别人在浏览器里打开能看到技能说明、文件和安全检查结果，装了 Alcove 的点「在 Alcove 中打开」或把链接粘进来就能安装。内容放在你自己的存储或 GitHub Gist 里，随时可以撤回。"))
	if st.update != "" {
		distributionHint(c, fmt.Sprintf(tx("正在更新「%s」，链接不变。"), st.name))
	}
	if len(st.rows) == 0 {
		distributionHint(c, tx("还没有可以分享的技能。"))
		return
	}
	ui.SearchField(c, &st.query).Label(tx("搜索要分享的技能")).Placeholder(tx("搜索技能"))
	for _, r := range st.rows {
		if st.chosen[r.dir] || st.match(r.name+" "+r.from) {
			st.chosen[r.dir] = shareToggle(c, pal, "share-pick:"+r.dir, r.name+" · "+tx(r.from), shortDir(r.dir), st.chosen[r.dir])
		}
	}
}

// shareTarget says where an upload goes, and what stops it.
func shareTarget(cfg artifacts.PublishConfig) (where, problem string) {
	switch cfg.Target {
	case artifacts.TargetS3:
		where = cfg.S3.Bucket
		if u, err := url.Parse(cfg.S3.Endpoint); err == nil {
			where = u.Host + "/" + cfg.S3.Bucket
		}
		where = fmt.Sprintf(tx("上传到 S3 存储 %s，拿到链接的人都能看到。"), where)
		if !cfg.HasS3Secret {
			problem = tx("还没有保存 S3 密钥，请在发布设置里补上。")
		}
	case artifacts.TargetGist:
		where = tx("上传到你的 GitHub Gist，不会列出来，但拿到链接的人都能看到。")
		if cfg.Gist.Public {
			where = tx("上传到你的公开 GitHub Gist，任何人都能搜到。")
		}
		if !cfg.HasGistToken {
			problem = tx("还没有保存 GitHub Token，请在发布设置里补上。")
		}
	default:
		problem = tx("还没有配置发布目标，请先在发布设置里选择 S3 存储或 GitHub Gist。")
	}
	return where, problem
}

// publicationWhere says where a live share is.
func publicationWhere(p artifacts.Publication) string {
	if p.Target == artifacts.TargetS3 {
		return tx("S3 存储") + " · " + p.Bucket
	}
	if p.Public != nil && *p.Public {
		return tx("公开 Gist")
	}
	return tx("不公开的 Gist")
}

func (s *Shell) shareReview(c *ui.Context, pal *palette, st *skillShareUI) {
	if i := st.live(st.update); i >= 0 {
		p := st.shares[i].Publication
		distributionHint(c, fmt.Sprintf(tx("会替换线上的内容（%s），链接不变。"), publicationWhere(p)))
		if p.Target == artifacts.TargetGist {
			distributionHint(c, tx("Gist 会留着旧版本。要彻底去掉里面的东西，请撤回后重新分享。"))
		}
	} else {
		where, problem := shareTarget(s.artifacts.cfg)
		distributionHint(c, where)
		if s.artifacts.cfgErr != "" {
			problem = tx(s.artifacts.cfgErr)
		}
		if problem != "" && (s.artifacts.cfgLoaded || s.artifacts.cfgErr != "") {
			errorNote(c, problem)
		}
	}
	ui.Column(c).Gap(4).Children(func() {
		ui.Text(c, tx("分享名称")).FontSize(12).TextColor(c.Theme().TextMuted)
		textField(c, pal, &st.name, btnM, true).Label(tx("分享名称"))
	})
	findings := func(title string, fill ui.Color, blocking bool, after func()) {
		ui.Column(c).Gap(4).Padding(8, 12).Radius(radL).Background(fill).Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(600)
			for _, f := range st.plan.Findings {
				if f.Blocking() != blocking {
					continue
				}
				at := f.Path
				if f.Line > 0 {
					at = fmt.Sprintf(tx("%s 第 %d 行"), f.Path, f.Line)
				}
				distributionHint(c, at+" · "+tx(f.Why))
			}
			after()
		})
	}
	if st.plan.Blocked() {
		findings(tx("发现了密钥或令牌，不能分享。请先把它们从文件里删掉，再点「重新检查」。"), c.Theme().Danger.Alpha(0.08), true, func() {})
	} else if len(st.plan.Findings) > 0 {
		findings(tx("这些地方可能有密钥，分享前请看一看"), pal.waitFill, false, func() {
			st.seen = shareToggle(c, pal, "share-seen", tx("我看过了，里面没有密钥"), "", st.seen)
		})
	}
	distributionHint(c, tx("下面是会公开的全部文件，拿到链接的人在浏览器里就能看到文件列表，在 Alcove 里能看到内容。隐藏文件不会上传。"))
	for _, b := range st.plan.Bundles {
		s.shareBundle(c, pal, st, b)
	}
}

func (s *Shell) receivedReview(c *ui.Context, pal *palette, st *skillShareUI) {
	got := st.received
	heading(c, got.Name, headingCard)
	host := got.Link
	if u, err := url.Parse(got.Link); err == nil {
		host = u.Host
	}
	src := fmt.Sprintf(tx("来自 %s"), host)
	if !got.CreatedAt.IsZero() {
		src += " · " + got.CreatedAt.Local().Format("2006-01-02 15:04")
	}
	distributionHint(c, src+"\n"+got.Link)
	scripts := 0
	for _, b := range got.Bundles {
		for _, f := range b.Files() {
			if f.Script {
				scripts++
			}
		}
	}
	warn := tx("技能会影响智能体怎么做事，只安装你信任的人给的。")
	if scripts > 0 {
		warn = fmt.Sprintf(tx("里面有 %d 个脚本，智能体可能会运行它们。只安装你信任的人给的。"), scripts)
	}
	ui.Column(c).Padding(8, 12).Radius(radL).Background(pal.waitFill).Children(func() {
		ui.Text(c, warn).FontSize(12.5).LineHeight(1.5)
	})
	for _, b := range got.Bundles {
		if len(got.Bundles) > 1 {
			st.skip[b.Name] = !shareToggle(c, pal, "receive-pick:"+b.Name, b.Name, "", !st.skip[b.Name])
		}
		s.shareBundle(c, pal, st, b)
	}
	sectionLabel(c, tx("安装到"))
	for i, t := range st.targets {
		st.choice(c, pal, i, tx(t.Name), shortDir(t.Skills), "")
	}
}

// shareBundle is one skill with every file in it; a text file opens under
// its row.
func (s *Shell) shareBundle(c *ui.Context, pal *palette, st *skillShareUI, b *app.SkillBundle) {
	const shown = 20 << 10
	t := c.Theme()
	files := b.Files()
	ui.Column(c).Key("share-bundle:"+b.Name).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Padding(12, 0).Gap(4).Children(func() {
		total := 0
		for _, f := range files {
			total += f.Size
		}
		ui.Text(c, b.Name).FontSize(13).FontWeight(600)
		distributionHint(c, b.Description)
		distributionHint(c, fmt.Sprintf(tx("%d 个文件 · %s"), len(files), artifactSize(total)))
		for _, f := range files {
			key := b.Name + "/" + f.Path
			row := ui.Row(c).Key("share-file:"+key).Gap(8).Height(28).Padding(0, 8).AlignItems(ui.Center).Radius(radM).Label(f.Path)
			if f.Text {
				row.Cursor(ui.CursorPointer).Focusable().Transition(fade)
				if st.open == key {
					row.Background(pal.selected)
				} else if row.Hovered() {
					row.Background(pal.hover)
				}
			}
			row.Children(func() {
				ui.Text(c, f.Path).FontSize(12).Font(pal.mono).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(f.Path)
				if f.Script {
					tag(c, pal, tx("脚本"))
				}
				ui.Text(c, artifactSize(f.Size)).FontSize(11.5).TextColor(t.TextMuted).Shrink(0)
			})
			if f.Text && row.Clicked() {
				if st.open == key {
					st.open = ""
				} else {
					st.open = key
				}
			}
			if st.open == key {
				text, cut := b.FileText(f.Path, shown)
				codeBox(c, pal, text, true)
				if cut {
					distributionHint(c, tx("文件较长，只显示开头。"))
				}
			}
		}
	})
}

func (s *Shell) shareLive(c *ui.Context, pal *palette, st *skillShareUI) {
	if len(st.shares) == 0 {
		distributionHint(c, tx("还没有分享过技能。"))
		return
	}
	for _, v := range st.shares {
		ui.Column(c).Key("share-live:"+v.ID).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Padding(12, 0).Gap(8).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, v.Name).FontSize(13).FontWeight(600)
				var names []string
				for _, sk := range v.Skills {
					names = append(names, sk.Name)
				}
				distributionHint(c, strings.Join(names, "、"))
				distributionHint(c, publicationWhere(v.Publication)+" · "+fmt.Sprintf(tx("%s 更新"), v.UpdatedAt.Local().Format("2006-01-02 15:04")))
				ui.Text(c, v.Publication.URL).FontSize(12).Font(pal.mono).SingleLine().Ellipsis("…").Selectable().Tooltip(v.Publication.URL)
			})
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				key, local := "skill-share-retract:"+v.ID, "skill-share-forget:"+v.ID
				switch {
				case s.danger.waiting(key):
					if removalButton(c, tx("确认撤回")).Clicked() && s.danger.press(key) {
						s.retractSkillShare(st, v.ID, false)
					}
				case s.danger.waiting(local):
					distributionHint(c, tx("只删掉这条记录，线上的内容还能打开，以后也不能再从 Alcove 撤回。"))
					if removalButton(c, tx("确认只删记录")).Clicked() && s.danger.press(local) {
						s.retractSkillShare(st, v.ID, true)
					}
				default:
					if s.CopyText != nil && smallButton(c, btnSecondary, tx("复制链接")).Label(fmt.Sprintf(tx("复制 %s 的链接"), v.Name)).Clicked() {
						s.CopyText(v.Publication.URL)
						st.problem, st.note = "", tx("已复制链接")
					}
					if smallButton(c, btnSecondary, tx("打开网页")).Label(fmt.Sprintf(tx("在浏览器里打开 %s"), v.Name)).Clicked() {
						c.OpenURL(v.Publication.URL)
					}
					if smallButton(c, btnSecondary, tx("更新…")).Label(fmt.Sprintf(tx("更新 %s"), v.Name)).Clicked() {
						st.update, st.name, st.chosen = v.ID, v.Name, map[string]bool{}
						for _, sk := range v.Skills {
							st.chosen[sk.Dir] = true
							// One from another workspace, or gone since, is
							// listed too, so that it can be left out.
							if !slices.ContainsFunc(st.rows, func(r shareRow) bool { return r.dir == sk.Dir }) {
								st.rows = append(st.rows, shareRow{sk.Name, "上次分享的位置", sk.Dir})
							}
						}
						st.tab = shareTabSend
						s.planSkillShare(st)
					}
					if smallButton(c, btnGhost, tx("撤回")).Label(fmt.Sprintf(tx("撤回 %s"), v.Name)).Clicked() {
						s.danger.press(key)
					}
					if st.stuck == v.ID && smallButton(c, btnGhost, tx("只删记录")).Clicked() {
						s.danger.press(local)
					}
					return
				}
				if smallButton(c, btnGhost, tx("取消")).Clicked() {
					s.danger.close()
				}
			})
		})
	}
}

func (s *Shell) shareFooter(c *ui.Context, st *skillShareUI) {
	back := func() bool {
		hit := button(c, btnSecondary, tx("返回")).Clicked()
		if hit {
			st.problem, st.note = "", ""
		}
		return hit
	}
	act := func(label string, ok bool) bool { return usableButton(c, btnPrimary, label, ok).Clicked() && ok }
	settings := func() {
		if button(c, btnSecondary, tx("发布设置")).Clicked() {
			s.openArtifactConfig()
		}
	}
	switch {
	case st.plan != nil:
		if back() {
			st.plan = nil
			if st.update == "" {
				st.name = "" // named after the next choice
			}
			return
		}
		if len(st.plan.Findings) > 0 && button(c, btnSecondary, tx("重新检查")).Clicked() {
			s.planSkillShare(st)
			return
		}
		ok := !st.plan.Blocked() && (len(st.plan.Findings) == 0 || st.seen)
		label := tx("确认更新")
		if st.update == "" {
			settings()
			_, problem := shareTarget(s.artifacts.cfg)
			ok = ok && problem == "" && s.artifacts.cfgLoaded
			label = tx("确认分享")
		}
		if act(label, ok) {
			s.publishSkillShare(st, s.artifacts.cfg)
		}
	case st.received != nil:
		if back() {
			st.received = nil
			return
		}
		n := 0
		for _, b := range st.received.Bundles {
			if !st.skip[b.Name] {
				n++
			}
		}
		if act(tx("确认安装"), n > 0 && len(st.picked) > 0) {
			s.installSharedSkills(st)
		}
	case st.tab == shareTabSend:
		if st.update != "" && button(c, btnSecondary, tx("取消更新")).Clicked() {
			st.update, st.name, st.chosen, st.problem, st.note = "", "", map[string]bool{}, "", ""
			return
		}
		settings()
		n := 0
		for _, on := range st.chosen {
			if on {
				n++
			}
		}
		if act(fmt.Sprintf(tx("下一步（%d）"), n), n > 0) {
			s.planSkillShare(st)
		}
	case st.tab == shareTabReceive:
		if act(tx("查看内容"), strings.TrimSpace(st.link) != "") {
			s.openSharedLink(st)
		}
	}
}
