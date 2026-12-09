package bots

// Sharing a bot (ADR 0012 design 8): <name>.alcovebot is the bot's folder
// as a zip archive, without memory/, home/ and secrets. Importing it, or
// taking one the organisation distributes, stages the folder for the
// add-contact page; only the owner's 确认 makes it a contact.

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// PackageExt is the file extension of an exported bot.
const PackageExt = ".alcovebot"

// sharedPath reports whether p (slash-separated, relative) is a part of a
// bot that travels in a package: the definition, SOUL, spec and avatar,
// skills, scripts and examples. memory/, home/ and everything else stay.
func sharedPath(p string) bool {
	if p != path.Clean(p) || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.HasPrefix(p, "../") || p == ".." {
		return false
	}
	switch p {
	case "bot.json", "SOUL.md", "BOT.md", "avatar.png":
		return true
	}
	switch {
	case strings.HasPrefix(p, "skills/") && strings.Count(p, "/") >= 2,
		strings.HasPrefix(p, "scripts/") && len(p) > len("scripts/"),
		strings.HasPrefix(p, "examples/") && strings.HasSuffix(p, ".md") && strings.Count(p, "/") == 1:
		for _, part := range strings.Split(p, "/") {
			if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
				return false
			}
		}
		return true
	}
	return false
}

// Export packs the bot's folder. The definition goes without its home
// device: the importer's device becomes the bot's home.
func (s *Store) Export(id string) ([]byte, string, error) {
	b, err := s.Get(id)
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	def := b.Def
	def.Home = ""
	raw, err := json.MarshalIndent(def, "", "  ")
	if err != nil {
		return nil, "", err
	}
	put := func(name string, mode fs.FileMode, data []byte) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Unix(0, 0).UTC()}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	if err := put("bot.json", 0o600, raw); err != nil {
		return nil, "", err
	}
	var files []string
	err = filepath.WalkDir(b.Dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(b.Dir, p)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			if rel != "." && (rel == "memory" || rel == "home" || strings.HasPrefix(e.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if e.Type().IsRegular() && rel != "bot.json" && sharedPath(rel) {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Strings(files)
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(b.Dir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, "", err
		}
		mode := fs.FileMode(0o600)
		if strings.HasPrefix(rel, "scripts/") {
			mode = 0o700
		}
		if err := put(rel, mode, data); err != nil {
			return nil, "", err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	if buf.Len() > MaxBotSize {
		return nil, "", fmt.Errorf("bot 文件夹打包后 %d 字节，超过 20 MB", buf.Len())
	}
	name := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(b.Name)
	if strings.TrimSpace(name) == "" {
		name = b.ID
	}
	return buf.Bytes(), name + PackageExt, nil
}

// Package is a read .alcovebot: its definition and files by path.
type Package struct {
	Def    Def
	Files  map[string][]byte
	Digest string // SHA-256 of the archive, hex
}

// ReadPackage reads and checks an archive: only the shared parts of a bot
// folder, plain files, at most MaxBotSize in all.
func ReadPackage(data []byte) (Package, error) {
	if len(data) > MaxBotSize {
		return Package{}, fmt.Errorf("文件 %d 字节，超过 20 MB", len(data))
	}
	sum := sha256.Sum256(data)
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Package{}, fmt.Errorf("不是 %s 文件：%v", PackageExt, err)
	}
	p := Package{Files: map[string][]byte{}, Digest: hex.EncodeToString(sum[:])}
	total := int64(0)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() || !sharedPath(f.Name) {
			return Package{}, fmt.Errorf("%s 里有不该带的东西：%s", PackageExt, f.Name)
		}
		if _, dup := p.Files[f.Name]; dup {
			return Package{}, fmt.Errorf("%s 里 %s 出现了两次", PackageExt, f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return Package{}, err
		}
		body, err := io.ReadAll(io.LimitReader(rc, MaxBotSize-total+1))
		rc.Close()
		if err != nil {
			return Package{}, err
		}
		total += int64(len(body))
		if total > MaxBotSize {
			return Package{}, errors.New("解开后超过 20 MB")
		}
		p.Files[f.Name] = body
	}
	raw, ok := p.Files["bot.json"]
	if !ok {
		return Package{}, fmt.Errorf("%s 里没有 bot.json", PackageExt)
	}
	if err := json.Unmarshal(raw, &p.Def); err != nil {
		return Package{}, fmt.Errorf("bot.json：%v", err)
	}
	if err := ValidID(p.Def.ID); err != nil {
		return Package{}, err
	}
	if soul := p.Files["SOUL.md"]; len(soul) > MaxSoul {
		return Package{}, errors.New("SOUL.md 超过 16 KiB")
	}
	return p, nil
}

// Stage writes a package into the workshop's area as a draft waiting on
// the add-contact page: the definition with source, no home, and version
// at least 1. A staged draft of the same id is replaced.
func (w *Workshop) Stage(p Package, source, origin string, now time.Time) (DraftState, error) {
	dir := w.Dir(p.Def.ID)
	if err := os.RemoveAll(dir); err != nil {
		return DraftState{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return DraftState{}, err
	}
	d := p.Def
	d.Source, d.Home = source, ""
	if d.Version < 1 {
		d.Version = 1
	}
	for name, body := range p.Files {
		if name == "bot.json" {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return DraftState{}, err
		}
		mode := fs.FileMode(0o600)
		if strings.HasPrefix(name, "scripts/") {
			mode = 0o700
		}
		if err := fsutil.WriteFile(full, body, mode); err != nil {
			return DraftState{}, err
		}
	}
	if err := fsutil.WriteJSON(filepath.Join(dir, "bot.json"), d, 0o600); err != nil {
		return DraftState{}, err
	}
	st := DraftState{ID: d.ID, Stage: StageProposed, Digest: p.Digest, Origin: origin, Updated: now}
	return st, w.SaveState(st)
}

// ImportStamp names the staged package a page shows.
func ImportStamp(st DraftState) string {
	if len(st.Digest) >= 16 {
		return "i-" + st.Digest[:16]
	}
	return "i-" + st.Digest
}

// Discard removes a staged draft.
func (w *Workshop) Discard(id string) error {
	if err := ValidID(id); err != nil {
		return err
	}
	return os.RemoveAll(w.Dir(id))
}
