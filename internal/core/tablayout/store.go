package tablayout

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

func Path(root, workspace string) string {
	return filepath.Join(root, "tab-layouts", fmt.Sprintf("%x.json", sha256.Sum256([]byte(workspace))))
}

func validTab(t Tab) bool {
	if strings.ContainsRune(t.TaskID+t.Resource, 0) {
		return false
	}
	switch t.Kind {
	case Task, Changes, Tree:
		return t.Resource == ""
	case Terminal:
		return t.TaskID != "" && t.Resource == ""
	case Browser:
		return t.TaskID == "" && (t.Resource == "web" || strings.HasPrefix(t.Resource, "web:"))
	case File:
		return filepath.IsLocal(t.Resource) && filepath.Clean(t.Resource) == t.Resource && t.Resource != "."
	}
	return false
}

func (l *Layout) valid() bool {
	groups := map[int]bool{}
	keys := map[string]bool{}
	var check func(*Node, int) bool
	check = func(n *Node, depth int) bool {
		if n == nil || depth > 128 {
			return false
		}
		if n.First != nil {
			return len(n.Tabs) == 0 && n.Ratio >= .15 && n.Ratio <= .85 && check(n.First, depth+1) && check(n.Second, depth+1)
		}
		if strings.ContainsRune(n.Owner, 0) || n.Second != nil || n.ID <= 0 || groups[n.ID] || n.ID >= l.Next {
			return false
		}
		groups[n.ID] = true
		for _, t := range n.Tabs {
			if !validTab(t) || keys[t.Key()] {
				return false
			}
			keys[t.Key()] = true
		}
		return len(n.Tabs) == 0 && n.Active == "" || n.Selected() != nil
	}
	if !check(l.Root, 0) || !groups[l.Focus] || len(l.Closed) > 30 {
		return false
	}
	for _, t := range l.Closed {
		if !validTab(t.Tab) {
			return false
		}
	}
	for _, k := range l.Recent {
		if !keys[k] {
			return false
		}
		delete(keys, k)
	}
	return len(keys) == 0
}

func Load(path string) (*Layout, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decode(b)
}

func decode(b []byte) (*Layout, error) {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return nil, nil
	}
	var l Layout
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if !json.Valid(b) || d.Decode(&l) != nil || !l.valid() {
		return nil, errors.New("无法识别分屏布局，已保留原文件")
	}
	return &l, nil
}

// Save writes only this workspace's dedicated state, never global preferences.
// Keep the previous snapshot and refuse to overwrite a newer schema.
func Save(path string, l *Layout) error {
	if l != nil && !l.valid() {
		return errors.New("分屏布局无效")
	}
	if b, err := os.ReadFile(path); err == nil {
		if _, err := decode(b); err != nil {
			return err
		}
		if err := fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return fsutil.WriteJSON(path, l, 0600)
}
