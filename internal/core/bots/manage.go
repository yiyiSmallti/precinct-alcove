package bots

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Editor keeps the raw SOUL (including front matter) and a revision of both files.
type Editor struct {
	Bot
	Raw      string
	revision []byte
	original string
}

func (s *Store) Editor(id string) (Editor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.editorLocked(id)
}
func (s *Store) editorLocked(id string) (Editor, error) {
	b, err := s.Get(id)
	if err != nil {
		return Editor{}, err
	}
	raw, err := os.ReadFile(filepath.Join(b.Dir, "SOUL.md"))
	if err != nil && !os.IsNotExist(err) {
		return Editor{}, err
	}
	rev, err := os.ReadFile(filepath.Join(b.Dir, "bot.json"))
	return Editor{b, string(raw), rev, string(raw)}, err
}

var ErrChanged = errors.New("内容已变更，请重新打开后编辑")

func (s *Store) SaveEditor(e Editor) (Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.editorLocked(e.ID)
	if err != nil {
		return Bot{}, err
	}
	if !bytes.Equal(e.revision, cur.revision) || e.original != cur.Raw {
		return Bot{}, ErrChanged
	}
	d := cur.Def
	d.Signature, d.Skills, d.Tools, d.MCPOff, d.Triggers = e.Signature, e.Skills, e.Tools, e.MCPOff, e.Triggers
	d.Hands.Executors = e.Hands.Executors
	if e.Hands.Workspaces != cur.Hands.Workspaces {
		if cur.Source != SourceSelf || (e.Hands.Workspaces != WorkspaceIsolated && (cur.Hands.Workspaces != WorkspaceIsolated || e.Hands.Workspaces != "ask")) {
			return Bot{}, errors.New("不能修改这个 Bot 的工作区模式")
		}
		d.Hands.Workspaces = e.Hands.Workspaces
	}
	if err := Validate(d); err != nil {
		return Bot{}, err
	}
	if Allowed(d.Tools, MakeTool) && !Allowed(cur.Tools, MakeTool) {
		return Bot{}, errors.New("不能授予创建 Bot 的工具")
	}
	raw := e.Raw
	if raw == cur.Raw {
		raw = ""
	} else if strings.TrimSpace(raw) == "" || len(raw) > MaxSoul {
		return Bot{}, errors.New("人设不能为空或超过 16 KiB")
	}
	return s.putLocked(d, raw)
}

// Merge only fields understood by this version, even in nested objects.
// Trigger extensions follow their stable ID across reordering.
func mergeConfig(old, known, next map[string]json.RawMessage) map[string]json.RawMessage {
	for k := range known {
		if _, ok := next[k]; !ok {
			delete(old, k)
		}
	}
	for k, v := range next {
		var a, b, c map[string]json.RawMessage
		if json.Unmarshal(old[k], &a) == nil && a != nil && json.Unmarshal(known[k], &b) == nil && json.Unmarshal(v, &c) == nil && c != nil {
			v, _ = json.Marshal(mergeConfig(a, b, c))
		} else if k == "triggers" {
			var rows, updated []map[string]json.RawMessage
			if json.Unmarshal(old[k], &rows) == nil && json.Unmarshal(v, &updated) == nil {
				for i, row := range updated {
					j := slices.IndexFunc(rows, func(r map[string]json.RawMessage) bool { return row["id"] != nil && bytes.Equal(row["id"], r["id"]) })
					if j < 0 && i < len(rows) && rows[i]["id"] == nil && row["id"] == nil && bytes.Equal(row["kind"], rows[i]["kind"]) {
						j = i
					}
					if j >= 0 {
						var tr Trigger
						buf, _ := json.Marshal(rows[j])
						_ = json.Unmarshal(buf, &tr)
						updated[i] = mergeConfig(rows[j], knownFields(tr), row)
					}
				}
				v, _ = json.Marshal(updated)
			}
		}
		old[k] = v
	}
	return old
}
func knownFields(v any) map[string]json.RawMessage {
	data, _ := json.Marshal(v)
	var out map[string]json.RawMessage
	_ = json.Unmarshal(data, &out)
	return out
}

func (s *Store) putLocked(d Def, soul string) (Bot, error) {
	dir := s.dir(d.ID)
	if err := os.MkdirAll(filepath.Join(dir, "memory"), 0700); err != nil {
		return Bot{}, err
	}
	config, sp := filepath.Join(dir, "bot.json"), filepath.Join(dir, "SOUL.md")
	data, err := json.Marshal(d)
	if err != nil {
		return Bot{}, err
	}
	old, err := os.ReadFile(config)
	if err == nil {
		var prev Def
		if err = json.Unmarshal(old, &prev); err != nil {
			return Bot{}, err
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(old, &fields); err != nil || fields == nil {
			return Bot{}, ErrChanged
		}
		if err = fsutil.WriteFile(config+".bak", old, 0600); err != nil {
			return Bot{}, err
		}
		data, err = json.Marshal(mergeConfig(fields, knownFields(prev), knownFields(d)))
		if err != nil {
			return Bot{}, err
		}
	} else if !os.IsNotExist(err) {
		return Bot{}, err
	}
	var backup []byte
	if soul != "" {
		backup, err = os.ReadFile(sp)
		if err == nil {
			if err = fsutil.WriteFile(sp+".bak", backup, 0600); err != nil {
				return Bot{}, err
			}
		} else if !os.IsNotExist(err) {
			return Bot{}, err
		}
		if err = fsutil.WriteFile(sp, []byte(soul), 0600); err != nil {
			return Bot{}, err
		}
	}
	if err = fsutil.WriteJSON(config, json.RawMessage(data), 0600); err != nil {
		if backup != nil {
			err = errors.Join(err, fsutil.WriteFile(sp, backup, 0600))
		}
		return Bot{}, err
	}
	return s.Get(d.ID)
}
