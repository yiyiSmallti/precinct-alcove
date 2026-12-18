package app

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/skillshare"
	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
)

// The page a share link shows in a browser: what the skills are, every file
// in them, what the check before sharing found, and how to open it in
// Alcove. On S3 it is an HTML page next to the document, which it names; in
// a Gist a Markdown file GitHub shows above it.

// tx is copy in the user's language: the page is in the sharer's.
func tx(source string) string { return i18n.T(source) }

const (
	sharePageHTML = "index.html"
	// sharePageGist sorts before the document, so GitHub shows it first.
	sharePageGist = "Alcove-README.md"
	// downloadURL is where Alcove is got.
	downloadURL = "https://github.com/yiyiSmallti/precinct-alcove/releases/latest"
)

// sharePageFile is one file in the page's list.
type sharePageFile struct {
	Path, Size string
	Script     bool
}

// sharePageSkill is one skill in the page.
type sharePageSkill struct {
	Name, Description, Summary string
	Files                      []sharePageFile
}

// sharePage is what the page says, in the user's language.
type sharePage struct {
	Lang, Name, Meta, Open, OpenHint, PasteHint, NoAlcove, Download string
	SafetyTitle, Scan, Scripts, Review, FilesTitle, Script          string
	Skills                                                          []sharePageSkill
}

func shareSize(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func newSharePage(name string, at time.Time, p *SkillSharePlan) sharePage {
	pg := sharePage{
		Lang: i18n.Language(), Name: name,
		Meta:        fmt.Sprintf(tx("Alcove 技能 · %d 个 · %s 分享"), len(p.Bundles), at.Local().Format("2006-01-02")),
		Open:        tx("在 Alcove 中打开"),
		OpenHint:    tx("已经装了 Alcove：点上面的按钮，或复制这个网页的地址，在 Alcove「技能 → 导入 → 从分享链接安装」里粘贴。先看清里面的文件，再决定装不装。"),
		PasteHint:   tx("已经装了 Alcove：复制这个网页的地址，在 Alcove「技能 → 导入 → 从分享链接安装」里粘贴。先看清里面的文件，再决定装不装。"),
		NoAlcove:    tx("还没有 Alcove？"),
		Download:    tx("下载 Alcove"),
		SafetyTitle: tx("安全检查"),
		Scan:        tx("分享前 Alcove 检查了全部文件，没有发现密钥或令牌。"),
		Review:      tx("在 Alcove 里安装前会列出全部文件，确认后才会安装。技能会影响智能体怎么做事，只安装你信任的人给的。"),
		FilesTitle:  tx("文件"),
		Script:      tx("脚本"),
	}
	if n := len(p.Findings); n > 0 {
		pg.Scan = fmt.Sprintf(tx("分享前 Alcove 检查了全部文件，有 %d 处看起来像密码或令牌，分享的人看过后确认可以公开。"), n)
	}
	scripts := 0
	for _, b := range p.Bundles {
		sk := sharePageSkill{Name: b.Name, Description: b.Description}
		total := 0
		for _, f := range b.Files() {
			total += f.Size
			if f.Script {
				scripts++
			}
			sk.Files = append(sk.Files, sharePageFile{Path: f.Path, Size: shareSize(f.Size), Script: f.Script})
		}
		sk.Summary = fmt.Sprintf(tx("%d 个文件 · %s"), len(sk.Files), shareSize(total))
		pg.Skills = append(pg.Skills, sk)
	}
	pg.Scripts = tx("里面没有脚本。")
	if scripts > 0 {
		pg.Scripts = fmt.Sprintf(tx("里面有 %d 个脚本，智能体可能会运行它们。"), scripts)
	}
	return pg
}

// The button's link carries the page's own address, which is known only
// once it is up: the script fills it in.
var sharePageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>{{.Name}}</title>
<link rel="alternate" type="` + skillshare.MediaType + `" href="` + skillshare.FileName + `">
<style>
:root{color-scheme:light dark;--fg:#1d1d1f;--muted:#6e6e73;--line:#d2d2d7;--card:#f5f5f7;--accent:#0a66d8}
@media (prefers-color-scheme:dark){:root{--fg:#f5f5f7;--muted:#a1a1a6;--line:#3a3a3c;--card:#1c1c1e;--accent:#4c9bff}}
body{margin:0;font:15px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;color:var(--fg)}
main{max-width:760px;margin:0 auto;padding:40px 20px 64px}
h1{font-size:28px;margin:0 0 4px}h2{font-size:17px;margin:32px 0 8px}h3{font-size:15px;margin:0}
.muted{color:var(--muted);font-size:13px}
.open{display:inline-block;margin:20px 0 8px;padding:10px 20px;border-radius:10px;background:var(--accent);color:#fff;text-decoration:none;font-weight:600}
.card{border:1px solid var(--line);border-radius:12px;padding:14px 16px;margin:12px 0}
.safety{background:var(--card);border-radius:12px;padding:12px 16px}
.safety p{margin:4px 0}
ul{list-style:none;padding:0;margin:8px 0 0}
li{display:flex;gap:8px;align-items:center;padding:3px 0;border-top:1px solid var(--line);font-size:13px}
code{font:12.5px ui-monospace,SFMono-Regular,Menlo,monospace;flex:1;min-width:0;overflow-wrap:anywhere}
.tag{font-size:11.5px;padding:0 6px;border-radius:6px;border:1px solid var(--line)}
a{color:var(--accent)}
</style>
</head>
<body>
<main>
<h1>{{.Name}}</h1>
<div class="muted">{{.Meta}}</div>
<a class="open" id="open" href="alcove://skills/open">{{.Open}}</a>
<p class="muted">{{.OpenHint}}<br>{{.NoAlcove}} <a href="` + downloadURL + `">{{.Download}}</a></p>
<h2>{{.SafetyTitle}}</h2>
<div class="safety"><p>{{.Scan}}</p><p>{{.Scripts}}</p><p class="muted">{{.Review}}</p></div>
<h2>{{.FilesTitle}}</h2>
{{range .Skills}}<div class="card">
<h3>{{.Name}}</h3>
{{if .Description}}<div>{{.Description}}</div>{{end}}
<div class="muted">{{.Summary}}</div>
<ul>{{range .Files}}<li><code>{{.Path}}</code>{{if .Script}}<span class="tag">{{$.Script}}</span>{{end}}<span class="muted">{{.Size}}</span></li>{{end}}</ul>
</div>
{{end}}</main>
<script>document.getElementById("open").href="alcove://skills/open?link="+encodeURIComponent(location.href.split("#")[0])</script>
</body>
</html>
`))

// sharePageMarkdown escapes text for a Markdown paragraph.
var sharePageMarkdown = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`, "<", "&lt;", ">", "&gt;", "#", `\#`, "|", `\|`, "!", `\!`, "~", `\~`)

// markdown is the page for a Gist. GitHub drops alcove:// links, so it
// says where to paste the address instead.
func (pg sharePage) markdown() []byte {
	var b strings.Builder
	esc := sharePageMarkdown.Replace
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", esc(pg.Name), esc(pg.Meta))
	fmt.Fprintf(&b, "%s\n\n%s [%s](%s)\n\n", esc(pg.PasteHint), esc(pg.NoAlcove), esc(pg.Download), downloadURL)
	fmt.Fprintf(&b, "## %s\n\n- %s\n- %s\n- %s\n\n", esc(pg.SafetyTitle), esc(pg.Scan), esc(pg.Scripts), esc(pg.Review))
	fmt.Fprintf(&b, "## %s\n", esc(pg.FilesTitle))
	for _, sk := range pg.Skills {
		fmt.Fprintf(&b, "\n### %s\n\n", esc(sk.Name))
		if sk.Description != "" {
			fmt.Fprintf(&b, "%s\n\n", esc(sk.Description))
		}
		fmt.Fprintf(&b, "%s\n\n", esc(sk.Summary))
		// A fence longer than any run of backticks in a path.
		fence := "```"
		for _, f := range sk.Files {
			for strings.Contains(f.Path, fence) {
				fence += "`"
			}
		}
		fmt.Fprintf(&b, "%stext\n", fence)
		for _, f := range sk.Files {
			line := f.Path + "  " + f.Size
			if f.Script {
				line += "  [" + pg.Script + "]"
			}
			b.WriteString(line + "\n")
		}
		b.WriteString(fence + "\n")
	}
	return []byte(b.String())
}

// sharePageFor is the page for target.
func sharePageFor(target, name string, at time.Time, p *SkillSharePlan) (*artifacts.FilePage, error) {
	pg := newSharePage(name, at, p)
	if target == artifacts.TargetGist {
		return &artifacts.FilePage{Name: sharePageGist, ContentType: "text/markdown; charset=utf-8", Data: pg.markdown()}, nil
	}
	var buf bytes.Buffer
	if err := sharePageTemplate.Execute(&buf, pg); err != nil {
		return nil, err
	}
	return &artifacts.FilePage{Name: sharePageHTML, ContentType: "text/html; charset=utf-8", Data: buf.Bytes()}, nil
}
