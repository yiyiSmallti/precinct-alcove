package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

// prChoices is what the workbench holds for a new request's target, for
// editing a request and for comments on lines.
type prChoices struct {
	targets     []forge.Target
	target      string // the page of the repository a new request goes to; "" is origin
	reading     bool   // the targets are being read
	targetsRead bool
	targetsErr  string
	maintainers bool

	branches   []string
	branchesOf string // the repository branches are of
	branchNote string
	branchSeek string

	edited            *forge.PR // the request as it was when editing began
	editTitle, editIn string
	editBase          string

	labels    []forge.Label
	labelsOf  string // the request labels were read for
	labelNote string
	labelSeek string

	noApproval bool // merge without anyone's approval

	line     linediff.Line
	lineFile string // the file line is in, by the list it is from
	lineBody string
}

const prListMax = 12

// readTargets looks up, in the background, whether origin is a fork. The
// form is usable meanwhile: it goes to origin.
func (s *Shell) readTargets(v *wsView, tk *taskView) {
	d := tk.pr.desk
	if d.reading || d.targetsRead {
		return
	}
	d.reading = true
	ws, dir, repo := v.ws.ID, d.dir, d.repo
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out, err := app.ReadPRTargets(s.App, ctx, ws, dir, repo)
		s.post(func() {
			d.reading, d.targetsRead, d.targets, d.targetsErr = false, true, out.Targets, out.Note
			if err != nil {
				d.targetsErr = describe(err)
			}
			if d.base == "" && d.target == "" && len(d.targets) > 0 {
				d.base = d.targets[0].Base
			}
		})
	}()
}

// prTargets picks the repository a new request goes to, shown once there is
// more than one.
func (s *Shell) prTargets(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d := tk.pr.desk
	hint := func(text string) { ui.Text(c, text).FontSize(13).TextColor(pal.subtle).Selectable() }
	s.readTargets(v, tk)
	if d.reading {
		hint(tx("正在查看是否有上游仓库…"))
	}
	if d.targetsErr != "" {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			hint(tx("上游仓库没有读全：") + strings.TrimSpace(d.targetsErr))
			if smallUsableButton(c, btnGhost, tx("重试"), ready && !d.reading).Clicked() {
				d.targetsRead = false
			}
		})
	}
	if len(d.targets) < 2 {
		return
	}
	hint(tx("此仓库是 fork，可以把请求提交到上游仓库。"))
	ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx("目标仓库")).FontSize(13)
		for i, t := range d.targets {
			web := t.Web
			if i == 0 {
				web = ""
			}
			level := btnGhost
			if d.target == web {
				level = btnSecondary
			}
			if smallUsableButton(c.Key("target:"+t.Web), level, t.Name, ready).Clicked() && d.target != web {
				d.target, d.base = web, t.Base
				d.branches, d.branchesOf, d.branchSeek = nil, "", ""
				d.asked, d.found, d.sought = nil, nil, ""
				d.maintainers = false
			}
		}
	})
	if d.target != "" && d.repo.LetsMaintainersPush() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			toggle(c.Key("pr-maintainers"), &d.maintainers).Label(tx("允许上游维护者推送到此分支"))
			ui.Text(c, tx("允许上游维护者推送到此分支")).FontSize(13)
		})
	}
}

// prBranches picks a target branch from the repository's own. pr is the
// request being edited, nil for a new one.
func (s *Shell) prBranches(c *ui.Context, pal *palette, v *wsView, tk *taskView, pr *forge.PR, base *string, ready bool) {
	d := tk.pr.desk
	of := d.target
	if pr != nil {
		of = pr.URL
	}
	if of == "" {
		of = d.repo.Web
	}
	if d.branchesOf != of {
		ui.Row(c).Children(func() {
			if smallUsableButton(c, btnSecondary, tx("选择目标分支"), ready).Clicked() {
				q := forge.Request{Repo: d.repo, PR: pr, Action: "branches", Target: d.target}
				d.branchesOf, d.branches, d.branchNote = "", nil, ""
				q.Title = of
				s.runWorkbench(v, tk, q)
			}
		})
		return
	}
	textField(c.Key("pr-branch-seek"), pal, &d.branchSeek, btnM, true).Label(tx("筛选分支")).Placeholder(tx("筛选分支"))
	if d.branchNote != "" {
		ui.Text(c, d.branchNote).FontSize(13).TextColor(pal.subtle)
	}
	n := 0
	ui.Row(c).Gap(4).Wrap().Children(func() {
		for _, b := range d.branches {
			if !strings.Contains(strings.ToLower(b), strings.ToLower(strings.TrimSpace(d.branchSeek))) {
				continue
			}
			if n++; n > prListMax {
				continue
			}
			level := btnGhost
			if b == *base {
				level = btnSecondary
			}
			if smallUsableButton(c.Key("branch:"+b), level, b, ready).Clicked() {
				*base = b
			}
		}
	})
	if n == 0 {
		ui.Text(c, tx("没有找到分支")).FontSize(13).TextColor(pal.subtle)
	} else if n > prListMax {
		ui.Text(c, fmt.Sprintf(tx("还有 %d 个分支，输入名称筛选"), n-prListMax)).FontSize(13).TextColor(pal.subtle)
	}
}

// took keeps what a list read for the workbench answers.
func (d *prWorkbench) took(q forge.Request, out forge.Result) {
	switch q.Action {
	case "branches":
		d.branches, d.branchNote, d.branchesOf, d.branchSeek = out.Branches, out.Note, q.Title, ""
	case "labels":
		d.labels, d.labelNote, d.labelsOf, d.labelSeek = out.Labels, out.Note, q.PR.URL, ""
	}
}

// prEditable reports whether the forge lets the request's words be changed:
// a closed one only where that is of use.
func prEditable(pr *forge.PR) bool {
	return pr.State == "open" || pr.Forge != "bitbucket" && pr.Forge != "azure"
}

func (d *prWorkbench) startEdit(pr *forge.PR) {
	kept := *pr
	d.tab, d.edited = prEditTab, &kept
	d.editTitle, d.editIn, d.editBase = pr.Title, strings.ReplaceAll(pr.Body, "\r\n", "\n"), pr.Base
	d.branchesOf = ""
	d.err, d.note = "", ""
}

const prEditTab = "编辑"

func (s *Shell) prEdit(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d, pr := tk.pr.desk, tk.pr.pr
	if d.edited == nil || d.edited.URL != pr.URL {
		d.startEdit(pr)
	}
	was := d.edited
	textField(c.Key("pr-edit-title"), pal, &d.editTitle, btnM, true).Label(tx("标题")).Placeholder(tx("标题"))
	well(c, pal).Padding(8).Children(func() {
		bareArea(c.Key("pr-edit-body"), &d.editIn, 13, 6).Label(tx("说明")).Placeholder(tx("说明（可选）"))
	})
	if pr.State == "open" {
		textField(c.Key("pr-edit-base"), pal, &d.editBase, btnM, true).Label(tx("目标分支")).Placeholder(tx("目标分支"))
		s.prBranches(c, pal, v, tk, pr, &d.editBase, ready)
	}
	same := strings.TrimSpace(d.editTitle) == was.Title && strings.TrimSpace(d.editIn) == strings.TrimSpace(strings.ReplaceAll(was.Body, "\r\n", "\n")) && strings.TrimSpace(d.editBase) == was.Base
	filled := strings.TrimSpace(d.editTitle) != "" && strings.TrimSpace(d.editBase) != ""
	ui.Row(c).Gap(8).Children(func() {
		if smallUsableButton(c, btnPrimary, tx("保存修改"), ready && filled && !same).Clicked() {
			// Against the words the user started from, not a later read of them.
			from := *pr
			from.Title, from.Body, from.Base = was.Title, was.Body, was.Base
			d.ask("edit", &from, forge.Comment{}, forge.Check{})
			d.pending.Title, d.pending.Body, d.pending.Base = strings.TrimSpace(d.editTitle), d.editIn, strings.TrimSpace(d.editBase)
		}
		if smallButton(c, btnGhost, tx("放弃修改")).Clicked() {
			drop := func() { d.edited, d.tab = nil, "" }
			if same {
				drop()
				return
			}
			s.ask = &askBox{
				title: tx("放弃对这个 PR 的修改？"),
				body:  tx("改过的标题、说明和目标分支会丢失。"),
				ok:    tx("放弃修改"),
				run:   drop,
			}
		}
	})
	if d.repo.HasLabels() {
		ui.Box(c).Height(1).Background(pal.hairline)
		s.prLabels(c, pal, v, tk, ready)
	}
}

func (s *Shell) prLabels(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d, pr := tk.pr.desk, tk.pr.pr
	hint := func(text string) { ui.Text(c, text).FontSize(13).TextColor(pal.subtle) }
	ask := func(action string, l forge.Label) {
		d.ask(action, pr, forge.Comment{}, forge.Check{})
		d.pending.Label = l
	}
	ui.Text(c, tx("标签")).FontSize(13).FontWeight(600)
	if len(pr.Labels) == 0 {
		hint(tx("还没有标签"))
	}
	for _, l := range pr.Labels {
		ui.Row(c).Key("label:" + l.Name).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, l.Name).FontSize(13).Selectable()
			if smallUsableButton(c, btnGhost, tx("移除"), ready).Label(fmt.Sprintf(tx("移除 %s"), l.Name)).Clicked() {
				ask("unlabel", l)
			}
		})
	}
	text := strings.TrimSpace(d.labelSeek)
	if !d.repo.ListsLabels() { // Azure keeps no list to choose from
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			textField(c.Key("pr-label"), pal, &d.labelSeek, btnM, true).Label(tx("新标签")).Placeholder(tx("新标签")).Grow(1).MinWidth(0)
			if smallUsableButton(c, btnSecondary, tx("添加"), ready && text != "").Clicked() {
				ask("label", forge.Label{Name: text})
			}
		})
		return
	}
	if d.labelsOf != pr.URL {
		ui.Row(c).Children(func() {
			if smallUsableButton(c, btnSecondary, tx("添加标签"), ready).Clicked() {
				s.runWorkbench(v, tk, forge.Request{Repo: d.repo, PR: pr, Action: "labels"})
			}
		})
		return
	}
	textField(c.Key("pr-label-seek"), pal, &d.labelSeek, btnM, true).Label(tx("筛选标签")).Placeholder(tx("筛选标签"))
	if d.labelNote != "" {
		hint(d.labelNote)
	}
	n := 0
	ui.Row(c).Gap(4).Wrap().Children(func() {
		for _, l := range d.labels {
			if slices.ContainsFunc(pr.Labels, func(has forge.Label) bool { return has.Name == l.Name }) || !strings.Contains(strings.ToLower(l.Name), strings.ToLower(text)) {
				continue
			}
			if n++; n > prListMax {
				continue
			}
			if smallUsableButton(c.Key("add:"+l.Name), btnGhost, l.Name, ready).Label(fmt.Sprintf(tx("添加 %s"), l.Name)).Clicked() {
				ask("label", l)
			}
		}
	})
	if n == 0 {
		hint(tx("没有可添加的标签"))
	} else if n > prListMax {
		hint(fmt.Sprintf(tx("还有 %d 个标签，输入名称筛选"), n-prListMax))
	}
}

// prAutoBitbucket is the merge Alcove does itself, as Bitbucket has none.
func (d *prWorkbench) prAutoBitbucket(c *ui.Context, pal *palette, pr *forge.PR, ready bool) {
	hint := func(text string) { ui.Text(c, text).FontSize(13).LineHeight(1.45).TextColor(pal.subtle).Selectable() }
	ask := func(op string) {
		d.ask(op, pr, forge.Comment{}, forge.Check{})
	}
	if pr.Auto {
		if pr.AutoWait != "" {
			hint(tx("自动合并还在等：") + tx(pr.AutoWait))
		}
		ui.Row(c).Children(func() {
			if smallUsableButton(c, btnSecondary, tx(prActionNames["cancelAuto"]), ready).Clicked() {
				ask("cancelAuto")
			}
		})
		return
	}
	hint(tx("Bitbucket 没有自动合并，可以由 Alcove 在检查通过后合并。"))
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		wait := !d.noApproval
		toggle(c.Key("pr-approval"), &wait).Label(tx("有人批准后才合并"))
		d.noApproval = !wait
		ui.Text(c, tx("有人批准后才合并")).FontSize(13)
	})
	ui.Row(c).Children(func() {
		if smallUsableButton(c, btnSecondary, tx(prActionNames["auto"]), ready && pr.Head != "").Clicked() {
			ask("auto")
		}
	})
}

// prFileDiff is one file's diff, a line of which can be clicked to comment
// on it.
func (s *Shell) prFileDiff(c *ui.Context, pal *palette, v *wsView, tk *taskView, item forge.Item, key string, ready bool) {
	d, pr := tk.pr.desk, tk.pr.pr
	draw := diffDraw{lines: linediff.Patch(item.Detail), path: relTo(d.dir, item.Path), noHead: true, dir: d.dir, ws: v.ws.ID, key: key, fold: diffFold}
	if pr.State == "open" {
		draw.pick = func(l linediff.Line) {
			d.lineFile, d.line, d.lineBody = key, l, ""
		}
		draw.label = func(l linediff.Line) string { return fmt.Sprintf(tx("评论第 %d 行"), l.Number()) }
		if d.lineFile == key {
			draw.ground = func(l linediff.Line) ui.Color {
				if l.Old == d.line.Old && l.New == d.line.New {
					return pal.selected
				}
				return ui.Transparent
			}
			draw.afterAll = func() {
				ui.Column(c).Padding(8, 0, 4).Gap(8).Children(func() {
					ui.Text(c, fmt.Sprintf(tx("评论第 %d 行"), d.line.Number())).FontSize(13).FontWeight(600)
					well(c, pal).Padding(8).Children(func() {
						bareArea(c.Key("pr-line-body"), &d.lineBody, 13, 3).Label(tx("输入评论")).Placeholder(tx("输入评论"))
					})
					ui.Row(c).Gap(8).Children(func() {
						if smallUsableButton(c, btnPrimary, tx("发表评论"), ready && strings.TrimSpace(d.lineBody) != "").Clicked() {
							d.ask("lineComment", pr, forge.Comment{}, forge.Check{})
							d.pending.Item, d.pending.Body = item, strings.TrimSpace(d.lineBody)
							d.pending.Spot = forge.Spot{Old: d.line.Old, New: d.line.New, Width: len([]rune(d.line.Text))}
						}
						if smallButton(c, btnGhost, tx("取消")).Clicked() {
							d.lineFile, d.lineBody = "", ""
						}
					})
				})
			}
		} else {
			ui.Text(c, tx("点一行可以评论")).FontSize(12).TextColor(pal.subtle)
		}
	}
	s.diffOf(c, pal, v, tk, draw)
}
