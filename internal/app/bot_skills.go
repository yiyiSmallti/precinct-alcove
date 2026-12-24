package app

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// SkillBot is a skill bundled with this bot, private to its directory.
const SkillBot = "bot"

const botContextLimit = 64 << 10

func botSkillHeader(name string) string { return "\n\n技能 " + name + "\n" }

// SetSkill updates just this bot's draft, keeping untouched entries in
// their original order and spelling. Turning one off removes all aliases.
func (p *BotSettingsPage) SetSkill(name string, on bool) {
	matches := func(entry string) bool {
		n, ok := bots.SkillName(entry)
		return ok && n == name
	}
	if !on {
		p.Skills = slices.DeleteFunc(p.Skills, matches)
	} else if !slices.ContainsFunc(p.Skills, matches) {
		p.Skills = append(p.Skills, name)
	}
}

// SkippedSkills follows the same selection order and size limit as botContext.
// A large skill does not prevent a later, smaller one from fitting.
func (p *BotSettingsPage) SkippedSkills() []string {
	var skipped []string
	used := int64(len(p.Notes.Context()))
	for _, name := range botSkillNames(p.Editor.Skills) {
		size, ok := p.skillSizes[name]
		if !ok {
			continue
		}
		if size > botContextLimit-used {
			skipped = append(skipped, name)
			continue
		}
		used += size + int64(len(botSkillHeader(name)))
	}
	return skipped
}

// A bot may have been written with either "skills/name" or just "name".
func botSkillNames(entries []string) []string {
	var names []string
	for _, entry := range entries {
		if name, ok := bots.SkillName(entry); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func sharedBotSkills(skills []Skill) map[string]Skill {
	byName := make(map[string]Skill)
	for _, sk := range skills {
		if _, found := byName[sk.Name]; sk.Enabled && !found {
			byName[sk.Name] = sk
		}
	}
	return byName
}

// resolveBotSkill is shared by the editor and the prompt. A broken local
// copy must never silently select a different skill with the same name.
func resolveBotSkill(dir, name string, shared func() map[string]Skill) (Skill, int64) {
	root := filepath.Join(dir, "skills")
	sk := Skill{Name: name, Scope: SkillBot, Dir: filepath.Join(root, name)}
	if fi, err := os.Lstat(root); err == nil && !fi.IsDir() {
		return sk, 0
	}
	if _, err := os.Lstat(sk.Dir); os.IsNotExist(err) {
		var ok bool
		sk, ok = shared()[name]
		if !ok {
			return Skill{Name: name}, 0
		}
	}
	sk.Enabled = false
	for _, path := range []string{filepath.Dir(sk.Dir), sk.Dir} {
		if fi, err := os.Lstat(path); err != nil || !fi.IsDir() {
			return sk, 0
		}
	}
	fi, err := os.Lstat(filepath.Join(sk.Dir, "SKILL.md"))
	if err != nil || !fi.Mode().IsRegular() {
		return sk, 0
	}
	sk.Enabled = true
	return sk, fi.Size()
}

// Keep the bot's selections first, including stale references the owner
// may want to remove. Only offer skills usable in this bot's own context.
func (a *App) loadBotSkills(p *BotSettingsPage) error {
	b := p.Bot
	shared, err := a.Skills("")
	if err != nil {
		return err
	}
	names := botSkillNames(b.Skills)
	selected := len(names)
	seen := make(map[string]bool)
	for _, name := range names {
		seen[name] = true
	}
	root := filepath.Join(b.Dir, "skills")
	if fi, err := os.Lstat(root); err == nil && fi.IsDir() {
		files, err := os.ReadDir(root)
		if err != nil {
			return err
		}
		for _, f := range files {
			if f.IsDir() && f.Name() != disabledDir && !seen[f.Name()] {
				seen[f.Name()] = true
				names = append(names, f.Name())
			}
		}
	}
	for _, sk := range shared {
		if sk.Enabled && !seen[sk.Name] {
			seen[sk.Name] = true
			names = append(names, sk.Name)
		}
	}
	byName := sharedBotSkills(shared)
	p.skillSizes = make(map[string]int64)
	for i, name := range names {
		if valid, ok := bots.SkillName(name); !ok || valid != name {
			continue
		}
		sk, size := resolveBotSkill(b.Dir, name, func() map[string]Skill { return byName })
		if !sk.Enabled && i >= selected {
			continue
		}
		if sk.Scope == SkillBot && sk.Enabled {
			a.readSkillMeta(&sk)
		}
		if sk.Enabled {
			p.skillSizes[name] = size
		}
		p.SkillOptions = append(p.SkillOptions, sk)
	}
	return nil
}
