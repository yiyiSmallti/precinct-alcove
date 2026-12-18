// Package skillshare is what a shared skill link holds and how it is read:
// one JSON document with the files of one or more skills, checked in full
// before any of it is shown or installed, and fetched only over https from
// public addresses.
package skillshare

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// FileName is the document's name in a bucket and in a Gist.
const FileName = "alcove-skills.json"

// MediaType is the document's, where a page links to it.
const MediaType = "application/vnd.alcove-skills+json"

const (
	format  = "alcove-skills"
	version = 1

	// MaxContent is the most the files of one share may add up to.
	MaxContent = 32 << 20
	// MaxFiles and MaxSkills bound one share.
	MaxFiles  = 2000
	MaxSkills = 50
	// maxDocument leaves room for base64 and JSON escapes over MaxContent.
	maxDocument = 64 << 20
)

// File is one file of a skill.
type File struct {
	Path string // relative to the skill's folder, slash separated
	Data []byte
	Exec bool
}

// Skill is one skill of a share.
type Skill struct {
	Name, Description string
	Files             []File
}

// Package is what a link holds.
type Package struct {
	Name      string
	CreatedAt time.Time
	Skills    []Skill
	Digest    string // over names, paths, modes and contents
}

type fileDoc struct {
	Path     string `json:"path"`
	Size     int    `json:"size"`
	SHA256   string `json:"sha256"`
	Exec     bool   `json:"executable,omitempty"`
	Encoding string `json:"encoding"` // text | base64
	Content  string `json:"content"`
}

type skillDoc struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Files       []fileDoc `json:"files"`
}

type document struct {
	Format    string     `json:"format"`
	Version   int        `json:"version"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"createdAt"`
	Digest    string     `json:"digest"`
	Skills    []skillDoc `json:"skills"`
}

var (
	skillName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	reserved  = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\..*)?$`)
)

// checkPath refuses a path that leaves the skill's folder, that Alcove would
// not have shared (a hidden file), or that some system cannot hold.
func checkPath(p string) error {
	bad := fmt.Errorf("文件路径不安全：%q", p)
	if p == "" || len(p) > 1024 || !utf8.ValidString(p) || path.IsAbs(p) || path.Clean(p) != p {
		return bad
	}
	segs := strings.Split(p, "/")
	if len(segs) > 16 {
		return bad
	}
	for _, seg := range segs {
		if strings.HasPrefix(seg, ".") || len(seg) > 255 || strings.ContainsAny(seg, `\:*?"<>|`) ||
			strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") || reserved.MatchString(seg) ||
			strings.ContainsFunc(seg, func(r rune) bool {
				return r < 0x20 || r == 0x7f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
			}) {
			return bad
		}
	}
	return nil
}

func digestOf(skills []Skill) string {
	h := sha256.New()
	for _, sk := range skills {
		fmt.Fprintf(h, "skill %q\n", sk.Name)
		for _, f := range sk.Files {
			fmt.Fprintf(h, "%q %t %x\n", f.Path, f.Exec, sha256.Sum256(f.Data))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// check is the one gate both ends pass: what is wrong with the skills, or nil.
func check(skills []Skill) error {
	if len(skills) == 0 {
		return errors.New("没有可分享的技能")
	}
	if len(skills) > MaxSkills {
		return fmt.Errorf("一次最多分享 %d 个技能", MaxSkills)
	}
	names := map[string]bool{}
	files, size := 0, 0
	for _, sk := range skills {
		if len(sk.Name) > 64 || !skillName.MatchString(sk.Name) || reserved.MatchString(sk.Name) {
			return fmt.Errorf("技能名无效：%q", sk.Name)
		}
		if names[sk.Name] {
			return fmt.Errorf("有两个技能都叫 %s，一次只能分享其中一个", sk.Name)
		}
		names[sk.Name] = true
		seen := map[string]bool{} // every file, and every folder on the way to one
		doc := false
		for _, f := range sk.Files {
			if err := checkPath(f.Path); err != nil {
				return err
			}
			doc = doc || f.Path == "SKILL.md"
			files++
			size += len(f.Data)
			if files > MaxFiles || size > MaxContent {
				return errors.New("一次分享不能超过 32 MB 或 2000 个文件")
			}
			key := strings.ToLower(f.Path)
			if _, ok := seen[key]; ok {
				return fmt.Errorf("有的系统分不清大小写，这个文件名重复了：%s", f.Path)
			}
			seen[key] = true
			for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
				if seen[dir] {
					return fmt.Errorf("文件和文件夹重名：%s", f.Path)
				}
				seen[dir] = false
			}
		}
		if !doc {
			return fmt.Errorf("技能 %s 里没有 SKILL.md", sk.Name)
		}
	}
	return nil
}

// Encode checks skills and writes the document a link points at, with the
// digest of what it holds. Text stays readable; anything else is base64.
func Encode(name string, at time.Time, skills []Skill) (doc []byte, digest string, err error) {
	sorted := slices.Clone(skills)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for i := range sorted {
		sorted[i].Files = slices.Clone(sorted[i].Files)
		fs := sorted[i].Files
		sort.Slice(fs, func(a, b int) bool { return fs[a].Path < fs[b].Path })
	}
	if err := check(sorted); err != nil {
		return nil, "", err
	}
	digest = digestOf(sorted)
	out := document{Format: format, Version: version, Name: name, CreatedAt: at.UTC(), Digest: digest}
	for _, sk := range sorted {
		d := skillDoc{Name: sk.Name, Description: sk.Description}
		for _, f := range sk.Files {
			fd := fileDoc{Path: f.Path, Size: len(f.Data), SHA256: fmt.Sprintf("%x", sha256.Sum256(f.Data)), Exec: f.Exec, Encoding: "text"}
			if f.Text() {
				fd.Content = string(f.Data)
			} else {
				fd.Encoding, fd.Content = "base64", base64.StdEncoding.EncodeToString(f.Data)
			}
			d.Files = append(d.Files, fd)
		}
		out.Skills = append(out.Skills, d)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(out); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), digest, nil
}

// Text reports whether the file reads as text.
func (f File) Text() bool { return utf8.Valid(f.Data) && bytes.IndexByte(f.Data, 0) < 0 }

var scriptExts = []string{".sh", ".bash", ".zsh", ".fish", ".py", ".js", ".mjs", ".cjs", ".ts", ".rb", ".pl", ".php", ".lua", ".go", ".ps1", ".psm1", ".bat", ".cmd", ".vbs", ".applescript", ".scpt", ".command", ".exe", ".dll", ".dylib", ".so", ".jar", ".app", ".msi", ".wasm"}

// Script reports whether the file can be run: by its mode, its name or its
// first line.
func (f File) Script() bool {
	return f.Exec || slices.Contains(scriptExts, strings.ToLower(path.Ext(f.Path))) || bytes.HasPrefix(f.Data, []byte("#!"))
}

var errNotShare = errors.New("这个链接里没有 Alcove 技能")

// Decode reads a document somebody else wrote. Nothing in it is trusted:
// paths, sizes and hashes are all checked before it is returned.
func Decode(b []byte) (*Package, error) {
	var d document
	if len(b) > maxDocument {
		return nil, errors.New("分享的内容太大，已停止读取")
	}
	if err := json.Unmarshal(b, &d); err != nil || d.Format != format {
		return nil, errNotShare
	}
	if d.Version != version {
		return nil, errors.New("这个链接用了更新的格式，请先更新 Alcove")
	}
	broken := errors.New("内容和清单对不上，可能下载不完整或被改过")
	var skills []Skill
	for _, sd := range d.Skills {
		sk := Skill{Name: sd.Name, Description: clip(sd.Description, 1000)}
		for _, fd := range sd.Files {
			f := File{Path: fd.Path, Exec: fd.Exec}
			switch fd.Encoding {
			case "text":
				f.Data = []byte(fd.Content)
			case "base64":
				data, err := base64.StdEncoding.DecodeString(fd.Content)
				if err != nil {
					return nil, broken
				}
				f.Data = data
			default:
				return nil, broken
			}
			if len(f.Data) != fd.Size || fmt.Sprintf("%x", sha256.Sum256(f.Data)) != fd.SHA256 {
				return nil, broken
			}
			sk.Files = append(sk.Files, f)
		}
		skills = append(skills, sk)
	}
	if err := check(skills); err != nil {
		return nil, err
	}
	if digestOf(skills) != d.Digest {
		return nil, broken
	}
	return &Package{Name: clip(d.Name, 120), CreatedAt: d.CreatedAt, Skills: skills, Digest: d.Digest}, nil
}

// clip is s as one line of at most n characters.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
