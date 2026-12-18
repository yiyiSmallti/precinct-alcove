package shell

import (
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type gitRecipeEditor struct {
	action        string
	before, draft app.GitRecipe
	err           string
	busy, saved   bool
}

func (s *Shell) editGitRecipe(id string) {
	e := &gitRecipeEditor{action: id, busy: true}
	s.gitPrefs = e
	go func() {
		r, err := s.App.GitRecipe(id)
		s.post(func() {
			e.busy = false
			if err != nil {
				e.err = tx(err.Error())
				return
			}
			e.before, e.draft = r, r
		})
	}()
}

func (s *Shell) gitActionSettings(c *ui.Context, pal *palette) {
	if s.isRemote() || s.App == nil {
		return
	}
	settingsGroup(c, pal, tx("Git AI 动作"), func() {
		ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
			if s.gitPrefs == nil {
				s.editGitRecipe(app.GitActions[0].ID)
			}
			e := s.gitPrefs
			var a app.GitAction
			formField(c, tx("动作"), "", narrowForm(c), func() {
				a = gitActionPicker(c, e.action, !e.busy && e.before == e.draft)
			})
			if a.ID != e.action {
				s.editGitRecipe(a.ID)
				return
			}
			if e.busy {
				ui.Spinner(c).Size(13, 13)
				return
			}
			if e.err != "" {
				ui.Text(c, e.err).FontSize(12).TextColor(c.Theme().Danger)
			}
			r := &e.draft
			opts, pick := s.defaultRuntimeOptions(r.Runtime, tx("跟随新任务"))
			formField(c, tx("执行者"), "", narrowForm(c), func() {
				s.runtimeChooser(c, pal, tx("Git 动作执行者"), opts, pick, func(kind string) {
					if r.Runtime != kind {
						r.Runtime, r.Credential, r.Model = kind, "", ""
					}
				})
			})
			kind := r.Runtime
			if kind == "" {
				kind = s.settings.RuntimeFor("")
			}
			if s.nativeModel(&wsView{draftRuntime: kind}, nil) {
				if r.Credential != "" && smallButton(c, btnSecondary, tx("取消指定模型")).Clicked() {
					r.Credential, r.Model = "", ""
				}
				if r.Credential == "" {
					textField(c.Key("native-model-"+a.ID), pal, &r.Model, btnM, true).Label(tx("本机模型 ID")).Placeholder(tx("本机模型 ID，留空跟随 CLI 配置"))
					ui.Text(c, tx("仅此动作使用该模型，沿用本机 CLI 的登录。")).FontSize(12).TextColor(pal.subtle)
				}
			} else {
				choices := s.toolChoices(nil)
				current := tx("模型不可用，请重新选择")
				var labels []string
				for _, ch := range choices {
					labels = append(labels, tx(ch.label))
					if ch.tm.Credential == r.Credential && ch.tm.Model == r.Model {
						current = tx(ch.label)
					}
				}
				formField(c, tx("模型"), "", narrowForm(c), func() {
					if ui.Select(c, &current, labels).Label(tx("Git 动作模型")).Width(260).Changed() {
						for _, ch := range choices {
							if ch.label == current {
								r.Credential, r.Model = ch.tm.Credential, ch.tm.Model
							}
						}
					}
				})
			}
			ui.Text(c, tx("留空使用默认提示词。可用 {basePrompt} 引用默认内容，{branch} 引用当前分支，{details} 引用补充材料。")).FontSize(12).TextColor(pal.subtle)
			vars := map[string]string{
				"commitMessage":    "{stagedFiles}  {stagedPatch}  {linkedIssue}",
				"pullRequest":      "{baseBranch}  {currentTitle}  {currentBody}  {commitSummary}  {changedFiles}  {patch}  {linkedIssue}",
				"branchName":       "{firstPrompt}  {assistantMessage}  {status}",
				"resolveConflicts": "{operation}  {conflicts}",
			}
			if extra := vars[a.ID]; extra != "" {
				ui.Text(c, tx("当前动作还可使用 ")+extra).FontSize(12).TextColor(pal.subtle).Selectable()
			}
			areaField(c.Key(a.ID), pal, &r.Prompt, btnM, true).Lines(3, 10).Label(tx("Git 动作提示词")).Placeholder(a.Prompt)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				dirty := *r != e.before
				if dirty {
					ui.Text(c, tx("保存或还原后可切换动作")).FontSize(12).TextColor(pal.subtle)
				} else if e.saved {
					ui.Text(c, tx("已保存")).FontSize(12).TextColor(pal.done)
				}
				if smallUsableButton(c, btnGhost, tx("还原修改"), dirty).Clicked() {
					e.draft = e.before
				}
				if smallUsableButton(c, btnSecondary, tx("恢复默认"), *r != (app.GitRecipe{})).Clicked() {
					e.draft = app.GitRecipe{}
				}
				if usableButton(c, btnPrimary, tx("保存 Git 动作"), dirty).Clicked() {
					next := e.draft
					e.busy = true
					go func() {
						err := s.App.SaveGitRecipe(a.ID, next)
						s.post(func() {
							e.busy = false
							if err != nil {
								e.err = tx(err.Error())
								return
							}
							e.before, e.saved, e.err = next, true, ""
						})
					}()
				}
			})
		})
	})
}
