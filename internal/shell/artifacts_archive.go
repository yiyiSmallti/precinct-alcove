package shell

import (
	"encoding/json"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// archivedBlock is a fenced HTML, Markdown or chart block an assistant wrote.
type archivedBlock struct {
	sourceKey string
	title     string
	kind      string
	language  string
	content   string
}

// archivedFile is a generated .html/.md file the task left in its folder.
type archivedFile struct {
	sourceKey string
	relPath   string
	title     string
	kind      string
	language  string
}

// taskArtifactBatch is what one finished turn contributes to the library.
type taskArtifactBatch struct {
	workspaceID string
	taskID      string
	dir         string
	blocks      []archivedBlock
	files       []archivedFile
}

// archiveTaskOutputs queues the outputs of a finished turn for archiving.
// Parsing the transcript is cheap and happens here; file reads and writes
// happen on a background goroutine so the window never waits on disk.
func (s *Shell) archiveTaskOutputs(v *wsView, t *taskView) {
	if s.App == nil || s.App.Artifacts == nil || v == nil || t == nil || t.session == nil {
		return
	}
	entries := append([]*events.Entry(nil), t.session.Entries...)
	fallback := taskTitle(t)
	batch := taskArtifactBatch{
		workspaceID: v.ws.ID,
		taskID:      t.meta.ID,
		dir:         taskDir(v, t),
		blocks:      collectArtifactBlocks(entries, t.meta.ID, fallback),
		files:       collectArtifactFiles(entries, v.ws.ID, t.meta.ID, taskDir(v, t)),
	}
	if len(batch.blocks) == 0 && len(batch.files) == 0 {
		return
	}
	go s.runTaskArtifactBatch(batch)
}

func collectArtifactBlocks(entries []*events.Entry, taskID, fallback string) []archivedBlock {
	var out []archivedBlock
	var walk func(list []*events.Entry, prefix string, depth int)
	walk = func(list []*events.Entry, prefix string, depth int) {
		if depth > 8 || len(out) >= 64 {
			return
		}
		for i, e := range list {
			if e == nil {
				continue
			}
			key := e.UID
			if key == "" {
				key = e.Key
			}
			if key == "" {
				key = "entry-" + itoa(i)
			}
			if prefix != "" {
				key = prefix + "/" + key
			}
			if e.Kind == events.Assistant && !e.Streaming {
				for _, b := range parseArtifactFences(e.Text) {
					if len(out) >= 64 {
						return
					}
					out = append(out, archivedBlock{
						sourceKey: "task:" + taskID + ":block:" + key + ":" + itoa(b.index) + ":" + b.lang,
						title:     artifactBlockTitle(b.kind, b.language, b.content, fallback),
						kind:      b.kind,
						language:  b.language,
						content:   b.content,
					})
				}
			}
			if len(e.AgentEntries) > 0 {
				walk(e.AgentEntries, key+"/agent", depth+1)
			}
		}
	}
	walk(entries, "", 0)
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

type parsedArtifactBlock struct {
	index    int
	lang     string
	kind     string
	language string
	content  string
}

func parseArtifactFences(text string) []parsedArtifactBlock {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []parsedArtifactBlock
	blockIndex := 0
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		ch, n, info, ok := fenceOpen(trimmed)
		if !ok {
			continue
		}
		lang := strings.ToLower(strings.TrimSpace(info))
		if j := strings.IndexAny(lang, " \t"); j >= 0 {
			lang = lang[:j]
		}
		var body []string
		for i++; i < len(lines); i++ {
			if fenceCloses(strings.TrimSpace(lines[i]), ch, n) {
				break
			}
			body = append(body, lines[i])
		}
		idx := blockIndex
		blockIndex++
		kind, language, wanted := artifactBlockKind(lang)
		if !wanted {
			continue
		}
		content := strings.Join(body, "\n")
		if strings.TrimSpace(content) == "" || len(content) > artifacts.MaxContentBytes {
			continue
		}
		out = append(out, parsedArtifactBlock{index: idx, lang: lang, kind: kind, language: language, content: content})
	}
	return out
}

func fenceOpen(trimmed string) (byte, int, string, bool) {
	if len(trimmed) < 3 {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	info := trimmed[n:]
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	return ch, n, info, true
}

func fenceCloses(trimmed string, ch byte, n int) bool {
	if len(trimmed) < n || trimmed[0] != ch {
		return false
	}
	i := 0
	for i < len(trimmed) && trimmed[i] == ch {
		i++
	}
	if i < n {
		return false
	}
	return strings.TrimSpace(trimmed[i:]) == ""
}

func artifactBlockKind(lang string) (kind, language string, ok bool) {
	switch lang {
	case "html":
		return artifacts.KindHTML, "html", true
	case "markdown", "md":
		return artifacts.KindMarkdown, "markdown", true
	case "chart":
		return artifacts.KindChart, artifacts.LangChart, true
	case "mermaid":
		return artifacts.KindChart, artifacts.LangMermaid, true
	}
	return "", "", false
}

var (
	artifactTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	artifactH1Re    = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	artifactTagRe   = regexp.MustCompile(`(?s)<[^>]*>`)
)

func artifactBlockTitle(kind, language, content, fallback string) string {
	fallback = strings.TrimSpace(fallback)
	var title string
	switch kind {
	case artifacts.KindMarkdown:
		for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "#") {
				rest := strings.TrimLeft(t, "#")
				if strings.TrimSpace(rest) != "" && (len(t) > len(rest)) && (t[len(rest)-1] == ' ' || t[len(rest)-1] == '\t') {
					title = strings.TrimSpace(rest)
					break
				}
			}
		}
	case artifacts.KindHTML:
		if m := artifactTitleRe.FindStringSubmatch(content); m != nil {
			title = cleanHTMLTitle(m[1])
		}
		if title == "" {
			if m := artifactH1Re.FindStringSubmatch(content); m != nil {
				title = cleanHTMLTitle(m[1])
			}
		}
	case artifacts.KindChart:
		if language != artifacts.LangMermaid {
			var chart struct {
				Title string `json:"title"`
			}
			if json.Unmarshal([]byte(content), &chart) == nil {
				title = strings.TrimSpace(chart.Title)
			}
		}
	}
	if title == "" {
		title = fallback
	}
	if kind == artifacts.KindChart {
		suffix := tx("图表")
		if language == artifacts.LangMermaid {
			suffix = tx("Mermaid 图")
		}
		if title == "" {
			title = suffix
		} else {
			title += " · " + suffix
		}
	}
	if title == "" {
		title = tx("未命名成果")
	}
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120])
	}
	return title
}

func cleanHTMLTitle(s string) string {
	s = artifactTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}

func collectArtifactFiles(entries []*events.Entry, workspaceID, taskID, dir string) []archivedFile {
	if dir == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []archivedFile
	for _, f := range changesIn(entries).files {
		if f.deleted || f.outside {
			continue
		}
		rel, ok := safeTaskRel(dir, f.path)
		if !ok {
			continue
		}
		ext := strings.ToLower(filepath.Ext(rel))
		var kind, language string
		switch ext {
		case ".html", ".htm":
			kind, language = artifacts.KindHTML, "html"
		case ".md":
			kind, language = artifacts.KindMarkdown, "markdown"
		default:
			continue
		}
		slashRel := filepath.ToSlash(rel)
		if seen[slashRel] {
			continue
		}
		seen[slashRel] = true
		base := filepath.Base(rel)
		title := strings.TrimSuffix(base, filepath.Ext(base))
		if strings.TrimSpace(title) == "" {
			title = tx("未命名成果")
		}
		out = append(out, archivedFile{
			sourceKey: "task:" + taskID + ":file:" + slashRel,
			relPath:   rel,
			title:     title,
			kind:      kind,
			language:  language,
		})
	}
	return out
}

func safeTaskRel(dir, p string) (string, bool) {
	if strings.TrimSpace(p) == "" || strings.ContainsRune(p, 0) {
		return "", false
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	var abs string
	if filepath.IsAbs(p) {
		abs = filepath.Clean(p)
	} else {
		abs = filepath.Join(base, filepath.Clean(p))
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func (s *Shell) runTaskArtifactBatch(b taskArtifactBatch) {
	changed := false
	for _, blk := range b.blocks {
		_, did, err := s.App.ArchiveArtifact(artifacts.AddInput{
			WorkspaceID: b.workspaceID,
			TaskID:      b.taskID,
			SourceKey:   blk.sourceKey,
			Title:       blk.title,
			Kind:        blk.kind,
			Language:    blk.language,
			Content:     []byte(blk.content),
		})
		if err == nil && did {
			changed = true
		}
	}
	if len(b.files) > 0 && b.dir != "" {
		rootReal, rootErr := filepath.EvalSymlinks(b.dir)
		if rootErr == nil {
			for _, f := range b.files {
				abs := filepath.Join(b.dir, f.relPath)
				fileReal, err := filepath.EvalSymlinks(abs)
				if err != nil {
					continue
				}
				rel, err := filepath.Rel(rootReal, fileReal)
				if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
					continue
				}
				content, ok := readArtifactFile(fileReal)
				if !ok {
					continue
				}
				_, did, err := s.App.ArchiveArtifact(artifacts.AddInput{
					WorkspaceID:      b.workspaceID,
					TaskID:           b.taskID,
					SourceKey:        f.sourceKey,
					Title:            f.title,
					Kind:             f.kind,
					Language:         f.language,
					OriginalFileName: filepath.Base(f.relPath),
					Content:          content,
				})
				if err == nil && did {
					changed = true
				}
			}
		}
	}
	if changed {
		s.post(func() {
			if s.page == PageArtifacts {
				s.loadArtifacts()
			}
		})
	}
}

func readArtifactFile(path string) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > artifacts.MaxContentBytes {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, artifacts.MaxContentBytes+1))
	if err != nil || len(b) == 0 || len(b) > artifacts.MaxContentBytes {
		return nil, false
	}
	return b, true
}
