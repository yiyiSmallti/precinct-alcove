package shell

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
)

// PageArtifacts is the 成果 page: the HTML, Markdown and chart outputs agents
// make, with local versions, previews, single-file export and opt-in
// publishing to a bucket or a GitHub Gist.
const PageArtifacts = "artifacts"

var icArtifact = icon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5M9 13h6M9 17h4"/>`)

var artifactKinds = []struct{ value, label string }{
	{"", "全部"},
	{artifacts.KindHTML, "HTML"},
	{artifacts.KindMarkdown, "Markdown"},
	{artifacts.KindChart, "图表"},
}

var artifactTargets = []struct{ value, label string }{
	{artifacts.TargetNone, "不发布"},
	{artifacts.TargetS3, "S3 兼容存储"},
	{artifacts.TargetGist, "GitHub Gist"},
}

const artifactSourceDisplayLimit = 200 << 10

// artifactsUI is the page's state: what it last read, the filters and
// selection, the version being viewed, the publish configuration and the
// preview's own WebView.
type artifactsUI struct {
	list      []artifacts.Artifact
	loaded    bool
	loading   bool
	loadAgain bool
	err       string

	query      string
	wsFilter   string
	kindFilter string
	sel        string
	version    int

	content           string
	contentFor        string
	contentLoadingFor string
	contentErr        string

	cfg        artifacts.PublishConfig
	cfgDraft   artifacts.PublishConfig
	cfgLoaded  bool
	cfgTried   bool
	cfgLoading bool
	cfgOpen    bool
	cfgBusy    bool
	cfgErr     string
	cfgStatus  string
	s3Secret   string
	gistToken  string

	preview        *mygo.WebView
	previewOpen    bool
	previewLoading bool
	previewFor     string
	previewURL     string
	previewErr     string

	publishAsk    string
	publishTarget string
	publishBusy   bool
	publishErr    string
	publishStatus string

	retractBusy   bool
	retractErr    string
	retractStatus string

	exportBusy   bool
	exportErr    string
	exportStatus string

	deleteBusy   bool
	deleteErr    string
	deleteStatus string
}

func artifactKindLabel(kind, lang string) string {
	switch kind {
	case artifacts.KindHTML:
		return "HTML"
	case artifacts.KindMarkdown:
		return "Markdown"
	case artifacts.KindChart:
		if lang == artifacts.LangMermaid {
			return tx("Mermaid 图")
		}
		return tx("图表")
	}
	return tx("成果")
}

func artifactDisplayTitle(title string) string {
	switch title {
	case "图表":
		return tx("图表")
	case "Mermaid 图":
		return tx("Mermaid 图")
	case "未命名成果":
		return tx("未命名成果")
	}
	if rest, ok := strings.CutSuffix(title, " · 图表"); ok {
		return rest + " · " + tx("图表")
	}
	if rest, ok := strings.CutSuffix(title, " · Mermaid 图"); ok {
		return rest + " · " + tx("Mermaid 图")
	}
	return title
}

func artifactKindIcon(kind string) *ui.SVG {
	switch kind {
	case artifacts.KindHTML:
		return icFileWeb
	case artifacts.KindMarkdown:
		return icFileText
	case artifacts.KindChart:
		return icFileData
	}
	return icArtifact
}

func artifactTargetLabel(target string) string {
	for _, t := range artifactTargets {
		if t.value == target {
			return tx(t.label)
		}
	}
	return tx(artifactTargets[0].label)
}

func artifactTargetValue(label string) string {
	for _, t := range artifactTargets {
		if tx(t.label) == label {
			return t.value
		}
	}
	return artifacts.TargetNone
}

func artifactSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func artifactVersionFor(a artifacts.Artifact, chosen int) int {
	if chosen > 0 {
		if _, ok := a.FindVersion(chosen); ok {
			return chosen
		}
	}
	if v, ok := a.Latest(); ok {
		return v.Number
	}
	return 1
}

func artifactPublishKey(id string, n int, target string) string {
	return id + ":" + strconv.Itoa(n) + ":" + target
}

func artifactPreviewKey(id string, n int) string {
	return id + ":" + strconv.Itoa(n)
}

func (st *artifactsUI) closePreview() {
	if st.preview != nil {
		st.preview.Destroy()
		st.preview = nil
	}
	st.previewOpen = false
	st.previewLoading = false
	st.previewFor = ""
	st.previewURL = ""
	st.previewErr = ""
}

func (s *Shell) openArtifacts() {
	s.page = PageArtifacts
	s.loadArtifacts()
	s.maybeLoadArtifactConfig()
}

func (s *Shell) maybeLoadArtifacts() {
	if s.artifacts.loaded || s.artifacts.loading || s.App == nil || s.App.Artifacts == nil {
		return
	}
	s.loadArtifacts()
}

func (s *Shell) loadArtifacts() {
	if s.App == nil || s.App.Artifacts == nil {
		return
	}
	st := &s.artifacts
	if st.loading {
		st.loadAgain = true
		return
	}
	st.loading = true
	go func() {
		list, err := s.App.ListArtifacts()
		s.post(func() {
			st.loading = false
			if err != nil {
				st.err = fmt.Sprintf(tx("读取成果失败：%s"), describe(err))
			} else {
				st.err = ""
				st.list = list
				st.loaded = true
			}
			st.syncSelection()
			if st.loadAgain {
				st.loadAgain = false
				s.loadArtifacts()
			}
		})
	}()
}

func (st *artifactsUI) syncSelection() {
	if st.sel != "" {
		if _, ok := artifactByID(st.list, st.sel); ok {
			return
		}
	}
	st.resetDetail()
	if len(st.list) == 0 {
		st.sel = ""
		return
	}
	st.sel = st.list[0].ID
}

func (st *artifactsUI) resetDetail() {
	st.version = 0
	st.content = ""
	st.contentFor = ""
	st.contentLoadingFor = ""
	st.contentErr = ""
	st.publishAsk = ""
	st.publishTarget = ""
	st.publishErr = ""
	st.publishStatus = ""
	st.retractBusy = false
	st.retractErr = ""
	st.retractStatus = ""
	st.exportBusy = false
	st.exportErr = ""
	st.exportStatus = ""
	st.deleteErr = ""
	st.deleteStatus = ""
	st.closePreview()
}

func artifactByID(list []artifacts.Artifact, id string) (artifacts.Artifact, bool) {
	for _, a := range list {
		if a.ID == id {
			return a, true
		}
	}
	return artifacts.Artifact{}, false
}

func (s *Shell) selectedArtifact() (artifacts.Artifact, bool) {
	return artifactByID(s.artifacts.list, s.artifacts.sel)
}

func (s *Shell) artifactWorkspaceName(wsID string) string {
	if wsID == "" {
		return tx("未关联工作区")
	}
	for _, w := range s.workspaces {
		if w.ID == wsID {
			return s.wsName(w)
		}
	}
	if wsID == s.scratchID {
		return tx(scratchName)
	}
	return tx("已移除的工作区")
}

func (s *Shell) artifactWorkspaceOptions() (labels []string, values []string) {
	all := tx("全部工作区")
	labels = []string{all}
	values = []string{""}
	used := map[string]int{all: 1}
	add := func(id string) {
		label := s.artifactWorkspaceName(id)
		used[label]++
		if used[label] > 1 {
			short := id
			if r := []rune(short); len(r) > 6 {
				short = string(r[len(r)-6:])
			}
			if id == "" {
				short = "none"
			}
			label += " · " + short
		}
		labels = append(labels, label)
		values = append(values, id)
	}
	seen := map[string]bool{"": true}
	for _, w := range s.workspaces {
		if !seen[w.ID] {
			seen[w.ID] = true
			add(w.ID)
		}
	}
	for _, a := range s.artifacts.list {
		if !seen[a.WorkspaceID] {
			seen[a.WorkspaceID] = true
			add(a.WorkspaceID)
		}
	}
	return labels, values
}

func (s *Shell) filteredArtifacts() []artifacts.Artifact {
	st := &s.artifacts
	q := strings.ToLower(strings.TrimSpace(st.query))
	out := make([]artifacts.Artifact, 0, len(st.list))
	for _, a := range st.list {
		if st.wsFilter != "" && a.WorkspaceID != st.wsFilter {
			continue
		}
		if st.kindFilter != "" && a.Kind != st.kindFilter {
			continue
		}
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{
				a.Title, a.OriginalFileName, artifactKindLabel(a.Kind, a.Language),
				s.artifactWorkspaceName(a.WorkspaceID), a.TaskID,
			}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

func (s *Shell) selectArtifact(id string) {
	st := &s.artifacts
	if st.sel == id {
		return
	}
	st.resetDetail()
	st.sel = id
}

func (s *Shell) ensureArtifactContent(a artifacts.Artifact, n int) {
	st := &s.artifacts
	key := artifactPreviewKey(a.ID, n)
	if st.contentFor == key || st.contentLoadingFor == key {
		return
	}
	if s.App == nil || s.App.Artifacts == nil {
		st.contentErr = "成果存储不可用"
		return
	}
	st.contentLoadingFor = key
	st.contentErr = ""
	id := a.ID
	go func() {
		b, err := s.App.ArtifactVersionContent(id, n)
		s.post(func() {
			if st.contentLoadingFor == key {
				st.contentLoadingFor = ""
			}
			cur, ok := s.selectedArtifact()
			if !ok || artifactPreviewKey(cur.ID, artifactVersionFor(cur, st.version)) != key {
				return
			}
			if err != nil {
				st.contentErr = fmt.Sprintf(tx("读取源码失败：%s"), describe(err))
				st.contentFor = key
				return
			}
			st.content = string(b)
			st.contentFor = key
			st.contentErr = ""
		})
	}()
}

func (s *Shell) maybeLoadArtifactConfig() {
	st := &s.artifacts
	if s.App == nil || s.App.Artifacts == nil || st.cfgLoading || st.cfgTried {
		return
	}
	st.cfgTried = true
	st.cfgLoading = true
	go func() {
		cfg, err := s.App.ArtifactPublishConfig()
		s.post(func() {
			st.cfgLoading = false
			if err != nil {
				st.cfgErr = fmt.Sprintf(tx("读取发布设置失败：%s"), describe(err))
				return
			}
			st.cfg = cfg
			if st.cfgOpen && !st.cfgLoaded {
				st.cfgDraft = cfg
			}
			st.cfgLoaded = true
			st.cfgErr = ""
		})
	}()
}

func (s *Shell) reloadArtifactConfig() {
	st := &s.artifacts
	if st.cfgLoading {
		return
	}
	st.cfgTried = false
	s.maybeLoadArtifactConfig()
}

func (s *Shell) openArtifactConfig() {
	st := &s.artifacts
	st.cfgOpen = true
	st.cfgErr = ""
	st.cfgStatus = ""
	st.s3Secret, st.gistToken = "", ""
	if st.cfgLoaded {
		st.cfgDraft = st.cfg
	}
	if !st.cfgLoaded {
		s.reloadArtifactConfig()
	}
}

func (s *Shell) closeArtifactConfig() {
	st := &s.artifacts
	st.cfgOpen = false
	st.cfgErr = ""
	st.s3Secret, st.gistToken = "", ""
	if st.cfgLoaded {
		st.cfgDraft = st.cfg
	}
}

// artifactsView is the 成果 page.
func (s *Shell) artifactsView(c *ui.Context, pal *palette) {
	if s.App == nil || s.App.Artifacts == nil {
		ui.Column(c).Grow(1).Padding(32, 24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			errorNote(c, tx("成果存储不可用"))
		})
		return
	}
	s.maybeLoadArtifacts()
	s.maybeLoadArtifactConfig()
	pageHeader(c, pal, head{mark: func() { headIcon(c, icArtifact) }, title: tx("成果"), actions: func() {
		if s.artifacts.loading {
			ui.Spinner(c)
		}
		if iconButton(c, pal, icReload, tx("刷新成果"), false).Clicked() {
			s.loadArtifacts()
		}
		if button(c, btnSecondary, tx("发布设置")).Clicked() {
			s.openArtifactConfig()
		}
	}})
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		s.artifactsList(c, pal)
		s.artifactsDetail(c, pal)
	})
	s.artifactConfigDialog(c, pal)
}

func (s *Shell) artifactsList(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := &s.artifacts
	ui.Column(c).Width(320).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Padding(8, 12, 4).Gap(8).Children(func() {
			ui.SearchField(c, &st.query).Label(tx("搜索成果")).Placeholder(tx("搜索成果")).Grow(1)
			labels, values := s.artifactWorkspaceOptions()
			wsLabel := labels[0]
			foundFilter := st.wsFilter == ""
			for i, v := range values {
				if v == st.wsFilter {
					wsLabel = labels[i]
					foundFilter = true
					break
				}
			}
			if !foundFilter {
				st.wsFilter = ""
			}
			if ui.Select(c, &wsLabel, labels).Label(tx("工作区")).Width(296).Changed() {
				for i, label := range labels {
					if label == wsLabel {
						st.wsFilter = values[i]
						break
					}
				}
			}
			ui.Row(c).Gap(4).Wrap().Children(func() {
				for _, k := range artifactKinds {
					chip := chipButton(c, pal, "artifact-kind:"+k.value, tx(k.label), st.kindFilter == k.value)
					chip.Children(func() {
						txt := ui.Text(c, tx(k.label)).FontSize(11.5)
						if st.kindFilter != k.value {
							txt.TextColor(t.TextMuted)
						}
					})
					if chip.Clicked() {
						st.kindFilter = k.value
					}
				}
			})
		})
		if st.err != "" {
			ui.Row(c).Padding(4, 12).Children(func() { errorNote(c, tx(st.err)) })
		}
		if st.loading && !st.loaded {
			ui.Row(c).Padding(16, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				ui.Text(c, tx("正在读取成果…")).FontSize(12.5).TextColor(t.TextMuted)
			})
			return
		}
		shown := s.filteredArtifacts()
		if len(shown) == 0 {
			ui.Column(c).Padding(28, 20).Gap(4).Children(func() {
				title := tx("还没有成果")
				if len(st.list) > 0 {
					title = tx("没有匹配的成果")
				}
				ui.Text(c, title).FontSize(13).TextColor(t.TextMuted)
				if len(st.list) > 0 {
					ui.Text(c, tx("换个关键词或筛选条件试试。")).FontSize(12).TextColor(pal.subtle)
				} else {
					ui.Text(c, tx("agent 生成的 HTML、Markdown 和图表会自动收在这里。")).FontSize(12).TextColor(pal.subtle).LineHeight(1.5)
				}
			})
			return
		}
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(4, 8, 12).Gap(1).Children(func() {
				for _, a := range shown {
					if s.artifactListRow(c, pal, a) {
						s.selectArtifact(a.ID)
					}
				}
			})
		})
	})
}

func (s *Shell) artifactListRow(c *ui.Context, pal *palette, a artifacts.Artifact) bool {
	t := c.Theme()
	sel := s.artifacts.sel == a.ID
	r := ui.Row(c).Key("artifact:"+a.ID).Padding(8, 8).Gap(8).AlignItems(ui.Center).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(artifactDisplayTitle(a.Title)).Transition(fade)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Icon(c, artifactKindIcon(a.Kind)).Size(16, 16).TextColor(t.TextMuted).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, artifactDisplayTitle(a.Title)).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…")
			sub := s.artifactWorkspaceName(a.WorkspaceID)
			if v, ok := a.Latest(); ok {
				sub += fmt.Sprintf(tx(" · 第 %d 版"), v.Number)
			}
			if !a.UpdatedAt.IsZero() {
				sub += " · " + when(a.UpdatedAt)
			}
			ui.Text(c, sub).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		})
		ui.Text(c, artifactKindLabel(a.Kind, a.Language)).FontSize(10.5).TextColor(pal.subtle).Shrink(0)
	})
	return r.Clicked()
}

func (s *Shell) artifactsDetail(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := &s.artifacts
	a, ok := s.selectedArtifact()
	if !ok {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if st.loading && !st.loaded {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c)
					ui.Text(c, tx("正在读取成果…")).FontSize(12.5).TextColor(t.TextMuted)
				})
				return
			}
			body := tx("agent 生成的 HTML、Markdown 和图表会自动归档到这里，任务里写入的网页和文档也会收录。")
			if len(st.list) > 0 {
				body = tx("从左侧选一个成果，查看源码、预览、导出或发布。")
				emptyState(c, icArtifact, t.Accent, tx("选择一个成果"), body, nil)
				return
			}
			emptyState(c, icArtifact, t.Accent, tx("还没有成果"), body, func() {
				if smallButton(c, btnSecondary, tx("刷新")).Clicked() {
					s.loadArtifacts()
				}
			})
		})
		return
	}
	n := artifactVersionFor(a, st.version)
	s.ensureArtifactContent(a, n)
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		s.artifactDetailHead(c, pal, a, n)
		if st.deleteErr != "" {
			ui.Row(c).Padding(0, 16, 8).Children(func() { errorNote(c, tx(st.deleteErr)) })
		}
		if st.previewOpen {
			s.artifactPreviewBody(c, pal, a, n)
			return
		}
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(12, 16, 24).Gap(12).Children(func() {
				s.artifactMeta(c, pal, a, n)
				if st.contentLoadingFor == artifactPreviewKey(a.ID, n) || st.contentFor != artifactPreviewKey(a.ID, n) {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						ui.Text(c, tx("正在读取源码…")).FontSize(12.5).TextColor(t.TextMuted)
					})
					return
				}
				if st.contentErr != "" {
					errorNote(c, tx(st.contentErr))
					return
				}
				s.artifactSource(c, pal, st.content)
			})
		})
	})
}

func (s *Shell) artifactDetailHead(c *ui.Context, pal *palette, a artifacts.Artifact, n int) {
	t := c.Theme()
	st := &s.artifacts
	ui.Column(c).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(12, 16, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, artifactDisplayTitle(a.Title)).FontSize(15).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			tag(c, pal, artifactKindLabel(a.Kind, a.Language))
			if len(a.Versions) > 0 {
				labels := make([]string, 0, len(a.Versions))
				nums := make([]int, 0, len(a.Versions))
				for i := len(a.Versions) - 1; i >= 0; i-- {
					v := a.Versions[i]
					labels = append(labels, fmt.Sprintf(tx("第 %d 版"), v.Number))
					nums = append(nums, v.Number)
				}
				cur := fmt.Sprintf(tx("第 %d 版"), n)
				if ui.Select(c, &cur, labels).Label(tx("版本")).Width(120).Changed() {
					for i, label := range labels {
						if label == cur {
							st.version = nums[i]
							st.content = ""
							st.contentFor = ""
							st.contentLoadingFor = ""
							st.contentErr = ""
							st.publishAsk = ""
							st.publishErr = ""
							st.publishStatus = ""
							st.closePreview()
							break
						}
					}
				}
			}
		})
		ui.Row(c).Padding(0, 16, 12).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			previewLabel := tx("预览")
			if st.previewOpen {
				previewLabel = tx("关闭预览")
			}
			if smallButton(c, btnSecondary, previewLabel).Clicked() {
				if st.previewOpen {
					st.closePreview()
				} else {
					s.startArtifactPreview(a, n, t.Dark)
				}
			}
			exportUsable := s.SaveFile != nil && !st.exportBusy
			if smallUsableButton(c, btnSecondary, tx("导出单文件"), exportUsable).Clicked() && exportUsable {
				st.exportErr, st.exportStatus = "", ""
				st.exportBusy = true
				s.exportArtifact(a, n)
			}
			if st.exportBusy {
				ui.Spinner(c)
			}
			s.artifactPublishActions(c, pal, a, n)
			s.artifactDeleteAction(c, pal, a)
		})
		if s.NewWebView == nil || s.SaveFile == nil {
			ui.Column(c).Padding(0, 16, 8).Gap(2).Children(func() {
				if s.NewWebView == nil {
					ui.Text(c, tx("当前环境不能内嵌预览，导出单文件后可用浏览器查看。")).FontSize(11.5).TextColor(pal.subtle)
				}
				if s.SaveFile == nil {
					ui.Text(c, tx("当前环境不能选择保存位置，无法导出。")).FontSize(11.5).TextColor(pal.subtle)
				}
			})
		}
		if st.exportStatus != "" {
			ui.Text(c, tx(st.exportStatus)).FontSize(12).TextColor(pal.running).Padding(0, 16, 8).Selectable()
		}
		if st.exportErr != "" {
			ui.Row(c).Padding(0, 16, 8).Children(func() { errorNote(c, tx(st.exportErr)) })
		}
		if st.cfgStatus != "" {
			ui.Text(c, tx(st.cfgStatus)).FontSize(12).TextColor(pal.running).Padding(0, 16, 8)
		}
	})
	s.artifactPublishConfirm(c, pal, a, n)
	s.artifactPublications(c, pal, a)
}

func (s *Shell) artifactPublishActions(c *ui.Context, pal *palette, a artifacts.Artifact, n int) {
	t := c.Theme()
	st := &s.artifacts
	if s.more().PublishOff {
		ui.Text(c, tx("发布已在设置里关闭")).FontSize(12).TextColor(t.TextMuted)
		if smallButton(c, btnSecondary, tx("去打开")).Clicked() {
			s.jumpSetting(tabOther, "other:artifacts", tx("允许发布到网上"))
		}
		return
	}
	if !st.cfgLoaded {
		if st.cfgLoading {
			ui.Text(c, tx("正在读取发布设置…")).FontSize(11.5).TextColor(pal.subtle)
		} else if st.cfgErr != "" {
			if smallButton(c, btnSecondary, tx("重试读取发布设置")).Clicked() {
				s.reloadArtifactConfig()
			}
		} else {
			if smallButton(c, btnSecondary, tx("配置发布")).Clicked() {
				s.openArtifactConfig()
			}
		}
		return
	}
	target := st.cfg.Target
	if target == "" || target == artifacts.TargetNone {
		ui.Text(c, tx("未配置发布目标")).FontSize(11.5).TextColor(t.TextMuted).Shrink(0)
		if smallButton(c, btnSecondary, tx("配置发布")).Clicked() {
			s.openArtifactConfig()
		}
		return
	}
	hasCred := (target == artifacts.TargetS3 && st.cfg.HasS3Secret) || (target == artifacts.TargetGist && st.cfg.HasGistToken)
	if !hasCred {
		ui.Text(c, tx("缺少发布凭据")).FontSize(11.5).TextColor(t.TextMuted).Shrink(0)
		if smallButton(c, btnSecondary, tx("补充发布凭据")).Clicked() {
			s.openArtifactConfig()
		}
		return
	}
	label := fmt.Sprintf(tx("发布到 %s"), artifactTargetLabel(target))
	if st.publishBusy {
		ui.Spinner(c)
	}
	if smallUsableButton(c, btnSecondary, label, !st.publishBusy).Clicked() && !st.publishBusy {
		st.publishAsk = artifactPublishKey(a.ID, n, target)
		st.publishTarget = target
		st.publishErr = ""
		st.publishStatus = ""
	}
}

func (s *Shell) artifactPublishConfirm(c *ui.Context, pal *palette, a artifacts.Artifact, n int) {
	t := c.Theme()
	st := &s.artifacts
	if st.publishAsk == "" {
		return
	}
	target := st.publishTarget
	if target == "" || st.publishAsk != artifactPublishKey(a.ID, n, target) {
		st.publishAsk = ""
		st.publishTarget = ""
		return
	}
	// The confirmation names the target and the published request checks
	// that the saved configuration still matches it. If the loaded setting
	// already differs, drop the stale confirmation instead of showing a
	// target different from what publishing would use.
	if st.cfgLoaded && st.cfg.Target != target {
		st.publishAsk = ""
		st.publishTarget = ""
		return
	}
	ui.Column(c).Shrink(0).Padding(8, 16, 12).Gap(8).Background(pal.waitFill).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, fmt.Sprintf(tx("确认发布到「%s」？"), artifactTargetLabel(target))).FontSize(12.5).FontWeight(600).TextColor(t.Text)
		ui.Text(c, fmt.Sprintf(tx("会把「%s」第 %d 版发布出去，拿到链接的人都能查看。"), artifactDisplayTitle(a.Title), n)).FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
		if st.publishErr != "" {
			errorNote(c, tx(st.publishErr))
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if smallUsableButton(c, btnPrimary, tx("确认发布"), !st.publishBusy).Clicked() && !st.publishBusy {
				s.publishArtifact(a, n, target)
			}
			if smallButton(c, btnGhost, tx("取消")).Clicked() && !st.publishBusy {
				st.publishAsk = ""
				st.publishTarget = ""
			}
			if st.publishBusy {
				ui.Spinner(c)
			}
		})
	})
}

func (s *Shell) artifactPublications(c *ui.Context, pal *palette, a artifacts.Artifact) {
	st := &s.artifacts
	if st.publishErr != "" && st.publishAsk == "" {
		ui.Row(c).Padding(0, 16, 8).Children(func() { errorNote(c, tx(st.publishErr)) })
	}
	if st.publishStatus != "" {
		ui.Text(c, tx(st.publishStatus)).FontSize(12).TextColor(pal.running).Padding(0, 16, 8).Selectable()
	}
	if st.retractStatus != "" {
		ui.Text(c, tx(st.retractStatus)).FontSize(12).TextColor(pal.running).Padding(0, 16, 8).Selectable()
	}
	if st.retractErr != "" {
		ui.Row(c).Padding(0, 16, 8).Children(func() { errorNote(c, tx(st.retractErr)) })
	}
	for _, target := range []string{artifacts.TargetS3, artifacts.TargetGist} {
		pub, ok := a.PublicationFor(target)
		if !ok {
			continue
		}
		ui.Column(c).Shrink(0).Padding(8, 16, 8).Gap(4).Background(pal.code).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, artifactTargetLabel(target)+fmt.Sprintf(tx(" · 第 %d 版"), pub.Version)).FontSize(11.5).FontWeight(600).TextColor(c.Theme().TextMuted).Shrink(0)
				ui.Spacer(c)
				if s.danger.waiting("artifact-retract:" + a.ID + ":" + target) {
					if removalButton(c, tx("确认撤回")).Key("artifact-retract-confirm:"+a.ID+":"+target).Clicked() && s.danger.press("artifact-retract:"+a.ID+":"+target) {
						s.retractArtifact(a.ID, target)
					}
					if smallButton(c, btnGhost, tx("取消")).Clicked() {
						s.danger.close()
					}
				} else {
					if smallButton(c, btnGhost, tx("撤回")).Key("artifact-retract:" + a.ID + ":" + target).Clicked() {
						s.danger.press("artifact-retract:" + a.ID + ":" + target)
					}
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, pub.URL).FontSize(12).Font(pal.mono).TextColor(c.Theme().Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(pub.URL).Selectable()
				if s.CopyText != nil {
					if smallButton(c, btnSecondary, tx("复制链接")).Clicked() {
						s.CopyText(pub.URL)
						st.publishStatus = "已复制链接"
					}
				}
				if iconButton(c, pal, icOpen, tx("在浏览器打开"), false).Size(26, 26).Clicked() {
					go openURL(pub.URL)
				}
			})
		})
	}
}

func (s *Shell) artifactDeleteAction(c *ui.Context, pal *palette, a artifacts.Artifact) {
	st := &s.artifacts
	key := "artifact-del:" + a.ID
	localKey := "artifact-del-local:" + a.ID
	hasRemote := len(a.Publications) > 0
	if s.danger.waiting(localKey) {
		ui.Text(c, tx("只删除本机成果和版本。线上发布不会撤回，线上地址仍可访问；删除后无法再从 Alcove 撤回。")).FontSize(11.5).TextColor(pal.subtle).LineHeight(1.5).Shrink(0)
		if removalButton(c, tx("确认只删本地")).Key("artifact-del-local-confirm:"+a.ID).Clicked() && s.danger.press(localKey) {
			st.deleteBusy = true
			st.deleteErr = ""
			s.deleteArtifactLocalOnly(a.ID)
		}
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			s.danger.close()
		}
		return
	}
	if s.danger.waiting(key) {
		confirmLabel := tx("确认删除")
		if hasRemote {
			confirmLabel = tx("确认撤回并删除")
			ui.Text(c, tx("这个成果还有未撤回的远端发布，删除前会先撤回远端副本；撤回失败时不会删除本地成果。")).FontSize(11.5).TextColor(pal.subtle).LineHeight(1.5).Shrink(0)
		}
		if removalButton(c, confirmLabel).Key("artifact-del-confirm:"+a.ID).Clicked() && s.danger.press(key) {
			st.deleteBusy = true
			st.deleteErr = ""
			s.deleteArtifact(a.ID)
		}
		if hasRemote && smallButton(c, btnGhost, tx("只删本地，线上保留")).Key("artifact-del-local:"+a.ID).Clicked() {
			s.danger.close()
			s.danger.press(localKey)
		}
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			s.danger.close()
		}
		return
	}
	if st.deleteBusy {
		ui.Spinner(c)
		return
	}
	if hasRemote && st.deleteErr != "" &&
		smallButton(c, btnSecondary, tx("只删本地，线上保留")).Key("artifact-del-local-retry:"+a.ID).Clicked() {
		s.danger.press(localKey)
		return
	}
	if removalButton(c, tx("删除")).Key("artifact-del:" + a.ID).Clicked() {
		// One published still asks: deleting it takes the page offline too.
		if s.confirms().SkipDeleteArtifact && !hasRemote {
			st.deleteBusy = true
			st.deleteErr = ""
			s.deleteArtifact(a.ID)
			return
		}
		s.danger.press(key)
	}
}

func (s *Shell) artifactMeta(c *ui.Context, pal *palette, a artifacts.Artifact, n int) {
	t := c.Theme()
	ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		tag(c, pal, s.artifactWorkspaceName(a.WorkspaceID))
		tag(c, pal, fmt.Sprintf(tx("第 %d 版"), n))
		if v, ok := a.FindVersion(n); ok {
			ui.Text(c, artifactSize(v.ByteSize)+" · "+when(v.CreatedAt)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
		}
		if a.OriginalFileName != "" {
			ui.Text(c, a.OriginalFileName).FontSize(11.5).Font(pal.mono).TextColor(pal.subtle).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(a.OriginalFileName)
		}
	})
	if a.TaskID != "" {
		title := s.artifactTaskLabel(a)
		if title != "" {
			ui.Text(c, fmt.Sprintf(tx("来自任务：%s"), title)).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		}
	}
}

func (s *Shell) artifactTaskLabel(a artifacts.Artifact) string {
	for _, v := range s.views {
		if tk := v.tasks[a.TaskID]; tk != nil {
			return taskTitle(tk)
		}
	}
	return ""
}

func (s *Shell) artifactSource(c *ui.Context, pal *palette, content string) {
	shown := content
	truncated := false
	if len(shown) > artifactSourceDisplayLimit {
		shown = shown[:artifactSourceDisplayLimit]
		for len(shown) > 0 && !utf8.ValidString(shown) {
			shown = shown[:len(shown)-1]
		}
		truncated = true
	}
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("源码")).FontSize(12).FontWeight(600).TextColor(c.Theme().TextMuted)
			if truncated {
				ui.Text(c, tx("内容较长，仅显示前 200 KB")).FontSize(11.5).TextColor(pal.subtle)
			}
		})
		ui.Column(c).Padding(12, 12).Radius(radL).Border(1, pal.hairline).Background(pal.code).Children(func() {
			ui.Text(c, shown).FontSize(12).Font(pal.mono).LineHeight(1.5).TextColor(c.Theme().Text).Selectable()
		})
	})
}

func (s *Shell) startArtifactPreview(a artifacts.Artifact, n int, dark bool) {
	st := &s.artifacts
	key := artifactPreviewKey(a.ID, n)
	st.closePreview()
	st.previewOpen = true
	st.previewFor = key
	if s.NewWebView == nil || s.App == nil || s.App.Artifacts == nil {
		st.previewErr = "当前环境不能内嵌预览，导出单文件后可用浏览器查看。"
		return
	}
	st.previewLoading = true
	id := a.ID
	go func() {
		fail := func(msg string) {
			s.post(func() {
				if st.previewFor != key {
					return
				}
				st.previewLoading = false
				st.previewErr = msg
			})
		}
		srv, err := s.ensurePreviewServer()
		if err != nil {
			fail(fmt.Sprintf(tx("无法启动本地预览服务：%s"), describe(err)))
			return
		}
		path, err := s.App.ArtifactPreviewFile(id, n)
		if err != nil {
			fail(fmt.Sprintf(tx("生成预览失败：%s"), describe(err)))
			return
		}
		u := srv.URL(path, dark)
		view, err := s.NewWebView()
		if err != nil {
			fail(fmt.Sprintf(tx("无法创建预览窗口：%s"), describe(err)))
			return
		}
		if view == nil {
			fail(tx("当前环境不能内嵌预览，导出单文件后可用浏览器查看。"))
			return
		}
		page := view.Page()
		page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			if web(req.URL) {
				u := req.URL
				go openURL(u)
			}
			return nil
		})
		page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
		if err := page.LoadURL(u); err != nil {
			view.Destroy()
			fail(fmt.Sprintf(tx("加载预览失败：%s"), describe(err)))
			return
		}
		s.post(func() {
			if st.previewFor != key {
				view.Destroy()
				return
			}
			if st.preview != nil && st.preview != view {
				st.preview.Destroy()
			}
			st.preview = view
			st.previewURL = u
			st.previewLoading = false
			st.previewErr = ""
		})
	}()
}

func (s *Shell) artifactPreviewBody(c *ui.Context, pal *palette, a artifacts.Artifact, n int) {
	t := c.Theme()
	st := &s.artifacts
	ui.Column(c).Grow(1).MinHeight(0).Padding(12, 16, 16).Children(func() {
		if st.previewErr != "" {
			ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, icAlert).Size(22, 22).TextColor(t.TextMuted)
				ui.Text(c, tx(st.previewErr)).FontSize(13).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(360)
			})
			return
		}
		if st.previewLoading || st.preview == nil || st.previewFor != artifactPreviewKey(a.ID, n) {
			ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Spinner(c).Size(18, 18)
				ui.Text(c, tx("正在准备预览…")).FontSize(13).TextColor(t.TextMuted)
			})
			return
		}
		ui.Column(c).Grow(1).MinHeight(0).Radius(radL).Border(1, pal.hairline).Clip().Children(func() {
			ui.WebView(c, st.preview).Grow(1)
		})
	})
}

func (s *Shell) exportArtifact(a artifacts.Artifact, n int) {
	st := &s.artifacts
	if s.App == nil || s.App.Artifacts == nil {
		st.exportBusy = false
		st.exportErr = "成果存储不可用"
		return
	}
	if s.SaveFile == nil {
		st.exportBusy = false
		st.exportErr = "当前环境不能选择保存位置，无法导出。"
		return
	}
	id := a.ID
	go func() {
		name, data, err := s.App.ExportArtifact(id, n)
		if err != nil {
			s.post(func() {
				st.exportBusy = false
				st.exportErr = fmt.Sprintf(tx("导出失败：%s"), describe(err))
			})
			return
		}
		path, err := s.SaveFile(name)
		if err != nil {
			s.post(func() {
				st.exportBusy = false
				st.exportErr = fmt.Sprintf(tx("导出失败：%s"), describe(err))
			})
			return
		}
		if path == "" {
			s.post(func() { st.exportBusy = false })
			return
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			s.post(func() {
				st.exportBusy = false
				st.exportErr = fmt.Sprintf(tx("写入导出文件失败：%s"), describe(err))
			})
			return
		}
		s.post(func() {
			st.exportBusy = false
			st.exportErr = ""
			st.exportStatus = fmt.Sprintf(tx("已导出到 %s"), path)
		})
	}()
}

func (s *Shell) publishArtifact(a artifacts.Artifact, n int, expectedTarget string) {
	st := &s.artifacts
	if s.App == nil || s.App.Artifacts == nil {
		st.publishBusy = false
		st.publishErr = "成果存储不可用"
		return
	}
	st.publishBusy = true
	st.publishAsk = ""
	st.publishTarget = ""
	st.publishErr = ""
	st.publishStatus = ""
	id := a.ID
	go func() {
		pub, err := s.App.PublishArtifactTo(context.Background(), id, n, expectedTarget)
		s.post(func() {
			st.publishBusy = false
			if err != nil {
				st.publishErr = fmt.Sprintf(tx("发布失败：%s"), describe(err))
				return
			}
			st.publishErr = ""
			st.publishStatus = fmt.Sprintf(tx("已发布到 %s，可以复制下方链接。"), artifactTargetLabel(pub.Target))
			s.loadArtifacts()
		})
	}()
}

func (s *Shell) retractArtifact(id, target string) {
	st := &s.artifacts
	if s.App == nil || s.App.Artifacts == nil {
		st.retractBusy = false
		st.retractErr = "成果存储不可用"
		return
	}
	st.retractBusy = true
	st.retractErr = ""
	st.retractStatus = ""
	go func() {
		err := s.App.RetractArtifact(context.Background(), id, target)
		s.post(func() {
			st.retractBusy = false
			if err != nil {
				st.retractErr = fmt.Sprintf(tx("撤回失败：%s"), describe(err))
				return
			}
			st.retractErr = ""
			st.retractStatus = "已撤回发布"
			st.publishAsk = ""
			st.publishTarget = ""
			st.publishStatus = ""
			s.loadArtifacts()
		})
	}()
}

func (s *Shell) deleteArtifact(id string) {
	s.deleteArtifactWith(id, func(id string) error { return s.App.DeleteArtifact(id) })
}

func (s *Shell) deleteArtifactLocalOnly(id string) {
	s.deleteArtifactWith(id, func(id string) error { return s.App.DeleteArtifactLocalOnly(id) })
}

func (s *Shell) deleteArtifactWith(id string, del func(string) error) {
	st := &s.artifacts
	if s.App == nil || s.App.Artifacts == nil {
		st.deleteBusy = false
		st.deleteErr = "成果存储不可用"
		return
	}
	st.deleteBusy = true
	st.deleteErr = ""
	go func() {
		err := del(id)
		s.post(func() {
			st.deleteBusy = false
			if err != nil {
				st.deleteErr = fmt.Sprintf(tx("删除失败：%s"), describe(err))
				return
			}
			if st.sel == id {
				st.resetDetail()
				st.sel = ""
			}
			s.loadArtifacts()
		})
	}()
}

func (s *Shell) artifactConfigDialog(c *ui.Context, pal *palette) {
	st := &s.artifacts
	if !st.cfgOpen {
		return
	}
	t := c.Theme()
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("artifact-publish-config").Width(560).MaxWidthPercent(92).MaxHeightPercent(86).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(tx("发布设置"))
		ui.Row(c).Padding(16, 20, 12).Children(func() {
			heading(c, tx("发布设置"), headingCard)
		})
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 20, 12).Gap(12).Children(func() {
				ui.Text(c, tx("成果默认只保存在本机。配置发布目标后，每次发布前都会再确认一次，发布后可以撤回。")).FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
				if st.cfgLoading && !st.cfgLoaded {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						ui.Text(c, tx("正在读取发布设置…")).FontSize(12.5).TextColor(t.TextMuted)
					})
					return
				}
				targetLabel := artifactTargetLabel(st.cfgDraft.Target)
				labels := make([]string, 0, len(artifactTargets))
				for _, tg := range artifactTargets {
					labels = append(labels, tx(tg.label))
				}
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, tx("发布目标")).FontSize(12).TextColor(t.TextMuted)
					if ui.Select(c, &targetLabel, labels).Label(tx("发布目标")).Width(260).Disabled(st.cfgBusy).Changed() {
						st.cfgDraft.Target = artifactTargetValue(targetLabel)
						st.cfgErr = ""
					}
				})
				switch st.cfgDraft.Target {
				case artifacts.TargetS3:
					ui.Text(c, tx("使用你自己的 S3 兼容存储。Secret Access Key 只保存在本机钥匙串里。")).FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
					s.artifactConfigField(c, pal, "Endpoint", "https://s3.example.com", &st.cfgDraft.S3.Endpoint, false, st.cfgBusy, "S3 Endpoint")
					s.artifactConfigField(c, pal, "Bucket", "my-bucket", &st.cfgDraft.S3.Bucket, false, st.cfgBusy, "S3 Bucket")
					s.artifactConfigField(c, pal, tx("区域"), "us-east-1", &st.cfgDraft.S3.Region, false, st.cfgBusy, tx("S3 区域"))
					s.artifactConfigField(c, pal, "Access Key ID", "AKIA...", &st.cfgDraft.S3.AccessKeyID, false, st.cfgBusy, "S3 Access Key ID")
					secretHint := "S3 Secret Access Key"
					if st.cfgDraft.HasS3Secret {
						secretHint = tx("已保存，留空表示保持不变")
					}
					s.artifactConfigField(c, pal, "Secret Access Key", secretHint, &st.s3Secret, true, st.cfgBusy, "S3 Secret Access Key")
					s.artifactConfigField(c, pal, tx("公开访问地址（可选）"), "https://cdn.example.com", &st.cfgDraft.S3.PublicBaseURL, false, st.cfgBusy, tx("公开访问地址"))
					s.artifactConfigField(c, pal, tx("前缀（可选）"), "artifacts", &st.cfgDraft.S3.Prefix, false, st.cfgBusy, tx("S3 前缀"))
				case artifacts.TargetGist:
					ui.Text(c, tx("发布到 GitHub Gist。令牌需要 gist 权限，只保存在本机钥匙串里。")).FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
					s.artifactConfigField(c, pal, tx("API 地址（可选）"), "https://api.github.com", &st.cfgDraft.Gist.APIBaseURL, false, st.cfgBusy, tx("Gist API 地址"))
					s.artifactConfigField(c, pal, tx("文件名（可选）"), tx("留空按成果标题生成"), &st.cfgDraft.Gist.FileName, false, st.cfgBusy, tx("Gist 文件名"))
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						toggle(c, &st.cfgDraft.Gist.Public)
						ui.Text(c, tx("公开 Gist")).FontSize(12.5).TextColor(t.Text)
						ui.Text(c, tx("不公开的 Gist 也能凭链接查看")).FontSize(11.5).TextColor(pal.subtle)
					})
					tokenHint := "GitHub Token"
					if st.cfgDraft.HasGistToken {
						tokenHint = tx("已保存，留空表示保持不变")
					}
					s.artifactConfigField(c, pal, "GitHub Token", tokenHint, &st.gistToken, true, st.cfgBusy, "GitHub Token")
				default:
					ui.Text(c, tx("发布已关闭。成果只保存在本机，不会上传到任何地方。")).FontSize(12.5).TextColor(t.TextMuted).LineHeight(1.5)
				}
				if st.cfgErr != "" {
					errorNote(c, tx(st.cfgErr))
				}
			})
		})
		ui.Row(c).Gap(8).Padding(12, 20).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if st.cfgDraft.HasS3Secret || st.cfgDraft.HasGistToken {
				if s.danger.waiting("artifact-cfg-clear") {
					if removalButton(c, tx("确认清除")).Clicked() && s.danger.press("artifact-cfg-clear") {
						s.clearArtifactConfig()
					}
					if smallButton(c, btnGhost, tx("取消")).Clicked() {
						s.danger.close()
					}
				} else {
					if removalButton(c, tx("清除已保存凭据")).Clicked() {
						s.danger.press("artifact-cfg-clear")
					}
				}
			}
			ui.Spacer(c)
			if st.cfgBusy {
				ui.Spinner(c)
			}
			if usableButton(c, btnSecondary, tx("取消"), !st.cfgBusy).Clicked() && !st.cfgBusy {
				s.closeArtifactConfig()
			}
			if usableButton(c, btnPrimary, tx("保存"), !st.cfgBusy && st.cfgLoaded).Clicked() && !st.cfgBusy && st.cfgLoaded {
				s.saveArtifactConfig()
			}
		})
	})
	if !open && !st.cfgBusy {
		s.closeArtifactConfig()
	}
}

func (s *Shell) artifactConfigField(c *ui.Context, pal *palette, label, placeholder string, value *string, secret, disabled bool, aria string) {
	t := c.Theme()
	ui.Column(c).Gap(4).Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
		in := textField(c, pal, value, btnM, !disabled).Label(aria).Placeholder(placeholder)
		if secret {
			in.Password()
		}
	})
}

func (s *Shell) saveArtifactConfig() {
	st := &s.artifacts
	if st.cfgBusy || s.App == nil || s.App.Artifacts == nil {
		return
	}
	st.cfgBusy = true
	st.cfgErr = ""
	cfg := st.cfgDraft
	s3Secret, gistToken := st.s3Secret, st.gistToken
	go func() {
		err := s.App.SaveArtifactPublishConfig(cfg, s3Secret, gistToken)
		s.post(func() {
			st.cfgBusy = false
			if err != nil {
				st.cfgErr = fmt.Sprintf(tx("保存发布设置失败：%s"), describe(err))
				return
			}
			st.s3Secret, st.gistToken = "", ""
			st.cfgOpen = false
			st.cfgStatus = "发布设置已保存"
			st.publishAsk = ""
			st.publishTarget = ""
			st.cfgLoaded = false
			st.cfgTried = false
			s.reloadArtifactConfig()
		})
	}()
}

func (s *Shell) clearArtifactConfig() {
	st := &s.artifacts
	if st.cfgBusy || s.App == nil || s.App.Artifacts == nil {
		return
	}
	st.cfgBusy = true
	st.cfgErr = ""
	go func() {
		err := s.App.ClearArtifactPublishConfig()
		s.post(func() {
			st.cfgBusy = false
			if err != nil {
				st.cfgErr = fmt.Sprintf(tx("清除发布设置失败：%s"), describe(err))
				return
			}
			st.cfgOpen = false
			st.cfg = artifacts.PublishConfig{Target: artifacts.TargetNone}
			st.cfgDraft = artifacts.PublishConfig{Target: artifacts.TargetNone}
			st.s3Secret, st.gistToken = "", ""
			st.publishAsk = ""
			st.publishTarget = ""
			st.cfgStatus = "已清除发布设置"
			st.cfgLoaded = false
			st.cfgTried = false
			s.reloadArtifactConfig()
		})
	}()
}
