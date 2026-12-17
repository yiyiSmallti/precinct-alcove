package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

// issuesProjectsUI holds GitHub Projects v2 list, table, and board state.
type issuesProjectsUI struct {
	list           []issues.ProjectSummary
	loadingList    bool
	activeID       string
	activeViewNum  int
	layoutOverride issues.ProjectViewLayout // "" uses SelectedView.Layout
	table          *issues.ProjectTable
	loadingTable   bool
	seq            uint64
	err            string
	mutating       bool

	// Active inline cell editor (table cell or board card move menu)
	editingItemID  string
	editingFieldID string
	editingDraft   string
	movingCardID   string
}

func (s *Shell) loadGitHubProjects() {
	if s.App == nil || s.issues.activeSource == "" {
		return
	}
	sourceID := s.issues.activeSource
	target := strings.TrimSpace(s.issues.filterTarget)
	owner, repo := "", ""
	if i := strings.IndexByte(target, '/'); i > 0 && i < len(target)-1 {
		owner, repo = target[:i], target[i+1:]
	}
	s.issues.projects.loadingList = true
	s.issues.projects.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		projs, err := s.App.ListGitHubProjects(ctx, sourceID, owner, repo)
		s.post(func() {
			if s.issues.activeSource != sourceID {
				return
			}
			s.issues.projects.loadingList = false
			if err != nil {
				s.issues.projects.err = err.Error()
				return
			}
			s.issues.projects.list = projs
			if s.issues.projects.activeID == "" && len(projs) > 0 {
				s.selectGitHubProject(projs[0].ID, 0)
			} else if s.issues.projects.activeID != "" {
				s.loadGitHubProjectTable(s.issues.projects.activeID, s.issues.projects.activeViewNum)
			}
		})
	}()
}

func (s *Shell) selectGitHubProject(projectID string, viewNum int) {
	s.issues.projects.activeID = projectID
	s.issues.projects.activeViewNum = viewNum
	s.issues.projects.layoutOverride = ""
	s.issues.projects.editingItemID = ""
	s.issues.projects.editingFieldID = ""
	s.issues.projects.movingCardID = ""
	s.loadGitHubProjectTable(projectID, viewNum)
}

func (s *Shell) loadGitHubProjectTable(projectID string, viewNum int) {
	if s.App == nil || s.issues.activeSource == "" || projectID == "" {
		return
	}
	sourceID := s.issues.activeSource
	s.issues.projects.loadingTable = true
	s.issues.projects.err = ""
	s.issues.projects.seq++
	seq := s.issues.projects.seq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		table, err := s.App.GetGitHubProjectTable(ctx, sourceID, projectID, viewNum)
		s.post(func() {
			if seq != s.issues.projects.seq || s.issues.activeSource != sourceID {
				return
			}
			s.issues.projects.loadingTable = false
			if err != nil {
				s.issues.projects.err = err.Error()
				return
			}
			s.issues.projects.table = table
			if table != nil {
				s.issues.projects.activeViewNum = table.SelectedView.Number
			}
		})
	}()
}

func (s *Shell) updateGitHubProjectCell(projectID, itemID, fieldID string, mut *issues.ProjectFieldMutation) {
	if s.App == nil || s.issues.activeSource == "" || s.issues.projects.mutating {
		return
	}
	sourceID := s.issues.activeSource
	s.issues.projects.mutating = true
	s.issues.projects.err = ""
	viewNum := s.issues.projects.activeViewNum
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		err := s.App.UpdateGitHubProjectField(ctx, sourceID, projectID, itemID, fieldID, mut)
		var refreshed *issues.ProjectTable
		if err == nil {
			refreshed, _ = s.App.GetGitHubProjectTable(ctx, sourceID, projectID, viewNum)
		}
		s.post(func() {
			s.issues.projects.mutating = false
			s.issues.projects.editingItemID = ""
			s.issues.projects.editingFieldID = ""
			s.issues.projects.movingCardID = ""
			if err != nil {
				s.issues.projects.err = err.Error()
				return
			}
			if refreshed != nil {
				s.issues.projects.table = refreshed
			}
		})
	}()
}

func (s *Shell) githubProjectsView(c *ui.Context, pal *palette, _ issues.SourceConfig) {
	t := c.Theme()
	p := &s.issues.projects

	// Toolbar: project selector + view tabs + Table/Board toggle
	ui.Column(c).Padding(8, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "项目：").FontSize(12).TextColor(t.TextMuted).Shrink(0)
			ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					for _, pr := range p.list {
						pr := pr
						active := pr.ID == p.activeID
						ch := footChip(c, pal, "ghp:"+pr.ID, pr.Title, active)
						ch.Children(func() {
							ui.Text(c, pr.Title).FontSize(12.5).FontWeight(500).SingleLine()
							if pr.ItemsCount > 0 {
								ui.Text(c, fmt.Sprintf("%d", pr.ItemsCount)).FontSize(11).TextColor(pal.subtle).FontFeatures("tnum")
							}
						})
						if ch.Clicked() && !active {
							s.selectGitHubProject(pr.ID, 0)
						}
					}
				})
			})
			if p.table != nil {
				layout := p.effectiveLayout()
				ui.Row(c).Gap(4).Padding(2).Radius(radL).Background(pal.code).Shrink(0).Children(func() {
					if segment(c, pal, "ghp:layout:table", "表格视图", "表格", layout != issues.LayoutBoard) {
						p.layoutOverride = issues.LayoutTable
					}
					if segment(c, pal, "ghp:layout:board", "看板视图", "看板", layout == issues.LayoutBoard) {
						p.layoutOverride = issues.LayoutBoard
					}
				})
				if p.table.Project.URL != "" {
					if iconButton(c, pal, icExtLink, "在浏览器打开 Project", false).Clicked() {
						_ = mygo.Shell.OpenExternal(p.table.Project.URL)
					}
				}
			}
			if p.loadingList || p.loadingTable || p.mutating {
				ui.Spinner(c)
			}
		})

		// Saved views strip
		if p.table != nil && len(p.table.Views) > 1 {
			ui.ScrollHorizontal(c).Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "视图：").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
					for _, vw := range p.table.Views {
						vw := vw
						active := vw.Number == p.table.SelectedView.Number
						ch := footChip(c, pal, fmt.Sprintf("ghp-view:%d", vw.Number), vw.Name, active)
						ch.Children(func() { ui.Text(c, vw.Name).FontSize(12).SingleLine() })
						if ch.Clicked() && !active {
							p.layoutOverride = ""
							s.loadGitHubProjectTable(p.activeID, vw.Number)
						}
					}
				})
			})
		}
	})

	if p.err != "" {
		ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(t.Danger.Alpha(0.08)).BorderWidth(0, 0, 1, 0).BorderColor(t.Danger.Alpha(0.16)).Children(func() {
			ui.Icon(c, icAlert).Size(15, 15).TextColor(t.Danger)
			ui.Text(c, p.err).FontSize(12.5).TextColor(t.Danger).Grow(1).Selectable()
			if smallButton(c, btnSecondary, "重试").Clicked() {
				s.loadGitHubProjects()
			}
		})
	}

	if p.loadingList && len(p.list) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
			ui.Spinner(c)
			ui.Text(c, "正在加载 GitHub Projects…").FontSize(13).TextColor(t.TextMuted)
		})
		return
	}

	if len(p.list) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icBoard, t.Accent, "未找到 GitHub Projects",
				"请确认当前令牌或 gh 登录账号包含 read:project / project 权限，或仓库关联了 Project。",
				func() {
					if button(c, btnSecondary, "重新加载").Clicked() {
						s.loadGitHubProjects()
					}
				})
		})
		return
	}

	if p.table == nil {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
			ui.Spinner(c)
			ui.Text(c, "正在加载项目条目…").FontSize(13).TextColor(t.TextMuted)
		})
		return
	}

	if p.effectiveLayout() == issues.LayoutBoard {
		s.githubProjectBoardView(c, pal, p.table)
	} else {
		s.githubProjectTableView(c, pal, p.table)
	}
}

func (p *issuesProjectsUI) effectiveLayout() issues.ProjectViewLayout {
	if p.layoutOverride != "" {
		return p.layoutOverride
	}
	if p.table != nil && p.table.SelectedView.Layout == issues.LayoutBoard {
		return issues.LayoutBoard
	}
	return issues.LayoutTable
}

func editableProjectFields(table *issues.ProjectTable) []issues.ProjectField {
	var out []issues.ProjectField
	for _, f := range table.Fields {
		switch f.DataType {
		case "SINGLE_SELECT", "ITERATION", "TEXT", "NUMBER", "DATE":
			if !strings.EqualFold(f.Name, "Title") {
				out = append(out, f)
			}
		}
		if len(out) >= 4 {
			break
		}
	}
	return out
}

func (s *Shell) githubProjectTableView(c *ui.Context, pal *palette, table *issues.ProjectTable) {
	t := c.Theme()
	fields := editableProjectFields(table)
	if len(table.Items) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icTable, t.Accent, "项目暂无条目", "该 GitHub Project 中还没有可显示的条目。", nil)
		})
		return
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(12, 16).Gap(4).Children(func() {
			// Table header
			ui.Row(c).Padding(8, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Text(c, "条目").FontSize(12).FontWeight(600).TextColor(t.TextMuted).Grow(1).MinWidth(200)
				for _, f := range fields {
					ui.Text(c, f.Name).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Width(136).Shrink(0).SingleLine()
				}
				ui.Text(c, "负责人").FontSize(12).FontWeight(600).TextColor(t.TextMuted).Width(100).Shrink(0).SingleLine()
				ui.Text(c, "操作").FontSize(12).FontWeight(600).TextColor(t.TextMuted).Width(120).Shrink(0).SingleLine()
			})

			for _, item := range table.Items {
				item := item
				s.githubProjectTableRow(c, pal, table, item, fields)
			}
		})
	})
}

func (s *Shell) githubProjectTableRow(c *ui.Context, pal *palette, table *issues.ProjectTable, item issues.ProjectItem, fields []issues.ProjectField) {
	t := c.Theme()
	p := &s.issues.projects

	ui.Column(c).Key("ghp-row:"+item.ID).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(8, 12).Gap(12).AlignItems(ui.Center).Children(func() {
			// Title & meta
			ui.Column(c).Grow(1).MinWidth(200).Gap(2).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if item.Number > 0 {
						ui.Text(c, fmt.Sprintf("#%d", item.Number)).FontSize(12).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
					} else {
						tag(c, pal, "草稿")
					}
					ui.Text(c, item.Title).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				if item.Repo != "" || len(item.Labels) > 0 {
					ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
						if item.Repo != "" {
							ui.Text(c, item.Repo).FontSize(11).TextColor(pal.subtle).SingleLine()
						}
						for i, lb := range item.Labels {
							if i >= 2 {
								break
							}
							toneTag(c, pal, "accent", lb.Name)
						}
					})
				}
			})

			// Custom fields
			for _, f := range fields {
				f := f
				fv := item.FieldValues[f.ID]
				valText := fv.Display()
				if valText == "" {
					valText = "—"
				}
				editing := p.editingItemID == item.ID && p.editingFieldID == f.ID
				cell := ui.Row(c).Key("cell:"+item.ID+":"+f.ID).Width(136).Shrink(0).Padding(4, 8).Radius(radM).
					Cursor(ui.CursorPointer).Focusable().Label(f.Name + "：" + valText).Transition(fade)
				if editing {
					cell.Background(pal.selected)
				} else if cell.Hovered() {
					cell.Background(pal.hover)
				}
				cell.Children(func() {
					if fv.Kind == "single-select" && fv.OptionName != "" {
						toneTag(c, pal, "accent", fv.OptionName)
					} else {
						ui.Text(c, valText).FontSize(12).TextColor(t.Text).SingleLine().Ellipsis("…")
					}
				})
				if cell.Clicked() && !p.mutating {
					if editing {
						p.editingItemID = ""
						p.editingFieldID = ""
					} else {
						p.editingItemID = item.ID
						p.editingFieldID = f.ID
						p.editingDraft = fv.Display()
					}
				}
			}

			// Assignees
			assigneeText := "—"
			if len(item.Assignees) > 0 {
				assigneeText = item.Assignees[0].Display()
			}
			ui.Text(c, assigneeText).FontSize(12).TextColor(t.TextMuted).Width(100).Shrink(0).SingleLine().Ellipsis("…")

			// Row actions
			ui.Row(c).Width(120).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
				if item.ItemType == "ISSUE" && item.Number > 0 && item.Repo != "" {
					if smallButton(c, btnGhost, "详情").Clicked() {
						s.openProjectItemDetail(item)
					}
				}
				if smallButton(c, btnSecondary, "开任务").Clicked() {
					s.launchTaskFromProjectItem(table.Project.Title, item, "")
				}
			})
		})

		// Inline field editor popover row when a cell in this row is active
		if p.editingItemID == item.ID && p.editingFieldID != "" {
			for _, f := range fields {
				if f.ID == p.editingFieldID {
					s.projectInlineFieldEditor(c, pal, table.Project.ID, item, f)
					break
				}
			}
		}
	})
}

func (s *Shell) projectInlineFieldEditor(c *ui.Context, pal *palette, projectID string, item issues.ProjectItem, field issues.ProjectField) {
	t := c.Theme()
	p := &s.issues.projects
	ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Wrap().Background(pal.code).Children(func() {
		ui.Text(c, "修改 "+field.Name+"：").FontSize(12).FontWeight(600).TextColor(t.TextMuted)
		switch {
		case len(field.Options) > 0:
			for _, opt := range field.Options {
				opt := opt
				cur := item.FieldValues[field.ID].OptionID == opt.ID
				ch := footChip(c, pal, "opt:"+opt.ID, opt.Name, cur)
				ch.Children(func() { ui.Text(c, opt.Name).FontSize(12).SingleLine() })
				if ch.Clicked() && !p.mutating {
					s.updateGitHubProjectCell(projectID, item.ID, field.ID, &issues.ProjectFieldMutation{
						Kind:     "single-select",
						OptionID: opt.ID,
					})
				}
			}
		case len(field.Iterations) > 0:
			for _, it := range field.Iterations {
				it := it
				cur := item.FieldValues[field.ID].IterationID == it.ID
				ch := footChip(c, pal, "iter:"+it.ID, it.Title, cur)
				ch.Children(func() { ui.Text(c, it.Title).FontSize(12).SingleLine() })
				if ch.Clicked() && !p.mutating {
					s.updateGitHubProjectCell(projectID, item.ID, field.ID, &issues.ProjectFieldMutation{
						Kind:        "iteration",
						IterationID: it.ID,
					})
				}
			}
		default:
			in := textField(c, pal, &p.editingDraft, btnS, !p.mutating).Width(200)
			save := func() {
				val := strings.TrimSpace(p.editingDraft)
				if val == "" {
					s.updateGitHubProjectCell(projectID, item.ID, field.ID, nil)
					return
				}
				switch field.DataType {
				case "NUMBER":
					num, err := strconv.ParseFloat(val, 64)
					if err != nil {
						p.err = "请输入有效数字"
						return
					}
					s.updateGitHubProjectCell(projectID, item.ID, field.ID, &issues.ProjectFieldMutation{Kind: "number", Number: &num})
				case "DATE":
					s.updateGitHubProjectCell(projectID, item.ID, field.ID, &issues.ProjectFieldMutation{Kind: "date", Date: val})
				default:
					s.updateGitHubProjectCell(projectID, item.ID, field.ID, &issues.ProjectFieldMutation{Kind: "text", Text: val})
				}
			}
			if in.Submitted() {
				save()
			}
			if smallUsableButton(c, btnPrimary, "应用", !p.mutating).Clicked() {
				save()
			}
		}
		if smallUsableButton(c, btnGhost, "清除", !p.mutating).Clicked() {
			s.updateGitHubProjectCell(projectID, item.ID, field.ID, nil)
		}
		if smallButton(c, btnGhost, "取消").Clicked() {
			p.editingItemID = ""
			p.editingFieldID = ""
		}
	})
}

func (s *Shell) githubProjectBoardView(c *ui.Context, pal *palette, table *issues.ProjectTable) {
	t := c.Theme()
	p := &s.issues.projects
	cols, field := issues.BuildProjectBoardColumns(table)
	if field == nil {
		ui.Column(c).Grow(1).Children(func() {
			ui.Row(c).Padding(8, 16).Background(pal.code).Children(func() {
				ui.Text(c, "当前 Project 没有可用于分列的单选或迭代字段，已切换为表格展示。").FontSize(12).TextColor(t.TextMuted)
			})
			s.githubProjectTableView(c, pal, table)
		})
		return
	}

	ui.ScrollHorizontal(c).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).Padding(12, 16).Gap(12).AlignItems(ui.Stretch).Children(func() {
			for _, col := range cols {
				col := col
				cardBox(c, pal, cardPlain).Key("ghp-col:" + col.Key).Width(272).Shrink(0).Padding(8).Gap(8).Children(func() {
					// Column header
					ui.Row(c).Padding(4, 4).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, col.Label).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						tag(c, pal, fmt.Sprintf("%d", len(col.Items)))
					})
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Gap(8).Children(func() {
							for _, item := range col.Items {
								item := item
								s.githubProjectBoardCard(c, pal, table, col, cols, item, p)
							}
						})
					})
				})
			}
		})
	})
}

func (s *Shell) githubProjectBoardCard(c *ui.Context, pal *palette, table *issues.ProjectTable, curCol issues.ProjectBoardColumn, allCols []issues.ProjectBoardColumn, item issues.ProjectItem, p *issuesProjectsUI) {
	t := c.Theme()
	cardBox(c, pal, cardClick).Key("ghp-card:" + item.ID).Padding(12).Gap(8).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if item.Number > 0 {
				ui.Text(c, fmt.Sprintf("#%d", item.Number)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
			} else {
				tag(c, pal, "草稿")
			}
			if item.Repo != "" {
				ui.Text(c, item.Repo).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
		})
		ui.Text(c, item.Title).FontSize(13).FontWeight(500).LineHeight(1.4)
		if len(item.Labels) > 0 || len(item.Assignees) > 0 {
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				for i, lb := range item.Labels {
					if i >= 3 {
						break
					}
					toneTag(c, pal, "accent", lb.Name)
				}
				if len(item.Assignees) > 0 {
					ui.Text(c, item.Assignees[0].Display()).FontSize(11).TextColor(t.TextMuted).SingleLine()
				}
			})
		}
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			if smallButton(c, btnSecondary, "开任务").Clicked() {
				s.launchTaskFromProjectItem(table.Project.Title, item, "")
			}
			if item.ItemType == "ISSUE" && item.Number > 0 && item.Repo != "" {
				if smallButton(c, btnGhost, "详情").Clicked() {
					s.openProjectItemDetail(item)
				}
			}
			moving := p.movingCardID == item.ID
			moveLbl := "移至列"
			if moving {
				moveLbl = "收起"
			}
			if smallUsableButton(c, btnGhost, moveLbl, !p.mutating).Clicked() {
				if moving {
					p.movingCardID = ""
				} else {
					p.movingCardID = item.ID
				}
			}
		})
		if p.movingCardID == item.ID {
			ui.Row(c).Gap(4).Wrap().Padding(4, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				for _, targetCol := range allCols {
					targetCol := targetCol
					if targetCol.Key == curCol.Key {
						continue
					}
					if smallUsableButton(c, btnSecondary, targetCol.Label, !p.mutating).Clicked() && !p.mutating {
						s.updateGitHubProjectCell(table.Project.ID, item.ID, targetCol.FieldID, targetCol.DropValue)
					}
				}
			})
		}
	})
}

func (s *Shell) openProjectItemDetail(item issues.ProjectItem) {
	s.issues.mode = "issues"
	s.openIssueDetail(issues.Issue{
		ID:        item.ContentID,
		Key:       fmt.Sprintf("#%d", item.Number),
		Number:    item.Number,
		Provider:  issues.ProviderGitHub,
		SourceID:  s.issues.activeSource,
		Repo:      item.Repo,
		Title:     item.Title,
		Body:      item.Body,
		State:     item.State,
		URL:       item.URL,
		Assignees: item.Assignees,
		Labels:    item.Labels,
	})
}
