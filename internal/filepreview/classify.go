// Package filepreview serves read-only HTML and raw previews of local files
// over a loopback HTTP server so Alcove can preview arbitrary workspace files
// inside its right-hand WebView pane without external network dependencies.
package filepreview

import (
	"bytes"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind identifies how a file is rendered in the preview pane.
type Kind string

const (
	KindImage    Kind = "image"
	KindPDF      Kind = "pdf"
	KindVideo    Kind = "video"
	KindAudio    Kind = "audio"
	KindMarkdown Kind = "markdown"
	KindHTML     Kind = "html"
	KindJSON     Kind = "json"
	KindCSV      Kind = "csv"
	KindDocx     Kind = "docx"
	KindXlsx     Kind = "xlsx"
	KindPptx     Kind = "pptx"
	KindArchive  Kind = "archive"
	KindCode     Kind = "code"
	KindNotebook Kind = "notebook"
	KindBinary   Kind = "binary"
)

// FileMeta summarizes a file for the preview pane's header and fallback view.
type FileMeta struct {
	Path      string
	Name      string
	Ext       string
	Kind      Kind
	KindLabel string
	Language  string
	Size      int64
	ModTime   time.Time
	IsDir     bool
	Err       string
}

var imageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".webp": true, ".svg": true, ".bmp": true, ".ico": true, ".avif": true,
}

var videoExts = map[string]bool{
	".mp4": true, ".webm": true, ".mov": true, ".m4v": true, ".ogv": true,
}

var audioExts = map[string]bool{
	".mp3": true, ".wav": true, ".ogg": true, ".m4a": true, ".flac": true, ".aac": true,
}

var markdownExts = map[string]bool{
	".md": true, ".markdown": true, ".mdx": true,
}

var htmlExts = map[string]bool{
	".html": true, ".htm": true,
}

var jsonExts = map[string]bool{
	".json": true, ".jsonl": true, ".ndjson": true,
}

var csvExts = map[string]bool{
	".csv": true, ".tsv": true,
}

var codeLangs = map[string]string{
	".go": "Go", ".js": "JavaScript", ".mjs": "JavaScript", ".cjs": "JavaScript",
	".jsx": "JSX", ".ts": "TypeScript", ".mts": "TypeScript", ".cts": "TypeScript",
	".tsx": "TSX", ".py": "Python", ".rs": "Rust", ".java": "Java", ".kt": "Kotlin",
	".kts": "Kotlin", ".c": "C", ".h": "C/C++", ".cpp": "C++", ".cc": "C++",
	".cxx": "C++", ".hpp": "C++", ".cs": "C#", ".rb": "Ruby", ".php": "PHP",
	".swift": "Swift", ".m": "Objective-C", ".mm": "Objective-C++",
	".sh": "Shell", ".bash": "Shell", ".zsh": "Shell", ".fish": "Shell",
	".ps1": "PowerShell", ".bat": "Batch", ".cmd": "Batch",
	".sql": "SQL", ".css": "CSS", ".scss": "SCSS", ".less": "Less",
	".xml": "XML", ".xsl": "XML", ".plist": "XML",
	".yaml": "YAML", ".yml": "YAML", ".toml": "TOML", ".ini": "INI",
	".cfg": "Config", ".conf": "Config", ".properties": "Properties",
	".env": "Env", ".txt": "纯文本", ".log": "日志",
	".diff": "Diff", ".patch": "Patch", ".proto": "Protobuf",
	".graphql": "GraphQL", ".gql": "GraphQL", ".vue": "Vue", ".svelte": "Svelte",
	".lua": "Lua", ".r": "R", ".dart": "Dart", ".zig": "Zig", ".nim": "Nim",
	".ex": "Elixir", ".exs": "Elixir", ".erl": "Erlang", ".hs": "Haskell",
	".scala": "Scala", ".groovy": "Groovy", ".gradle": "Gradle",
	".tf": "Terraform", ".hcl": "HCL", ".nix": "Nix",
	".tex": "LaTeX", ".rst": "reStructuredText", ".adoc": "AsciiDoc",
	".mod": "Go Mod", ".sum": "Go Sum", ".lock": "Lockfile",
}

var specialTextNames = map[string]string{
	"makefile": "Makefile", "gnumakefile": "Makefile",
	"dockerfile": "Dockerfile", "containerfile": "Dockerfile",
	"vagrantfile": "Ruby", "gemfile": "Ruby", "rakefile": "Ruby",
	"podfile": "Ruby", "justfile": "Justfile", "cmakelists.txt": "CMake",
	"license": "纯文本", "licence": "纯文本", "readme": "纯文本",
	"authors": "纯文本", "notice": "纯文本", "changelog": "纯文本",
	".gitignore": "Git", ".gitattributes": "Git", ".gitmodules": "Git",
	".dockerignore": "Ignore", ".editorconfig": "INI", ".npmrc": "INI",
	".eslintrc": "JSON", ".prettierrc": "JSON", ".babelrc": "JSON",
}

// Inspect stats and classifies path for preview.
func Inspect(path string) FileMeta {
	clean := filepath.Clean(path)
	name := filepath.Base(clean)
	ext := strings.ToLower(filepath.Ext(name))
	meta := FileMeta{
		Path: clean,
		Name: name,
		Ext:  ext,
	}
	st, err := os.Stat(clean)
	if err != nil {
		meta.Err = err.Error()
		meta.Kind = KindBinary
		meta.KindLabel = "文件"
		return meta
	}
	meta.Size = st.Size()
	meta.ModTime = st.ModTime()
	meta.IsDir = st.IsDir()
	if meta.IsDir {
		meta.Kind = KindBinary
		meta.KindLabel = "文件夹"
		return meta
	}

	kind, lang := classifyByName(name, ext)
	if kind == "" {
		if looksLikeText(clean, st.Size()) {
			kind = KindCode
			lang = "纯文本"
		} else {
			kind = KindBinary
		}
	}
	meta.Kind = kind
	meta.Language = lang
	meta.KindLabel = kindLabel(kind, ext, lang)
	return meta
}

func classifyByName(name, ext string) (Kind, string) {
	switch {
	case imageExts[ext]:
		return KindImage, ""
	case ext == ".pdf":
		return KindPDF, ""
	case videoExts[ext]:
		return KindVideo, ""
	case audioExts[ext]:
		return KindAudio, ""
	case markdownExts[ext]:
		return KindMarkdown, "Markdown"
	case htmlExts[ext]:
		return KindHTML, "HTML"
	case jsonExts[ext]:
		return KindJSON, "JSON"
	case csvExts[ext]:
		if ext == ".tsv" {
			return KindCSV, "TSV"
		}
		return KindCSV, "CSV"
	case ext == ".ipynb":
		return KindNotebook, "Jupyter"
	case ext == ".docx":
		return KindDocx, ""
	case ext == ".xlsx":
		return KindXlsx, ""
	case ext == ".pptx":
		return KindPptx, ""
	case ext == ".zip":
		return KindArchive, ""
	}
	if lang, ok := codeLangs[ext]; ok {
		return KindCode, lang
	}
	lower := strings.ToLower(name)
	if lang, ok := specialTextNames[lower]; ok {
		return KindCode, lang
	}
	if strings.HasPrefix(lower, ".env.") || strings.HasPrefix(lower, "dockerfile.") {
		return KindCode, "Config"
	}
	return "", ""
}

func kindLabel(kind Kind, ext, lang string) string {
	switch kind {
	case KindImage:
		return "图片"
	case KindPDF:
		return "PDF"
	case KindVideo:
		return "视频"
	case KindAudio:
		return "音频"
	case KindMarkdown:
		return "Markdown"
	case KindHTML:
		return "HTML"
	case KindJSON:
		return "JSON"
	case KindCSV:
		if ext == ".tsv" {
			return "TSV 表格"
		}
		return "CSV 表格"
	case KindNotebook:
		return "Jupyter 笔记本"
	case KindDocx:
		return "Word 文档"
	case KindXlsx:
		return "Excel 表格"
	case KindPptx:
		return "PPT 演示"
	case KindArchive:
		return "压缩包"
	case KindCode:
		if lang != "" {
			return lang
		}
		return "文本"
	default:
		if ext != "" {
			return strings.ToUpper(strings.TrimPrefix(ext, "."))
		}
		return "二进制文件"
	}
}

// looksLikeText samples the beginning of path to determine whether an unknown
// extension contains valid UTF-8 text without NUL bytes.
func looksLikeText(path string, size int64) bool {
	if size == 0 {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false
	}
	sample := buf[:n]
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	// Trim up to 3 trailing bytes in case the read cut through a multi-byte UTF-8 rune.
	for trim := 0; trim < 4 && len(sample) > 0; trim++ {
		if utf8.Valid(sample) {
			return true
		}
		sample = sample[:len(sample)-1]
	}
	return false
}

// mimeType returns the HTTP Content-Type for a raw file response.
func mimeType(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".pdf":
		return "application/pdf"
	case ".svg":
		return "image/svg+xml"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".wav":
		return "audio/wav"
	case ".flac":
		return "audio/flac"
	case ".ogg":
		return "audio/ogg"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
