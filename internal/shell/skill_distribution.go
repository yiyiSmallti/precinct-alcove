package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func (s *Shell) openSkillDistribution(sk *app.Skill) {
	d := newDistribution("技能分发")
	s.skills.distribution = d
	if sk != nil {
		s.reviewSkill(d, sk.Dir)
		return
	}
	s.scanSkills(d)
}

func (s *Shell) scanSkills(d *distribution) {
	d.busy = true
	go func() {
		rows, err := s.App.ScanAgentSkills()
		s.post(func() {
			d.skills, d.busy = rows, false
			if err != nil {
				d.problem = err.Error()
			}
		})
	}()
}

func (s *Shell) reviewSkill(d *distribution, dir string) {
	d.busy, d.problem, d.note = true, "", ""
	go func() {
		b, err := app.ReadSkillBundle(dir)
		s.post(func() {
			d.busy = false
			if err != nil {
				d.problem = err.Error()
				return
			}
			s.selectBundle(d, b, nil)
		})
	}()
}

func (s *Shell) selectBundle(d *distribution, b *app.SkillBundle, row *app.AgentSkill) {
	targets, err := s.App.AgentTargets()
	if err != nil {
		d.problem = err.Error()
		return
	}
	d.review, d.targets, d.update, d.note, d.problem = b, targets, row, "", ""
	d.picked = map[int]bool{}
}

func (s *Shell) fetchSkills(d *distribution, update *app.AgentSkill) {
	repo := d.repo
	ctx, cancel := context.WithCancel(context.Background())
	d.busy, d.cancel, d.problem, d.note = true, cancel, "", "正在读取 Git 仓库…"
	if update != nil && update.Origin.Share {
		d.note = tx("正在读取分享链接…")
	}
	go func() {
		defer cancel()
		var b *app.SkillBundle
		var list []*app.SkillBundle
		var note string
		var err error
		if update == nil {
			list, note, err = app.GitSkillBundles(ctx, repo)
		} else {
			b, err = s.App.CheckAgentSkillUpdate(ctx, *update)
		}
		s.post(func() {
			d.busy, d.cancel, d.note = false, nil, ""
			if err != nil {
				d.problem = err.Error()
				return
			}
			if update == nil {
				d.bundles, d.query, d.note = list, "", note
				return
			}
			if b == nil {
				d.note = update.Skill.Name + " 已是最新版本"
				return
			}
			s.selectBundle(d, b, update)
		})
	}()
}

func (s *Shell) checkSkillUpdates(d *distribution) {
	rows := d.skills
	ctx, cancel := context.WithCancel(context.Background())
	d.busy, d.cancel, d.problem, d.note = true, cancel, "", "正在检查更新…"
	go func() {
		defer cancel()
		found, err := s.App.CheckAgentSkillUpdates(ctx, rows)
		s.post(func() {
			d.busy, d.cancel, d.updates = false, nil, found
			d.note = fmt.Sprintf("%d 个技能有更新", len(found))
			if len(found) == 0 {
				d.note = "没有发现更新"
			}
			if err != nil {
				d.problem = err.Error()
			}
		})
	}()
}

func (s *Shell) removeSkill(d *distribution, row app.AgentSkill) {
	d.busy, d.removing, d.problem = true, "", ""
	go func() {
		err := s.App.RemoveAgentSkill(row)
		s.post(func() {
			d.busy = false
			if err != nil {
				d.problem = err.Error()
				return
			}
			d.note = "已将 " + row.Skill.Name + " 从 " + row.Target.Name + " 移到废纸篓"
			s.refreshSkills()
			s.scanSkills(d)
		})
	}()
}

func (s *Shell) skillDistribution(c *ui.Context, pal *palette) {
	d := s.skills.distribution
	if d == nil {
		return
	}
	d.dialog(c, pal, func() {
		if b := d.review; b != nil {
			heading(c, b.Name, headingCard)
			distributionHint(c, b.Description)
			if b.Origin.Repo != "" {
				distributionHint(c, b.Origin.Repo+" · "+b.Origin.Subdir+" · "+clipText(b.Origin.Commit, 12))
			}
			distributionHint(c, b.Summary()+"\n"+b.Contents())
			distributionHint(c, "仅处理普通文件，跳过隐藏项。技能可能包含脚本，安装前请确认来源，分享前请检查敏感内容。")
			if d.update != nil {
				distributionHint(c, "更新 "+d.update.Target.Name+" 中的 "+d.update.Skill.Dir+"，原目录将移至技能目录旁备份。本地文件有改动时会停止。")
				return
			}
			for i, t := range d.targets {
				if t.Skills == "" {
					continue
				}
				d.choice(c, pal, i, t.Name, t.Skills, "")
			}
			return
		}
		if len(d.bundles) == 0 {
			distributionHint(c, "从 Git 安装 · 先读取默认分支，选择技能后再安装。")
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				textField(c, pal, &d.repo, btnM, true).Label("Git 地址").Placeholder("HTTPS 地址、GitHub 用户/仓库或本地路径").Grow(1)
				if button(c, btnSecondary, "读取仓库").Clicked() {
					s.fetchSkills(d, nil)
				}
			})
		}
		ui.SearchField(c, &d.query).Label("搜索技能和客户端").Placeholder("搜索技能和客户端")
		if len(d.bundles) > 0 {
			for i, b := range d.bundles {
				if !d.match(b.Name + " " + b.Origin.Subdir) {
					continue
				}
				ui.Row(c).Key(fmt.Sprintf("repo-skill-%d", i)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, b.Name).FontSize(13).FontWeight(500)
						distributionHint(c, b.Origin.Subdir+" · "+b.Summary())
					})
					if smallButton(c, btnSecondary, "查看并安装").Clicked() {
						s.selectBundle(d, b, nil)
					}
				})
			}
			return
		}
		if len(d.skills) == 0 {
			distributionHint(c, "在各客户端的技能目录里没有找到 SKILL.md。")
		}
		for i, row := range d.skills {
			label := row.Target.Name + " · " + row.Skill.Name
			if !d.match(label + " " + row.Skill.Description) {
				continue
			}
			ui.Row(c).Key(fmt.Sprintf("local-skill-%d", i)).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, label).FontSize(13).FontWeight(500)
					distributionHint(c, row.Skill.Dir)
					if row.Origin.Repo != "" {
						distributionHint(c, row.Origin.Repo+" · "+clipText(row.Origin.Commit, 12))
					}
				})
				if d.removing == row.Skill.Dir {
					if smallButton(c, btnSecondary, "不移除").Clicked() {
						d.removing = ""
					}
					if smallButton(c, btnDanger, "确认移除").Label("确认移除 " + label).Clicked() {
						s.removeSkill(d, row)
					}
					return
				}
				if b := d.updates[row.Skill.Dir]; b != nil {
					if smallButton(c, btnPrimary, "更新…").Label("更新 " + label).Clicked() {
						s.selectBundle(d, b, &row)
					}
				} else if row.Origin.Repo != "" && smallButton(c, btnSecondary, "检查更新").Clicked() {
					s.fetchSkills(d, &row)
				}
				if smallButton(c, btnGhost, "移除").Label("移除 " + label).Clicked() {
					d.removing = row.Skill.Dir
				}
				if smallButton(c, btnSecondary, "安装或导出").Clicked() {
					s.reviewSkill(d, row.Skill.Dir)
				}
			})
		}
	}, func() {
		if d.review == nil {
			if len(d.bundles) > 0 {
				if button(c, btnSecondary, "返回本机").Clicked() {
					d.bundles = nil
					d.query = ""
				}
				return
			}
			if button(c, btnSecondary, "重新扫描").Clicked() {
				d.problem, d.note = "", ""
				s.scanSkills(d)
			}
			if slices.ContainsFunc(d.skills, func(r app.AgentSkill) bool { return r.Origin.Repo != "" }) && button(c, btnSecondary, "检查全部更新").Clicked() {
				s.checkSkillUpdates(d)
			}
			return
		}
		if button(c, btnSecondary, "返回").Clicked() {
			d.review, d.update, d.note, d.problem = nil, nil, "", ""
			if len(d.bundles) == 0 {
				s.scanSkills(d)
			}
			return
		}
		if s.SaveFile != nil && button(c, btnSecondary, "导出 ZIP").Clicked() {
			b := d.review
			d.busy = true
			go func() {
				path, err := s.SaveFile(b.Name + ".zip")
				if err == nil && path != "" {
					err = b.Export(path)
				}
				s.post(func() {
					d.busy, d.note, d.problem = false, "", ""
					if err != nil {
						d.problem = err.Error()
					} else if path != "" {
						d.note = "已导出到 " + path
					}
				})
			}()
		}
		label := fmt.Sprintf("确认安装（%d）", len(d.picked))
		if d.update != nil {
			label = "备份并更新"
		}
		ok := (len(d.picked) > 0 || d.update != nil) && !d.busy
		if usableButton(c, btnPrimary, label, ok).Clicked() && ok {
			s.installBundle(d)
		}
	}, func() { s.skills.distribution = nil })
}

func (s *Shell) installBundle(d *distribution) {
	b, update := d.review, d.update
	var targets []app.AgentTarget
	if update != nil {
		targets = []app.AgentTarget{update.Target}
	} else {
		for i, t := range d.targets {
			if d.picked[i] {
				targets = append(targets, t)
			}
		}
	}
	d.busy, d.note, d.problem = true, "", ""
	go func() {
		var report []string
		for _, t := range targets {
			backup, err := s.App.InstallAgentSkill(b, t, update)
			msg := "已安装 " + b.Name
			if err != nil {
				msg = err.Error()
			} else if backup != "" {
				msg = "已更新，原文件在 " + backup
			}
			report = append(report, t.Name+" · "+msg)
		}
		s.post(func() {
			for _, t := range targets {
				delete(d.updates, filepath.Join(t.Skills, b.Name))
			}
			d.note, d.review, d.update, d.bundles, d.query = strings.Join(report, "\n"), nil, nil, nil, ""
			s.refreshSkills()
			s.scanSkills(d)
		})
	}()
}
