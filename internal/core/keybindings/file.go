// Package keybindings stores per-command overrides. An absent command inherits
// its default, while an empty array explicitly turns the shortcut off.
//
// Commands at the top of the file apply on every system. "platforms" holds
// the ones of a single system, by GOOS, which win there; the settings page
// only writes the section of the system it runs on:
//
//	{"tasks": ["Mod+R"], "platforms": {"darwin": {"tasks": ["DoubleTap+Shift"]}}}
package keybindings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const platformsKey = "platforms"

type section = map[string]json.RawMessage

type File struct {
	path      string
	original  []byte
	values    section
	platforms map[string]section
}

// system is the section the running system reads and writes.
var system = runtime.GOOS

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
	f := &File{path: filepath.Join(root, "keybindings.json"), values: section{}, platforms: map[string]section{}}
	data, err := read(f.path)
	if err != nil {
		return nil, err
	}
	if data != nil {
		if err = json.Unmarshal(data, &f.values); err != nil || f.values == nil {
			return nil, errors.New("keybindings.json 需要是 JSON 对象，请检查文件格式")
		}
		if raw, ok := f.values[platformsKey]; ok && (json.Unmarshal(raw, &f.platforms) != nil || f.platforms == nil) {
			return nil, errors.New("keybindings.json 的 platforms 需要按系统分组，每组是命令和按键")
		}
	}
	f.original = data
	return f, nil
}

// Get is what command id has on this system: its own section's entry, else
// the one for every system.
func (f *File) Get(id string) ([]string, error) {
	raw, ok := f.platforms[system][id]
	if !ok {
		raw, ok = f.values[id]
	}
	if !ok {
		return nil, nil
	}
	var keys []string
	if json.Unmarshal(raw, &keys) != nil || keys == nil {
		return nil, fmt.Errorf("快捷键 %s 应为按键列表", id)
	}
	return keys, nil
}

// Shared reports whether id has an entry for every system, which a Set to nil
// leaves in force.
func (f *File) Shared(id string) bool {
	_, ok := f.values[id]
	return ok
}

// Set changes id on this system alone. It backs up the exact previous revision before replacing it. A stale window
// must reload first, including after an external edit or a deleted file.
func (f *File) Set(id string, keys []string) error {
	current, err := read(f.path)
	if err != nil {
		return err
	}
	if (current == nil) != (f.original == nil) || !bytes.Equal(current, f.original) {
		return errors.New("快捷键文件已更改，请重新加载后再试")
	}
	values, platforms := maps.Clone(f.values), maps.Clone(f.platforms)
	own := maps.Clone(platforms[system])
	if own == nil {
		own = section{}
	}
	if keys == nil {
		delete(own, id)
	} else if own[id], err = json.Marshal(keys); err != nil {
		return err
	}
	platforms[system] = own
	if len(own) == 0 {
		delete(platforms, system)
	}
	delete(values, platformsKey)
	if len(platforms) > 0 {
		if values[platformsKey], err = json.Marshal(platforms); err != nil {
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
	f.values, f.platforms, f.original = values, platforms, data
	return nil
}
