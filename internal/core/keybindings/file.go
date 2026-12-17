// Package keybindings stores per-command overrides. An absent command inherits
// its default, while an empty array explicitly turns the shortcut off.
package keybindings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

type File struct {
	path     string
	original []byte
	values   map[string]json.RawMessage
}

func read(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// Ensure creates an empty file when there is none, so it can be opened in an
// editor, and returns its path. An existing file is never touched.
func Ensure(root string) (string, error) {
	if root == "" {
		return "", errors.New("找不到数据目录")
	}
	path := filepath.Join(root, "keybindings.json")
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return path, err
	}
	return path, fsutil.WriteFile(path, []byte("{}\n"), 0600)
}

func Load(root string) (*File, error) {
	if root == "" {
		return nil, errors.New("找不到数据目录")
	}
	f := &File{path: filepath.Join(root, "keybindings.json"), values: make(map[string]json.RawMessage)}
	data, err := read(f.path)
	if err != nil {
		return nil, err
	}
	if data != nil {
		if err = json.Unmarshal(data, &f.values); err != nil || f.values == nil {
			return nil, errors.New("keybindings.json 需要是 JSON 对象，请检查文件格式")
		}
	}
	f.original = data
	return f, nil
}

func (f *File) Get(id string) ([]string, error) {
	raw, ok := f.values[id]
	if !ok {
		return nil, nil
	}
	var keys []string
	if json.Unmarshal(raw, &keys) != nil || keys == nil {
		return nil, fmt.Errorf("快捷键 %s 应为按键列表", id)
	}
	return keys, nil
}

// Set backs up the exact previous revision before replacing it. A stale window
// must reload first, including after an external edit or a deleted file.
func (f *File) Set(id string, keys []string) error {
	current, err := read(f.path)
	if err != nil {
		return err
	}
	if (current == nil) != (f.original == nil) || !bytes.Equal(current, f.original) {
		return errors.New("快捷键文件已更改，请重新加载后再试")
	}
	values := maps.Clone(f.values)
	if keys == nil {
		delete(values, id)
	} else {
		values[id], err = json.Marshal(keys)
		if err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if current != nil {
		if err := fsutil.WriteFile(f.path+".bak", current, 0600); err != nil {
			return fmt.Errorf("备份快捷键失败：%w", err)
		}
	}
	if err := fsutil.WriteFile(f.path, data, 0600); err != nil {
		return err
	}
	f.values, f.original = values, data
	return nil
}
