package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type SpaceStatus struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Color int    `json:"color"`
}

type SpaceRules struct {
	Merged        bool `json:"merged"`
	UnchangedDays int  `json:"unchangedDays"`
	InactiveDays  int  `json:"inactiveDays"`
}

func (r SpaceRules) Enabled() bool { return r.Merged || r.InactiveDays > 0 || r.UnchangedDays > 0 }

type SpaceOptions struct {
	SpaceRules
	Columns []SpaceStatus `json:"columns"`
}

func DefaultSpaceOptions() SpaceOptions {
	return SpaceOptions{Columns: []SpaceStatus{{"todo", "待办", 0}, {"in-progress", "进行中", 1}, {"in-review", "待审核", 2}, {"completed", "已完成", 3}}}
}

func (o SpaceOptions) validate() error {
	if o.InactiveDays < 0 || o.InactiveDays > 3650 || o.UnchangedDays < 0 || o.UnchangedDays > 3650 {
		return errors.New("清理天数应为 1 到 3650")
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, c := range o.Columns {
		if c.ID == "" || ids[c.ID] || names[c.Label] || strings.TrimSpace(c.Label) == "" || utf8.RuneCountInString(c.Label) > 32 || c.Color < 0 || c.Color >= 8 {
			return errors.New("状态名不能重复或留空，最多 32 个字，颜色需从列表中选择")
		}
		ids[c.ID], names[c.Label] = true, true
	}
	if !ids["in-progress"] {
		return errors.New("需要保留默认状态")
	}
	return nil
}

func (a *App) spaceOptionsPath() string { return filepath.Join(a.Layout.Root, "workspace-space.json") }

func (a *App) SpaceOptions() (SpaceOptions, error) {
	o := DefaultSpaceOptions()
	if err := fsutil.ReadJSON(a.spaceOptionsPath(), &o); err != nil {
		return DefaultSpaceOptions(), err
	}
	if err := o.validate(); err != nil {
		return DefaultSpaceOptions(), err
	}
	return o, nil
}

// Keep unknown fields, including those on an individual column after a
// reorder. Never replace an unreadable preferences file.
func (a *App) SaveSpaceOptions(o SpaceOptions) error {
	if err := o.validate(); err != nil {
		return err
	}
	path := a.spaceOptionsPath()
	data, err := os.ReadFile(path)
	fields := map[string]json.RawMessage{}
	var previous []map[string]json.RawMessage
	if err == nil {
		if err = json.Unmarshal(data, &fields); err != nil || fields == nil {
			return errors.New("无法读取工作区管理设置")
		}
		if raw := fields["columns"]; raw != nil {
			if err = json.Unmarshal(raw, &previous); err != nil {
				return err
			}
		}
		if err = fsutil.WriteFile(path+".bak", data, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	old := map[string]map[string]json.RawMessage{}
	for _, col := range previous {
		var id string
		if json.Unmarshal(col["id"], &id) == nil {
			old[id] = col
		}
	}
	var cols []map[string]json.RawMessage
	for _, c := range o.Columns {
		col := old[c.ID]
		if col == nil {
			col = map[string]json.RawMessage{}
		}
		col["id"], _ = json.Marshal(c.ID)
		col["label"], _ = json.Marshal(c.Label)
		col["color"], _ = json.Marshal(c.Color)
		cols = append(cols, col)
	}
	fields["columns"], _ = json.Marshal(cols)
	fields["merged"], _ = json.Marshal(o.Merged)
	fields["unchangedDays"], _ = json.Marshal(o.UnchangedDays)
	fields["inactiveDays"], _ = json.Marshal(o.InactiveDays)
	return fsutil.WriteJSON(path, fields, 0600)
}
