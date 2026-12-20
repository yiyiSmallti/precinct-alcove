package bots

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// SetSchedules patches only the trigger array. In particular a newer client's
// brain settings and unrecognised trigger fields survive a schedule edit.
func (s *Store) SetSchedules(id string, before, after []Trigger) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.Get(id)
	if err != nil {
		return err
	}
	b.Triggers = after
	if err = Validate(b.Def); err != nil {
		return err
	}
	return WriteSchedules(filepath.Join(b.Dir, "bot.json"), "triggers", before, after)
}

// WriteSchedules also handles Index's map (key = bot id).
func WriteSchedules(path, key string, before, after []Trigger) error {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	root := map[string]json.RawMessage{}
	var rows []map[string]json.RawMessage
	var existing []Trigger
	if err == nil {
		if json.Unmarshal(raw, &root) != nil || root == nil {
			return errors.New("自动化配置损坏，未覆盖原文件")
		}
		if v, ok := root[key]; ok {
			if json.Unmarshal(v, &rows) != nil || json.Unmarshal(v, &existing) != nil {
				return errors.New("无法读取原有触发器")
			}
		}
	}
	if !reflect.DeepEqual(existing, before) {
		return errors.New("触发器已变动，请重新打开")
	}
	out := make([]map[string]json.RawMessage, 0, len(after))
	// The caller only edits, appends or removes one schedule, never reorders.
	j := 0
	for _, tr := range after {
		if len(after) < len(before) && j < len(before) && !reflect.DeepEqual(before[j], tr) {
			j++
		}
		row := map[string]json.RawMessage{}
		if j < len(rows) {
			row = rows[j]
			if reflect.DeepEqual(before[j], tr) {
				out = append(out, row)
				j++
				continue
			}
			for _, k := range []string{"cron", "tz", "card", "id", "prompt", "workspace", "paused", "localRule"} {
				delete(row, k)
			}
		}
		data, _ := json.Marshal(tr)
		if err := json.Unmarshal(data, &row); err != nil {
			return err
		}
		out = append(out, row)
		j++
	}
	if len(out) == 0 {
		delete(root, key)
	} else {
		root[key], _ = json.Marshal(out)
	}
	if raw != nil {
		if err := fsutil.WriteFile(path+".bak", raw, 0600); err != nil {
			return err
		}
	}
	return fsutil.WriteJSON(path, root, 0600)
}
