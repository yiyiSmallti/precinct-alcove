package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

// issuesProjectsUI is the GitHub Projects of one source: the projects found,
// and the items of the one shown.
type issuesProjectsUI struct {
	list    []issues.ProjectSummary
	listed  bool   // the projects have been looked for
	listErr string // what could not be looked through; the others are in list
	ref     string // a project's address being typed
	opening bool

	active    string                   // the project shown
	view      int                      // the number of its view shown, 0 for the first
	layout    issues.ProjectViewLayout // "" is the view's own
	table     *issues.ProjectTable
	err       string
	changeErr string
	busy      map[string]bool // items with a change on its way

	draft       string // the text, number or date being typed into a cell
	rows, cards int    // how many rows, and cards of a column, are drawn
}

// How many rows of a table, and cards of a column, are drawn at first and
// added each time the user asks for more.
const (
	projectRows  = 100
	projectCards = 30
)

// projectCard is a card being dragged across the board.
type projectCard struct{ item string }

func (s *Shell) loadGitHubProjects() {
	u := &s.issues
	p, source := u.project, u.active
	if s.App == nil || p == nil || source == "" {
		return
	}
	owner, repo, _ := strings.Cut(u.filter.target, "/")
	if repo == "" {
		owner = ""
	}
	s.runIssueJob(&u.projectsJob, issueReadLimit, func(ctx context.Context) func() {
		list, err := s.App.ListGitHubProjects(ctx, source, owner, repo)
		return func() {
			p.list, p.listed, p.listErr = list, true, ""
			if err != nil {
				p.listErr = tx(err.Error())
			}
			if p.active == "" && len(list) > 0 {
				s.showGitHubProject(list[0].ID, 0)
			}
		}
	})
	if p.active != "" {
		s.loadGitHubProjectTable()
	}
}

func (s *Shell) showGitHubProject(id string, view int) {
	p := s.issues.project
	p.active, p.view, p.layout, p.table = id, view, "", nil
	p.rows, p.cards = projectRows, projectCards
	s.loadGitHubProjectTable()
}

func (s *Shell) loadGitHubProjectTable() {
	u := &s.issues
	p, source := u.project, u.active
	id, view := p.active, p.view
	p.err, p.changeErr = "", ""
	s.runIssueJob(&u.tableJob, 2*time.Minute, func(ctx context.Context) func() {
		table, err := s.App.GetGitHubProjectTable(ctx, source, id, view)
		return func() {
			if err != nil {
				p.err = tx(err.Error())
				return
			}
			p.table, p.view = table, table.SelectedView.Number
		}
	})
}

// openGitHubProjectRef opens the project whose address, or owner/number, the
// user typed: one that does not belong to the source's repository or account.
func (s *Shell) openGitHubProjectRef() {
	u := &s.issues
	p, source, ref := u.project, u.active, strings.TrimSpace(u.project.ref)
	if ref == "" || p.opening {
		return
	}
	p.opening, p.err = true, ""
	s.runIssueJob(&u.openJob, issueReadLimit, func(ctx context.Context) func() {
		sum, view, err := s.App.ResolveGitHubProject(ctx, source, ref)
		return func() {
			p.opening = false
			if err != nil {
				p.err = tx(err.Error())
				return
			}
			known := false
			for _, have := range p.list {
				known = known || have.ID == sum.ID
			}
			if !known {
				p.list = append(p.list, sum)
			}
			p.ref, p.listed = "", true
			s.showGitHubProject(sum.ID, view)
		}
	})
}

// setProjectField changes one field of an item, nil clearing it, and shows the
// change once GitHub has it.
func (s *Shell) setProjectField(item, field string, value *issues.ProjectFieldMutation) {
	u := &s.issues
	p, source := u.project, u.active
	if s.App == nil || p.table == nil || p.busy[item] {
		return
	}
	project := p.table.Project.ID
	if p.busy == nil {
		p.busy = map[string]bool{}
	}
	p.busy[item], p.changeErr = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), issueWriteLimit)
		defer cancel()
		err := s.App.UpdateGitHubProjectField(ctx, source, project, item, field, value)
		s.post(func() {
			delete(p.busy, item)
			if err != nil {
				p.changeErr = tx("没有改成：") + err.Error()
				return
			}
			if p.table != nil && p.table.Project.ID == project {
				p.table.Apply(item, field, value)
			}
		})
	}()
}

// moveProjectCard puts item into col, unless it is there.
func (s *Shell) moveProjectCard(item string, col issues.ProjectBoardColumn) {
	for _, it := range col.Items {
		if it.ID == item {
			return
		}
	}
	s.setProjectField(item, col.FieldID, col.DropValue)
}

func (p *issuesProjectsUI) board() bool {
	if p.layout != "" {
		return p.layout == issues.LayoutBoard
	}
	return p.table != nil && p.table.SelectedView.Layout == issues.LayoutBoard
}

func (s *Shell) githubProjectsView(c *ui.Context, pal *palette) {
	u := &s.issues
	p := u.project
	t := c.Theme()
	loading := u.projectsJob.running() || u.openJob.running() || u.tableJob.running()

	ui.Column(c).Padding(4, 20, 12).Gap(8).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			opts := make([]pickOption, 0, len(p.list))
			title := tx("选择项目")
			for _, pr := range p.list {
				opts = append(opts, pickOption{id: pr.ID, text: pr.Title, sub: fmt.Sprintf("%s/%d", pr.Owner, pr.Number), on: pr.ID == p.active})
				if pr.ID == p.active {
					title = pr.Title
				}
			}
			s.issueFilterPick(c, pal, "project", tx("选择项目"), title, false, opts, "", func(id string) {
				if id != p.active {
					s.showGitHubProject(id, 0)
				}
			})
			if p.table != nil {
				if filterPill(c, pal, "table", tx("表格"), !p.board()) {
					p.layout = issues.LayoutTable
				}
				if filterPill(c, pal, "board", tx("看板"), p.board()) {
					p.layout = issues.LayoutBoard
				}
				if isWebPage(p.table.Project.URL) && iconButton(c, pal, icExtLink, tx("在浏览器打开项目"), false).Clicked() {
					openWebPage(c, p.table.Project.URL)
				}
			}
			if loading || len(p.busy) > 0 {
				ui.Spinner(c)
			}
			ui.Spacer(c)
			in := textField(c, pal, &p.ref, btnM, !p.opening).Width(220).Placeholder(tx("粘贴项目网址，或 owner/编号")).Label(tx("项目网址"))
			can := strings.TrimSpace(p.ref) != "" && !p.opening
			if usableButton(c, btnSecondary, tx("打开"), can).Clicked() && can || in.Submitted() {
				s.openGitHubProjectRef()
			}
		})
		if p.table != nil {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				for _, v := range p.table.Views {
					on := v.Number == p.table.SelectedView.Number
					if filterPill(c, pal, fmt.Sprintf("view:%d", v.Number), v.Name, on) && !on {
						s.showGitHubProject(p.active, v.Number)
					}
				}
				if f := p.table.SelectedView.Filter; f != "" {
					ui.Text(c, fmt.Sprintf(tx("视图筛选：%s"), f)).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MaxWidth(360)
				}
				if n := len(p.table.Items); n < p.table.TotalItems {
					ui.Text(c, fmt.Sprintf(tx("只读取了前 %d 条，共 %d 条"), n, p.table.TotalItems)).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
				}
			})
		}
	})
	if p.listErr != "" {
		issueErrorBar(c, pal, p.listErr, s.loadGitHubProjects)
	}
	if p.err != "" {
		retry := s.loadGitHubProjectTable
		if p.active == "" {
			retry = nil
		}
		issueErrorBar(c, pal, p.err, retry)
	}
	if p.changeErr != "" {
		issueErrorBar(c, pal, p.changeErr, nil)
	}

	switch {
	case p.table == nil && loading:
		issueLoading(c, tx("正在加载项目…"))
	case p.table == nil && p.active == "" && p.listed:
		emptyWords(c, tx("没有找到项目"), tx("这个账号和仓库下没有 GitHub Projects。令牌需要有 project 权限；别人的项目可以在上面粘贴网址打开。"), nil)
	case p.table == nil:
		ui.Spacer(c)
	case len(p.table.Items) == 0:
		emptyWords(c, tx("没有条目"), tx("这个视图里还没有条目。"), nil)
	case p.board():
		s.projectBoard(c, pal, p.table)
	default:
		s.projectTable(c, pal, p.table)
	}
}

// projectColumns are the fields the table shows besides the title: those of
// the view, in its order, of the kinds the window can show.
func projectColumns(table *issues.ProjectTable) []issues.ProjectField {
	var out []issues.ProjectField
	add := func(f issues.ProjectField) {
		switch f.DataType {
		case "SINGLE_SELECT", "ITERATION", "TEXT", "NUMBER", "DATE", "ASSIGNEES", "LABELS", "REPOSITORY":
			out = append(out, f)
		}
	}
	if len(table.SelectedView.VisibleFields) == 0 {
		for _, f := range table.Fields {
			add(f)
		}
		return out
	}
	for _, id := range table.SelectedView.VisibleFields {
		if f := table.Field(id); f != nil {
			add(*f)
		}
	}
	return out
}

// projectCell is what item has in field f, as text.
func projectCell(item issues.ProjectItem, f issues.ProjectField) string {
	switch f.DataType {
	case "ASSIGNEES":
		return issuePeople(item.Assignees)
	case "REPOSITORY":
		return item.Repo
	case "LABELS":
		names := make([]string, 0, len(item.Labels))
		for _, l := range item.Labels {
			names = append(names, l.Name)
		}
		return strings.Join(names, "、")
	}
	return item.FieldValues[f.ID].Display()
}

// projectGroup is the rows of a table under one heading.
type projectGroup struct {
	key, title string
	items      []issues.ProjectItem
}

// projectGroups are the table's rows as the view groups them, one group
// without a title when it does not.
func projectGroups(table *issues.ProjectTable) []projectGroup {
	f := table.Field(table.SelectedView.GroupByField)
	if f == nil {
		return []projectGroup{{items: table.Items}}
	}
	var out []projectGroup
	if len(f.Options) > 0 || len(f.Iterations) > 0 {
		cols, _ := issues.BuildProjectBoardColumns(table)
		for _, col := range cols {
			if len(col.Items) > 0 {
				out = append(out, projectGroup{col.Key, col.Label, col.Items})
			}
		}
		return out
	}
	at := map[string]int{}
	for _, it := range table.Items {
		text := projectCell(it, *f)
		i, ok := at[text]
		if !ok {
			i = len(out)
			at[text] = i
			title := text
			if title == "" {
				title = fmt.Sprintf(tx("未设置 %s"), f.Name)
			}
			out = append(out, projectGroup{key: "text:" + text, title: title})
		}
		out[i].items = append(out[i].items, it)
	}
	return out
}

const (
	projectTitleW float32 = 360
	projectCellW  float32 = 168
	projectActW   float32 = 128
)

func (s *Shell) projectTable(c *ui.Context, pal *palette, table *issues.ProjectTable) {
	t := c.Theme()
	p := s.issues.project
	cols := projectColumns(table)
	width := projectTitleW + projectActW + projectCellW*float32(len(cols)) + 40
	// Its lines go across the sheet, what can be done at their end.
	width = max(width, s.sheetW(c))
	ui.ScrollHorizontal(c).Key("project-table").Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(width).MinHeight(0).Children(func() {
			ui.Row(c).Height(32).Padding(0, 20).AlignItems(ui.Center).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				name := func(text string, w float32) ui.Element {
					return ui.Text(c, text).FontSize(12).TextColor(t.TextMuted).Width(w).Shrink(0).SingleLine().Ellipsis("…")
				}
				name(tx("标题"), projectTitleW)
				for _, f := range cols {
					name(f.Name, projectCellW).Padding(0, 8)
				}
			})
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(0, 20, 20).Children(func() {
					left := p.rows
					for _, g := range projectGroups(table) {
						if left <= 0 {
							break
						}
						if g.title != "" {
							ui.Row(c).Key("group:" + g.key).Height(36).Gap(8).AlignItems(ui.Center).Children(func() {
								heading(c, g.title, headingCard).SingleLine()
								ui.Text(c, strconv.Itoa(len(g.items))).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle)
							})
						}
						for _, it := range g.items[:min(left, len(g.items))] {
							s.projectRow(c, pal, table, it, cols)
						}
						left -= len(g.items)
					}
					if n := len(table.Items) - p.rows; n > 0 {
						ui.Row(c).Padding(8, 0).Children(func() {
							if smallButton(c, btnSecondary, fmt.Sprintf(tx("再显示 %d 条"), min(n, projectRows))).Clicked() {
								p.rows += projectRows
							}
						})
					}
				})
			})
		})
	})
}

func (s *Shell) projectRow(c *ui.Context, pal *palette, table *issues.ProjectTable, item issues.ProjectItem, cols []issues.ProjectField) {
	t := c.Theme()
	usable := !s.issues.project.busy[item.ID]
	ui.Row(c).Key("item:"+item.ID).Height(40).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Width(projectTitleW).Padding(0, 16, 0, 0).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
			s.projectItemMark(c, pal, item)
			ui.Text(c, txOnly(item.Title, "（没有权限查看）", "（没有标题）")).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0)
		})
		for _, f := range cols {
			ui.Row(c).Key("field:"+f.ID).Width(projectCellW).Padding(0, 8, 0, 0).Shrink(0).AlignItems(ui.Center).Children(func() {
				switch f.DataType {
				case "ASSIGNEES", "LABELS", "REPOSITORY":
					ui.Text(c, projectCell(item, f)).FontSize(12).Padding(0, 8).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
				default:
					s.projectFieldPicker(c, pal, item, f, usable)
				}
			})
		}
		ui.Spacer(c)
		ui.Row(c).Width(projectActW).Shrink(0).Gap(4).Justify(ui.End).Children(func() { s.projectItemActions(c, pal, table, item) })
	})
}

// projectItemMark says what kind of thing an item is.
func (s *Shell) projectItemMark(c *ui.Context, pal *palette, item issues.ProjectItem) {
	switch {
	case item.ItemType == "DRAFT_ISSUE":
		tag(c, pal, tx("草稿"))
	case item.ItemType == "PULL_REQUEST":
		tag(c, pal, fmt.Sprintf("PR #%d", item.Number))
	case item.Number > 0:
		ui.Text(c, fmt.Sprintf("#%d", item.Number)).FontSize(12).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
	}
}

// projectItemActions are what can be done with an item. One the account may
// not see has none.
func (s *Shell) projectItemActions(c *ui.Context, pal *palette, table *issues.ProjectTable, item issues.ProjectItem) {
	switch item.ItemType {
	case "ISSUE":
		if item.Number > 0 && smallButton(c, btnGhost, tx("详情")).Label(fmt.Sprintf(tx("查看 %s"), txOnly(item.Title, "（没有权限查看）", "（没有标题）"))).Clicked() {
			s.openProjectItem(item)
		}
	case "PULL_REQUEST":
		if isWebPage(item.URL) && smallButton(c, btnGhost, tx("打开")).Label(fmt.Sprintf(tx("在浏览器打开 %s"), txOnly(item.Title, "（没有权限查看）", "（没有标题）"))).Clicked() {
			openWebPage(c, item.URL)
		}
	case "DRAFT_ISSUE":
	default:
		return
	}
	if smallButton(c, btnSecondary, tx("开任务")).Label(fmt.Sprintf(tx("从 %s 开任务"), txOnly(item.Title, "（没有权限查看）", "（没有标题）"))).Clicked() {
		s.startIssueTask(item.Issue(), &item, table.Project.Title, "")
	}
}

// openProjectItem shows the item's issue on the list's side of the page.
func (s *Shell) openProjectItem(item issues.ProjectItem) {
	u := &s.issues
	u.inProjects = false
	if len(u.items) == 0 {
		s.refreshIssues()
	}
	s.openIssueDetail(item.Issue())
}

// projectFieldPicker is a cell that can be changed: from the field's own
// options, or by typing.
func (s *Shell) projectFieldPicker(c *ui.Context, pal *palette, item issues.ProjectItem, f issues.ProjectField, usable bool) {
	key := "cell:" + item.ID + ":" + f.ID
	v := item.FieldValues[f.ID]
	text := v.Display()
	if text == "" {
		text = "—"
	}
	label := fmt.Sprintf(tx("改 %s 的 %s"), txOnly(item.Title, "（没有权限查看）", "（没有标题）"), f.Name)
	kind := ""
	var opts []pickOption
	switch f.DataType {
	case "SINGLE_SELECT":
		kind = "single-select"
		for _, o := range f.Options {
			opts = append(opts, pickOption{id: o.ID, text: o.Name, on: o.ID == v.OptionID})
		}
	case "ITERATION":
		kind = "iteration"
		for _, it := range f.Iterations {
			opts = append(opts, pickOption{id: it.ID, text: it.Title, sub: it.StartDate, on: it.ID == v.IterationID})
		}
	default:
		s.projectValueEditor(c, pal, key, label, text, item, f, usable)
		return
	}
	opts = append([]pickOption{{id: "", text: tx("清空"), on: v.Display() == ""}}, opts...)
	s.issueCellPicker(c, pal, key, label, text, usable, opts, func(id string) {
		if id == "" {
			s.setProjectField(item.ID, f.ID, nil)
			return
		}
		m := &issues.ProjectFieldMutation{Kind: kind}
		if kind == "iteration" {
			m.IterationID = id
		} else {
			m.OptionID = id
		}
		s.setProjectField(item.ID, f.ID, m)
	})
}

// projectFieldValue is what typed sets a text, number or date field to; empty
// clears it.
func projectFieldValue(f issues.ProjectField, typed string) (*issues.ProjectFieldMutation, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, nil
	}
	switch f.DataType {
	case "NUMBER":
		n, err := strconv.ParseFloat(typed, 64)
		if err != nil || n != n || n-n != 0 {
			return nil, fmt.Errorf("「%s」不是数字", typed)
		}
		return &issues.ProjectFieldMutation{Kind: "number", Number: &n}, nil
	case "DATE":
		if _, err := time.Parse("2006-01-02", typed); err != nil {
			return nil, fmt.Errorf("日期请写成 2026-01-31 这样")
		}
		return &issues.ProjectFieldMutation{Kind: "date", Date: typed}, nil
	}
	return &issues.ProjectFieldMutation{Kind: "text", Text: typed}, nil
}

func (s *Shell) projectValueEditor(c *ui.Context, pal *palette, key, label, text string, item issues.ProjectItem, f issues.ProjectField, usable bool) {
	u := &s.issues
	p := u.project
	chip := footChip(c, pal, "pick:"+key, label, u.pick == key)
	chip.Children(func() { ui.Text(c, text).FontSize(12).SingleLine().Ellipsis("…").MaxWidth(130) })
	if chip.Clicked() && usable {
		if u.pick == key {
			u.pick = ""
		} else {
			u.pick, p.draft = key, item.FieldValues[f.ID].Display()
		}
	}
	if u.pick != key {
		return
	}
	open := true
	ui.PopoverBase(c, chip, &open, func(panel ui.Element) {
		floatSurface(c, pal, panel.Margin(4, 0, 0, 0).Width(280).Padding(8))
		ui.Column(c).Gap(8).Children(func() {
			value, err := projectFieldValue(f, p.draft)
			var in ui.Element
			if err != nil {
				in = badTextField(c, pal, &p.draft, btnM)
			} else {
				in = textField(c, pal, &p.draft, btnM, true)
			}
			in.AutoFocus().Label(f.Name)
			if err != nil {
				ui.Text(c, tx(err.Error())).FontSize(12).TextColor(c.Theme().Danger)
			}
			save := usableButton(c, btnPrimary, tx("保存"), err == nil).Clicked()
			if (save || in.Submitted()) && err == nil {
				open = false
				s.setProjectField(item.ID, f.ID, value)
			}
		})
	})
	if !open && u.pick == key {
		u.pick = ""
	}
}

func (s *Shell) projectBoard(c *ui.Context, pal *palette, table *issues.ProjectTable) {
	t := c.Theme()
	p := s.issues.project
	cols, field := issues.BuildProjectBoardColumns(table)
	if field == nil {
		ui.Text(c, tx("这个项目没有单选或迭代字段，分不了列，先按表格显示。")).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 20)
		s.projectTable(c, pal, table)
		return
	}
	ui.ScrollHorizontal(c).Key("project-board").Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c).MinHeight(0).Padding(12, 20).Gap(12).AlignItems(ui.Stretch).Children(func() {
			for _, col := range cols {
				box := ui.Column(c).Key("column:"+col.Key).Width(280).Shrink(0).MinHeight(0).Padding(0, 12, 0, 0).Gap(8).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Transition(fade)
				if _, over := ui.DragOver[projectCard](box); over {
					box.Background(pal.selected)
				}
				if card, ok := ui.Drop[projectCard](box); ok {
					s.moveProjectCard(card.item, col)
				}
				box.Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
						heading(c, col.Label, headingCard).SingleLine().Ellipsis("…").MinWidth(0)
						ui.Text(c, strconv.Itoa(len(col.Items))).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
					})
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Gap(8).Children(func() {
							for _, it := range col.Items[:min(p.cards, len(col.Items))] {
								s.projectBoardCard(c, pal, table, cols, col, it)
							}
							if n := len(col.Items) - p.cards; n > 0 && smallButton(c, btnSecondary, fmt.Sprintf(tx("再显示 %d 条"), min(n, projectCards))).Clicked() {
								p.cards += projectCards
							}
						})
					})
				})
			}
		})
	})
}

func (s *Shell) projectBoardCard(c *ui.Context, pal *palette, table *issues.ProjectTable, cols []issues.ProjectBoardColumn, in issues.ProjectBoardColumn, item issues.ProjectItem) {
	usable := !s.issues.project.busy[item.ID]
	card := cardBox(c, pal, cardPlain).Key("card:" + item.ID).Padding(12).Gap(8).Label(txOnly(item.Title, "（没有权限查看）", "（没有标题）"))
	if usable {
		card.Drag(projectCard{item.ID})
	}
	card.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			s.projectItemMark(c, pal, item)
			if item.Repo != "" {
				ui.Text(c, item.Repo).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
			}
		})
		ui.Text(c, txOnly(item.Title, "（没有权限查看）", "（没有标题）")).FontSize(13).FontWeight(500).LineHeight(1.4)
		if len(item.Labels)+len(item.Assignees) > 0 {
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				for _, lb := range item.Labels[:min(3, len(item.Labels))] {
					toneTag(c, pal, "accent", lb.Name)
				}
				if len(item.Assignees) > 0 {
					ui.Text(c, issuePeople(item.Assignees)).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…")
				}
			})
		}
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			s.projectItemActions(c, pal, table, item)
			opts := make([]pickOption, 0, len(cols))
			for _, col := range cols {
				opts = append(opts, pickOption{id: col.Key, text: col.Label, on: col.Key == in.Key})
			}
			s.issuePicker(c, pal, "move:"+item.ID, fmt.Sprintf(tx("移动 %s"), txOnly(item.Title, "（没有权限查看）", "（没有标题）")), tx("移至"), false, usable, opts, "", func(id string) {
				for _, col := range cols {
					if col.Key == id {
						s.moveProjectCard(item.ID, col)
					}
				}
			})
		})
	})
}
