package shell

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/textenc"
)

const (
	editorExtraFold  = "other:editor-extra"
	diffSettingsFold = "other:diff"
)

type editorNumber struct {
	label string
	value int
}

var editorLineHeights = []editorNumber{{"默认", 0}, {"紧凑", 130}, {"宽松", 170}, {"很宽松", 200}}

var editorWeights = []editorNumber{{"默认", 0}, {"细", 300}, {"中等", 500}, {"粗", 700}}

// diffEncodings are what the diff viewer can read text as.
var diffEncodings = []struct{ id, name string }{
	{"", "只读 UTF-8"},
	{textenc.Auto, "自动识别"},
	{textenc.GB18030, "简体中文（GBK）"},
	{textenc.Big5, "繁体中文（Big5）"},
	{textenc.ShiftJIS, "日文（Shift JIS）"},
	{textenc.EUCKR, "韩文（EUC-KR）"},
	{textenc.Western, "西欧（Windows-1252）"},
}

func diffEncodingName(id string) string {
	for _, e := range diffEncodings {
		if e.id == id {
			return tx(e.name)
		}
	}
	return id
}

// editorExtraSettings draws the editor and diff defaults, on the 通用 page after 编辑器.
func (s *Shell) editorExtraSettings(c *ui.Context, pal *palette) {
	o := s.settings.Diff
	save := func() {
		s.settings.Diff = o
		s.applyEditorSettingsToOpen()
		s.saveSettings(s.settings)
	}
	onOff := func(label, hint string, on bool, set func(bool)) {
		prefRow(c, pal, label, hint, func() {
			if toggle(c, &on).Label(label).Changed() {
				set(on)
			}
		})
	}
	number := func(key, label, hint string, options []editorNumber, at *int) {
		prefRow(c, pal, label, hint, func() {
			labels := make([]string, len(options))
			for i, x := range options {
				labels[i] = tx(x.label)
			}
			// -1 is a value set by hand in the file.
			cur := slices.IndexFunc(options, func(x editorNumber) bool { return x.value == *at })
			if segmentPick(c, pal, key, label, &cur, labels...) {
				*at = options[cur].value
				save()
			}
		})
	}
	s.collapsibleGroup(c, pal, editorExtraFold, tx("文件显示与打开"), editorExtraSummary(o), false, func() {
		number("editor-line-height", tx("编辑器行高"), tx("编辑代码时行与行之间的距离"), editorLineHeights, &o.LineHeight)
		number("editor-font-weight", tx("编辑器字重"), tx("字体没有对应的粗细时，会用最接近的一种"), editorWeights, &o.FontWeight)
		onOff(tx("编辑器连字"), tx("把 =>、!= 这类符号连成一个图形，需要字体支持"), !o.NoLigatures, func(on bool) { o.NoLigatures = !on; save() })
		onOff(tx("默认显示逐行作者"), tx("打开代码文件时，直接显示每行是谁在什么时候改的"), o.InlineBlame, func(on bool) { o.InlineBlame = on; save() })
		prefRow(c, pal, tx("Markdown 默认视图"), tx("打开 Markdown 文件时先看排好版的预览，还是先看源码"), func() {
			cur := 0
			if o.MarkdownSource {
				cur = 1
			}
			if segmentPick(c, pal, "markdown-view", tx("Markdown 默认视图"), &cur, tx("预览"), tx("源码")) {
				o.MarkdownSource = cur == 1
				save()
			}
		})
		onOff(tx("单击只用一个临时标签"), tx("在文件树里单击的文件共用一个标签；双击文件或标签，或开始编辑，就会一直留着"), o.PreviewTabs, func(on bool) { o.PreviewTabs = on; save() })
		onOff(tx("文件树跟随链接文件夹"), tx("可以在文件树里展开链接到别处的文件夹；关闭后点它会在系统文件管理器里打开"), !s.settings.Files.NoFollowLinks, func(on bool) {
			s.settings.Files.NoFollowLinks = !on
			s.saveSettings(s.settings)
		})
	})
	if s.elsewhere() {
		return // the viewer's options are of the computer it runs on
	}

	p := s.diffPrefsShown()
	s.collapsibleGroup(c, pal, diffSettingsFold, tx("改动对比"), diffSummary(p), false, func() {
		prefRow(c, pal, tx("对比方式"), tx("这里的设置和改动页面上方的按钮是同一份，在哪边改都一样"), func() {
			cur := 0
			if p.Split {
				cur = 1
			}
			if segmentPick(c, pal, "diff-mode", tx("对比方式"), &cur, tx("单列"), tx("并排")) {
				p.Split = cur == 1
				s.setDiffPrefs(p)
			}
		})
		flag := func(label, hint string, at *bool) {
			onOff(label, hint, *at, func(on bool) { *at = on; s.setDiffPrefs(p) })
		}
		flag(tx("长行自动换行"), tx("改动里超出宽度的行折到下一行"), &p.Wrap)
		flag(tx("显示空白改动"), tx("只改了空格、缩进的行也算改动"), &p.Spaces)
		flag(tx("折叠未改动的部分"), tx("只显示改动和它前后几行，其余可以点开"), &p.Fold)
		flag(tx("显示改动文件树"), tx("在改动左侧列出改过的文件"), &p.Tree)
		prefRow(c, pal, tx("文件编码"), tx("怎么读不是 UTF-8 的文件；只读 UTF-8 时，这些文件会显示为二进制文件"), func() {
			names := make([]string, len(diffEncodings))
			for i, e := range diffEncodings {
				names[i] = tx(e.name)
			}
			pick := diffEncodingName(p.Encoding)
			if ui.Select(c, &pick, names).Label(tx("文件编码")).Width(240).Changed() {
				if i := slices.Index(names, pick); i >= 0 {
					p.Encoding = diffEncodings[i].id
					s.setDiffPrefs(p)
				}
			}
		})
	})
}

func editorExtraSummary(o app.DiffOptions) string {
	var parts []string
	if o.InlineBlame {
		parts = append(parts, tx("逐行作者"))
	}
	if o.MarkdownSource {
		parts = append(parts, tx("Markdown 源码"))
	}
	if o.PreviewTabs {
		parts = append(parts, tx("临时标签"))
	}
	if len(parts) == 0 {
		return tx("行高、字重、Markdown、文件树")
	}
	return strings.Join(parts, " · ")
}

func diffSummary(p diffPrefs) string {
	mode := tx("单列")
	if p.Split {
		mode = tx("并排")
	}
	return mode + " · " + diffEncodingName(p.Encoding)
}

// editorExtraSettingRows indexes what editorExtraSettings draws.
func (s *Shell) editorExtraSettingRows(add settingIndex) {
	row := func(fold, title, keywords string) { add(fold, title, title, keywords) }
	add(editorExtraFold, editorExtraFold, tx("文件显示与打开"), "编辑器 文件 预览 editor files")
	row(editorExtraFold, tx("编辑器行高"), "行距 间距 line height")
	row(editorExtraFold, tx("编辑器字重"), "粗细 字体 font weight")
	row(editorExtraFold, tx("编辑器连字"), "字体 符号 ligatures")
	row(editorExtraFold, tx("默认显示逐行作者"), "谁改的 提交 blame git")
	row(editorExtraFold, tx("Markdown 默认视图"), "预览 源码 渲染 markdown view")
	row(editorExtraFold, tx("单击只用一个临时标签"), "预览标签 文件树 双击 preview tab")
	row(editorExtraFold, tx("文件树跟随链接文件夹"), "符号链接 软链接 symlink follow")
	if s.elsewhere() {
		return
	}
	add(diffSettingsFold, diffSettingsFold, tx("改动对比"), "差异 diff 改动")
	row(diffSettingsFold, tx("对比方式"), "差异 并排 单列 diff side by side inline")
	row(diffSettingsFold, tx("长行自动换行"), "差异 换行 diff word wrap")
	row(diffSettingsFold, tx("显示空白改动"), "差异 忽略空白 空格 diff whitespace")
	row(diffSettingsFold, tx("折叠未改动的部分"), "差异 折叠 上下文 diff collapse unchanged")
	row(diffSettingsFold, tx("显示改动文件树"), "差异 文件列表 diff file tree")
	row(diffSettingsFold, tx("文件编码"), "差异 乱码 GBK UTF-8 识别 diff encoding charset")
}
