package bots

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// ImportedMemoryFile is the sidecar written inside a staged import draft
// directory when the owner opts to inherit memory from an external agent.
const ImportedMemoryFile = ".imported-memory.json"

const (
	maxImportedMemoryBytes   = 8 << 20  // 8 MiB total archive budget
	maxImportedMemoryFile    = 1 << 20  // 1 MiB per single memory file
	maxImportedOwnerNoteSize = 7600     // safely under OwnerNotes 8 KiB entry cap
	maxImportedOwnerContext  = 30 << 10 // safely under OwnerNotes 32 KiB total cap
	maxImportedOwnerEntries  = 199      // leave 1 slot for overflow pointer
)

// ImportedMemory holds all text memory files collected from an external agent
// (MEMORY.md, USER.md, memories/*, memory/*), with credential-like lines
// scrubbed. On confirm, all files are archived under <botDir>/memory/imported/
// and prioritized entries are loaded into <botDir>/memory/owner.json.
type ImportedMemory struct {
	Files         map[string]string `json:"files,omitempty"`
	Order         []string          `json:"order,omitempty"`
	RedactedLines int               `json:"redactedLines,omitempty"`
	TotalBytes    int               `json:"totalBytes,omitempty"`
}

// Empty reports whether no memory files were collected.
func (m ImportedMemory) Empty() bool {
	return len(m.Files) == 0
}

// collectExternalMemory gathers memory files from primaryDir and optional
// sharedDirs (such as ~/.hermes when importing a named profile). Primary files
// win on relative path collision.
func collectExternalMemory(primaryDir string, sharedDirs ...string) ImportedMemory {
	mem := ImportedMemory{Files: map[string]string{}}
	seen := map[string]bool{}
	dirs := make([]string, 0, 1+len(sharedDirs))
	if primaryDir != "" {
		dirs = append(dirs, primaryDir)
	}
	for _, d := range sharedDirs {
		if d != "" && d != primaryDir {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return mem
	}

	addFile := func(relKey, fullPath string) {
		relKey = path.Clean(filepath.ToSlash(relKey))
		if relKey == "" || relKey == "." || strings.HasPrefix(relKey, "/") || strings.HasPrefix(relKey, "../") || strings.Contains(relKey, "/../") {
			return
		}
		if seen[relKey] {
			return
		}
		fi, err := os.Lstat(fullPath)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > maxImportedMemoryFile {
			return
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil || !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0) {
			return
		}
		cleaned, redacted := scrubCredentialLines(string(raw))
		cleaned = strings.TrimSpace(cleaned)
		if cleaned == "" {
			return
		}
		if mem.TotalBytes+len(cleaned) > maxImportedMemoryBytes {
			return
		}
		seen[relKey] = true
		mem.Files[relKey] = cleaned
		mem.Order = append(mem.Order, relKey)
		mem.RedactedLines += redacted
		mem.TotalBytes += len(cleaned)
	}

	// 1. High-priority core memory files first.
	coreFiles := []string{"USER.md", "MEMORY.md", "memories/USER.md", "memories/MEMORY.md"}
	for _, dir := range dirs {
		for _, rel := range coreFiles {
			addFile(rel, filepath.Join(dir, filepath.FromSlash(rel)))
		}
	}

	// 2. Walk memories/ and memory/ subdirectories recursively.
	type diskEntry struct {
		rel  string
		full string
		core bool
	}
	for _, dir := range dirs {
		var found []diskEntry
		for _, sub := range []string{"memories", "memory"} {
			root := filepath.Join(dir, sub)
			if !dirExists(root) {
				continue
			}
			_ = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if de.IsDir() {
					if strings.HasPrefix(de.Name(), ".") {
						return filepath.SkipDir
					}
					return nil
				}
				if !de.Type().IsRegular() || strings.HasPrefix(de.Name(), ".") {
					return nil
				}
				ext := strings.ToLower(filepath.Ext(de.Name()))
				switch ext {
				case ".md", ".txt", ".json", ".jsonl":
				default:
					return nil
				}
				rel, err := filepath.Rel(dir, p)
				if err != nil {
					return nil
				}
				rel = filepath.ToSlash(rel)
				if strings.Count(rel, "/") > 4 {
					return nil
				}
				isCore := strings.HasPrefix(rel, "memory/core/") || strings.HasPrefix(rel, "memories/core/")
				found = append(found, diskEntry{rel: rel, full: p, core: isCore})
				return nil
			})
		}
		// Core files first, then reverse lexicographical order so recent
		// dated logs (e.g. memory/2026-12-19.md) are prioritized into owner.json.
		sort.Slice(found, func(i, j int) bool {
			if found[i].core != found[j].core {
				return found[i].core
			}
			return found[i].rel > found[j].rel
		})
		for _, f := range found {
			addFile(f.rel, f.full)
		}
	}

	return mem
}

func scrubCredentialLines(text string) (string, int) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	redacted := 0
	for i, line := range lines {
		if credentialLine.MatchString(line) {
			lines[i] = "[已过滤疑似凭据]"
			redacted++
		}
	}
	return strings.Join(lines, "\n"), redacted
}

// SaveStagedMemory writes mem into draftDir/.imported-memory.json.
func SaveStagedMemory(draftDir string, mem ImportedMemory) error {
	p := filepath.Join(draftDir, ImportedMemoryFile)
	if mem.Empty() {
		_ = os.Remove(p)
		return nil
	}
	return fsutil.WriteJSON(p, mem, 0o600)
}

// LoadStagedMemory reads draftDir/.imported-memory.json if present.
func LoadStagedMemory(draftDir string) (ImportedMemory, bool, error) {
	p := filepath.Join(draftDir, ImportedMemoryFile)
	if !fileExists(p) {
		return ImportedMemory{}, false, nil
	}
	var mem ImportedMemory
	if err := fsutil.ReadJSON(p, &mem); err != nil {
		return ImportedMemory{}, false, err
	}
	if mem.Empty() {
		return ImportedMemory{}, false, nil
	}
	return mem, true, nil
}

// ApplyImportedMemory writes inherited memory into a newly installed bot's
// memory/ directory:
//   - All raw memory files are archived under <botDir>/memory/imported/<rel>
//     so no historical memory is ever lost.
//   - Prioritized entries are written into <botDir>/memory/owner.json
//     (OwnerNotes) so they are immediately active in the bot's context and
//     editable in Alcove's Bot Manager.
func ApplyImportedMemory(botDir string, mem ImportedMemory) error {
	if mem.Empty() {
		return nil
	}
	memRoot := filepath.Join(botDir, "memory")
	if err := os.MkdirAll(memRoot, 0o700); err != nil {
		return err
	}

	order := mem.Order
	if len(order) == 0 {
		for k := range mem.Files {
			order = append(order, k)
		}
		sort.Strings(order)
	}

	// 1. Archive every memory file under memory/imported/<rel>.
	archiveRoot := filepath.Join(memRoot, "imported")
	archivedCount := 0
	for _, rel := range order {
		body, ok := mem.Files[rel]
		if !ok || strings.TrimSpace(body) == "" {
			continue
		}
		clean := path.Clean(filepath.ToSlash(rel))
		if clean == "" || clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
			continue
		}
		dst := filepath.Join(archiveRoot, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := fsutil.WriteFile(dst, []byte(body+"\n"), 0o600); err != nil {
			return err
		}
		archivedCount++
	}

	// 2. Populate memory/owner.json within OwnerNotes limits (200 entries / 32 KiB).
	var notes OwnerNotes
	overflowed := false
	for _, rel := range order {
		body, ok := mem.Files[rel]
		if !ok || strings.TrimSpace(body) == "" {
			continue
		}
		chunks := splitMemoryChunks(rel, body, maxImportedOwnerNoteSize)
		for _, ch := range chunks {
			if len(notes.Entries) >= maxImportedOwnerEntries {
				overflowed = true
				break
			}
			trial := OwnerNotes{
				Revision: notes.Revision + 1,
				Entries:  append(append([]Note(nil), notes.Entries...), Note{ID: notes.Revision + 1, Text: ch}),
			}
			if len(trial.Context()) > maxImportedOwnerContext {
				overflowed = true
				break
			}
			notes = trial
		}
		if overflowed {
			break
		}
	}

	if overflowed && archivedCount > 0 {
		notes.Revision++
		notes.Entries = append(notes.Entries, Note{
			ID:   notes.Revision,
			Text: fmt.Sprintf("完整历史记忆（共 %d 个文件）已全部归档在 memory/imported/ 目录下，需要查阅更早记录时可使用 memory_read 读取。", archivedCount),
		})
	}

	if len(notes.Entries) > 0 {
		if err := fsutil.WriteJSON(filepath.Join(memRoot, "owner.json"), notes, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func splitMemoryChunks(label, body string, maxBytes int) []string {
	prefix := fmt.Sprintf("[%s]\n", label)
	full := prefix + strings.TrimSpace(body)
	if len(full) <= maxBytes {
		return []string{full}
	}
	var out []string
	paras := strings.Split(strings.TrimSpace(body), "\n\n")
	cur := prefix
	flush := func() {
		if t := strings.TrimSpace(cur); t != "" && t != strings.TrimSpace(prefix) {
			out = append(out, t)
		}
		cur = prefix
	}
	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len(cur)+len(p)+2 <= maxBytes {
			if cur == prefix {
				cur += p
			} else {
				cur += "\n\n" + p
			}
			continue
		}
		flush()
		if len(prefix)+len(p) <= maxBytes {
			cur = prefix + p
			continue
		}
		// Single paragraph exceeds maxBytes: split safely on UTF-8 boundaries.
		rem := p
		limit := maxBytes - len(prefix)
		for len(rem) > 0 {
			if len(rem) <= limit {
				out = append(out, prefix+rem)
				break
			}
			cut := limit
			for cut > 0 && !utf8.ValidString(rem[:cut]) {
				cut--
			}
			if cut == 0 {
				break
			}
			out = append(out, prefix+strings.TrimSpace(rem[:cut]))
			rem = strings.TrimSpace(rem[cut:])
		}
	}
	flush()
	return out
}
