package app

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// BuiltinSkills is the name Alcove's own skills go by where a plugin's
// skills name their plugin: they are listed, turned off and handed to a
// runtime the same way.
const BuiltinSkills = "@precinct/alcove"

//go:embed all:builtinskills
var builtinSkillFiles embed.FS

// builtinSkillRoot is the folder Alcove's own skills are written to, by
// what they say: another version of Alcove has a folder of its own, and a
// runtime started on this one keeps reading it.
func (a *App) builtinSkillRoot() (string, error) {
	files := map[string][]byte{}
	sum := ""
	err := fs.WalkDir(builtinSkillFiles, "builtinskills", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := builtinSkillFiles.ReadFile(path)
		if err != nil {
			return err
		}
		rel := path[len("builtinskills/"):]
		files[rel] = body
		sum += rel + "\x00" + string(body) + "\x00"
		return nil
	})
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(filepath.Join(a.Layout.RunDir(), "builtin-skills", fmt.Sprintf("%016x", fnv1a(sum))))
	if err != nil {
		return "", err
	}
	for rel, body := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if have, err := os.ReadFile(path); err == nil && string(have) == string(body) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := fsutil.WriteFile(path, body, 0o644); err != nil {
			return "", err
		}
	}
	return root, nil
}

// builtinSkillDir is what a launch in profile prof gets of Alcove's own
// skills, "" for none. They are about the conversation window: a bot's
// brain ("daily") may answer in a chat app that shows a block as its
// source, and so does a window told to show figures as text.
func (a *App) builtinSkillDir(prof string) (string, error) {
	if prof == "daily" {
		return "", nil
	}
	if s, err := a.Settings(); err != nil || s.Chat.PlainFigures {
		return "", err
	}
	root, err := a.builtinSkillRoot()
	if err != nil {
		return "", err
	}
	return a.pluginSkillDirOn(BuiltinSkills, root)
}
