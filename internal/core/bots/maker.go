package bots

// The draft area of the first-party 造 bot (ADR 0012 design 7 and 9): a bot
// is made as a folder under <data dir>/bots/.drafts/<id>/, versioned with
// git, checked, test-run, and only then copied into <data dir>/bots/<id>/
// once the owner confirms the add-contact page.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Limits of design 7 and 9.
const (
	// MaxScriptLines is the most a script 造 bot writes itself may have;
	// a longer one is a card for the coding bot.
	MaxScriptLines = 200
	// MaxBotSize caps a bot folder.
	MaxBotSize = 20 << 20
	// MaxInterview is the most questions one interview asks.
	MaxInterview = 5
	// MaxTrialRounds is how often generate → trial goes round before the
	// owner decides.
	MaxTrialRounds = 3
	// TrialPrefix names the temporary bot a draft is test-run as: a
	// leading dot no bot id can have, and the registry skips its folder.
	TrialPrefix = ".trial-"
	// MakeTool is the tool that lets a bot make bots: only first-party.
	MakeTool = "bot_make"
)

// Tool is one tool a bot may list in tools.
type Tool struct {
	Name string `json:"name"`
	What string `json:"what"`
}

// CardTool gives another bot a card. Only Loom may (Bot.CanAssign), so no
// bot is offered it.
const CardTool = "card_create"

// BuiltinTools are the tools every bot's brain has (the engine's and the
// Index runtime's); tools entries outside them must name a plugin from
// requires.plugins.
var BuiltinTools = []Tool{
	{"web_search", "联网搜索"},
	{"web_fetch", "读网页"},
	{"browser_*", "操作浏览器（打开、点击、截图）"},
	{"memory_read", "读自己的记忆"},
	{"memory_write", "写自己的记忆"},
	{"memory_forget", "删一条记忆"},
	{"memory_tidy", "整理记忆"},
	{"todo_add", "加待办"},
	{"todo_list", "列待办"},
	{"todo_set", "改待办"},
	{"schedule_create", "定一个提醒或定时"},
	{"schedule_list", "列定时"},
	{"schedule_cancel", "取消定时"},
	{CardTool, "在看板上给别的 bot 建卡（bot 之间不互相派卡，只有 Loom 能给 Mason 建）"},
	{"devices_candidates", "列出这张卡能去的设备（开沙盒前选设备）"},
	{"sandbox_open", "为这张卡开沙盒（先于 sandbox_exec 等）"},
	{"sandbox_close", "关掉这张卡的沙盒"},
	{"sandbox_exec", "在沙盒里跑命令"},
	{"sandbox_read", "读沙盒里的文件"},
	{"sandbox_write", "写沙盒里的文件"},
	{"sandbox_list", "列沙盒里的文件"},
	{MakeTool, "造 bot（只给第一方的 Loom）"},
}

// builtinMatch reports whether a tools entry names builtin tools.
func builtinMatch(entry string) bool {
	for _, t := range BuiltinTools {
		if toolMatches(entry, t.Name) || toolMatches(t.Name, entry) {
			return true
		}
	}
	return false
}

// toolMatches reports whether pattern (a name, or a prefix ending in *)
// covers name.
func toolMatches(pattern, name string) bool {
	if p, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(strings.TrimSuffix(name, "*"), p)
	}
	return pattern == name
}

// Allowed reports whether the tools whitelist covers name.
func Allowed(tools []string, name string) bool {
	for _, t := range tools {
		if toolMatches(t, name) {
			return true
		}
	}
	return false
}

// Example is one trial case (examples/*.md): a trigger, an input and what
// a good answer contains.
type Example struct {
	File    string   `json:"file"`
	Trigger string   `json:"trigger"` // chat, card, schedule or script
	Input   string   `json:"input"`
	Expect  []string `json:"expect"`
	// Script is the script a script case runs in the sandbox.
	Script string `json:"script,omitempty"`
}

// ParseExample reads an example: a front matter of "key: value" lines
// (trigger, input, expect — one line each, expect may repeat, script)
// between --- lines, then free text.
func ParseExample(name string, raw []byte) (Example, error) {
	ex := Example{File: name}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return ex, fmt.Errorf("%s: starts with a --- front matter", name)
	}
	closed := false
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "---" {
			closed = true
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "trigger":
			ex.Trigger = v
		case "input":
			ex.Input = v
		case "expect":
			if v != "" {
				ex.Expect = append(ex.Expect, v)
			}
		case "script":
			ex.Script = v
		}
	}
	switch {
	case !closed:
		return ex, fmt.Errorf("%s: the front matter is not closed with ---", name)
	case ex.Trigger == "":
		ex.Trigger = "chat"
	}
	switch ex.Trigger {
	case "chat", "card", "schedule":
		if ex.Input == "" && ex.Trigger != "schedule" {
			return ex, fmt.Errorf("%s: needs input", name)
		}
	case "script":
		if ex.Script == "" || !strings.HasPrefix(ex.Script, "scripts/") || path.Clean(ex.Script) != ex.Script || strings.Contains(ex.Script, "..") || strings.Contains(ex.Script, "\\") {
			return ex, fmt.Errorf("%s: a script case names a file under scripts/", name)
		}
	default:
		return ex, fmt.Errorf("%s: unknown trigger %q", name, ex.Trigger)
	}
	if len(ex.Expect) == 0 {
		return ex, fmt.Errorf("%s: needs at least one expect line, something a good answer contains", name)
	}
	return ex, nil
}

// Draft stages.
const (
	StageOpened    = "opened"    // an installed bot copied in for 维护; spec next
	StageSpec      = "spec"      // BOT.md written, waiting for 按这个做
	StageConfirmed = "confirmed" // the owner said 按这个做
	StageCoding    = "coding"    // a script waits for the coding bot
	StageTrial     = "trial"     // test-running
	StageFailed    = "failed"    // a trial round failed; 造 bot regenerates
	StageProposed  = "proposed"  // the add-contact page waits for the owner
	StageAdded     = "added"
	StageDeclined  = "declined"
)

// ConfirmWords is the owner's answer that confirms a spec.
const ConfirmWords = "按这个做"

// DraftState is a draft's progress (state.json, kept out of git).
type DraftState struct {
	ID    string `json:"id"`
	Maker string `json:"maker"`
	Stage string `json:"stage"`
	// Base is the version of the bot being changed; 0 for a new bot.
	Base     int       `json:"base,omitempty"`
	Revision int       `json:"revision"` // spec revisions
	SpecAt   time.Time `json:"specAt"`
	SpecCard string    `json:"specCard,omitempty"`
	// Rounds counts generate → trial rounds of this spec revision.
	Rounds    int          `json:"rounds,omitempty"`
	Check     *CheckResult `json:"check,omitempty"`
	Trial     *TrialReport `json:"trial,omitempty"`
	Delegated []string     `json:"delegated,omitempty"` // coding bot cards
	// Coded are the scripts handed to the coding bot: what it delivers may
	// be longer than 造 bot's own limit.
	Coded []string `json:"coded,omitempty"`
	// Workspace is the folder of the workspace the coding cards are bound
	// to: a clone of the draft, outside the data directory.
	Workspace string `json:"workspace,omitempty"`
	// Parts is what 造 bot said the bot is made of, for the check that each
	// was delivered.
	Parts []Part `json:"parts,omitempty"`
	// SkillSources are the owner's skill folders the draft's skills come
	// from, by skill name: the ones copied with skills_from, and the
	// owner's skills a written skill shares its name with. The check holds
	// each draft skill to every file its source has (an error when its
	// SKILL.md is the source's word for word, else a warning).
	SkillSources map[string]string `json:"skillSources,omitempty"`
	// Digest and Origin are an imported or distributed package's: its
	// SHA-256 and where it came from (the file name, 组织).
	Digest  string    `json:"digest,omitempty"`
	Origin  string    `json:"origin,omitempty"`
	Updated time.Time `json:"updated"`
}

// Part is a line of a draft's part table: where one part comes from.
type Part struct {
	Part   string `json:"part"`
	Source string `json:"source"` // plugin, builtin, soul, skill, script or coding
	What   string `json:"what"`
}

var (
	partSkill  = regexp.MustCompile(`skills/([A-Za-z0-9._-]+)`)
	partScript = regexp.MustCompile(`scripts/[A-Za-z0-9._/-]+`)
)

// Scripts are the scripts/ paths p names.
func (p Part) Scripts() []string {
	var out []string
	for _, m := range partScript.FindAllString(p.Part+" "+p.What, -1) {
		out = append(out, strings.TrimRight(m, "./-"))
	}
	return out
}

// CheckParts says which of a draft's parts nothing delivers: a skill not
// written, a script not there. coded are the scripts the coding bot was
// given.
func CheckParts(dir string, parts []Part, coded []string) []string {
	var out []string
	there := func(p string) bool {
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p)))
		return err == nil
	}
	for _, p := range parts {
		switch p.Source {
		case "skill":
			names := partSkill.FindAllStringSubmatch(p.Part+" "+p.What, -1)
			if len(names) == 0 {
				out = append(out, fmt.Sprintf("部件「%s」是技能，但没写是哪个：在 what 里写 skills/<名字>", p.Part))
			}
			for _, m := range names {
				if !there("skills/" + m[1] + "/SKILL.md") {
					out = append(out, fmt.Sprintf("部件「%s」要的技能 skills/%s 没有做", p.Part, m[1]))
				}
			}
		case "script", "coding":
			paths := p.Scripts()
			if len(paths) == 0 {
				out = append(out, fmt.Sprintf("部件「%s」是脚本，但没写是哪个：在 what 里写 scripts/ 下的路径", p.Part))
			}
			for _, s := range paths {
				switch {
				case there(s):
				case slices.Contains(coded, s):
					out = append(out, fmt.Sprintf("部件「%s」要的 %s 尚未取回草稿，确认 Mason 已合入绑定工作区后再 op=generate", p.Part, s))
				default:
					out = append(out, fmt.Sprintf("部件「%s」要的 %s 没有做，也没有交给 Mason", p.Part, s))
				}
			}
		}
	}
	return out
}

// skillLink is a link to a file in a skill's text.
var skillLink = regexp.MustCompile(`\]\(([^)\s#]+)[^)]*\)`)

// missingFiles are the files skill's SKILL.md links to that did not come
// with it.
func missingFiles(skill string) []string {
	raw, _ := os.ReadFile(filepath.Join(skill, "SKILL.md"))
	var out []string
	for _, m := range skillLink.FindAllStringSubmatch(string(raw), -1) {
		p := strings.Trim(m[1], "<>")
		if strings.Contains(p, ":") || strings.HasPrefix(p, "/") || slices.Contains(out, p) || !filepath.IsLocal(filepath.FromSlash(p)) {
			continue // a URL, or a file outside the skill
		}
		if _, err := os.Stat(filepath.Join(skill, filepath.FromSlash(p))); err != nil {
			out = append(out, p)
		}
	}
	return out
}

// maxSkillCopy caps what one skill folder copied into a draft holds.
const maxSkillCopy = 5 << 20

// CopySkill copies the skill folder src whole into the draft as
// skills/<name>, in place of what is there.
func (w *Workshop) CopySkill(id, name, src string) error {
	if err := allowedPath("skills/" + name + "/SKILL.md"); err != nil || strings.Contains(name, "/") {
		return fmt.Errorf("技能名 %q 不合规", name)
	}
	if fi, err := os.Stat(filepath.Join(src, "SKILL.md")); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s 不是技能文件夹：里面没有 SKILL.md", src)
	}
	var size int64
	err := filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			size += info.Size()
		}
		if size > maxSkillCopy {
			return fmt.Errorf("%s 超过 %d MB", src, maxSkillCopy>>20)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, part := range []string{"skills", "skills/" + name} {
		if fi, err := os.Lstat(filepath.Join(w.Dir(id), filepath.FromSlash(part))); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%q: a symbolic link in the draft", part)
		}
	}
	dst := filepath.Join(w.Dir(id), "skills", name)
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return copyTree(src, dst)
}

// CheckResult is the folder check (design 9): errors block, warnings are
// shown on the add-contact page.
type CheckResult struct {
	OK       bool     `json:"ok"`
	Errors   []string `json:"errors,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// TrialCase is one example's result.
type TrialCase struct {
	File    string   `json:"file"`
	Trigger string   `json:"trigger"`
	Input   string   `json:"input"`
	Pass    bool     `json:"pass"`
	Missing []string `json:"missing,omitempty"`
	// Why is why it did not pass when that is not a missing word: no answer
	// in time, or what the model that judged the answer found.
	Why string `json:"why,omitempty"`
	// Judged says that a model read the answer; without it only the words
	// were looked for.
	Judged     bool     `json:"judged,omitempty"`
	Evidence   string   `json:"evidence"`
	SkillsRead []string `json:"skillsRead,omitempty"`
}

// TrialReport is one trial round.
type TrialReport struct {
	Round      int         `json:"round"`
	Device     string      `json:"device"`
	DeviceWhy  string      `json:"deviceWhy"`
	Started    time.Time   `json:"started"`
	Ended      time.Time   `json:"ended"`
	Cases      []TrialCase `json:"cases"`
	Passed     int         `json:"passed"`
	StubbedOut []string    `json:"stubbedOut,omitempty"`
}

// Workshop is the draft area on this device.
type Workshop struct {
	Store *Store
	// Area is the folder under the store the drafts are in: ".drafts" (the
	// default) for 造 bot's, ".imports" for packages waiting on the
	// add-contact page.
	Area string
}

// DraftsDir is <data dir>/bots/.drafts (or the workshop's area).
func (w *Workshop) DraftsDir() string {
	if w.Area != "" {
		return filepath.Join(w.Store.Dir, w.Area)
	}
	return filepath.Join(w.Store.Dir, ".drafts")
}

// Dir is a draft's folder.
func (w *Workshop) Dir(id string) string { return filepath.Join(w.DraftsDir(), id) }

// ValidID checks a draft's id the way bot ids are checked.
func ValidID(id string) error {
	if !idRe.MatchString(id) || id == IndexID {
		return fmt.Errorf("bot id %q: lower case letters, digits and -, at most 40, not %q", id, IndexID)
	}
	return nil
}

// State reads a draft's state.
func (w *Workshop) State(id string) (DraftState, error) {
	var st DraftState
	if err := ValidID(id); err != nil {
		return st, err
	}
	err := fsutil.ReadJSON(filepath.Join(w.Dir(id), "state.json"), &st)
	if errors.Is(err, fs.ErrNotExist) {
		return st, ErrNotFound
	}
	return st, err
}

// SaveState writes a draft's state.
func (w *Workshop) SaveState(st DraftState) error {
	return fsutil.WriteJSON(filepath.Join(w.Dir(st.ID), "state.json"), st, 0o600)
}

// Drafts lists the drafts here.
func (w *Workshop) Drafts() ([]DraftState, error) {
	entries, err := os.ReadDir(w.DraftsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []DraftState
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if st, err := w.State(e.Name()); err == nil {
			out = append(out, st)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// draftFiles are the paths a draft may hold besides state and reports.
func allowedPath(p string) error {
	clean := path.Clean(p)
	if clean != p || strings.HasPrefix(p, "/") || strings.Contains(p, "..") || strings.Contains(p, "\\") {
		return fmt.Errorf("%q: a relative path without . or ..", p)
	}
	switch {
	case strings.HasPrefix(p, "skills/") && strings.Count(p, "/") >= 2,
		strings.HasPrefix(p, "scripts/") && len(p) > len("scripts/"),
		strings.HasPrefix(p, "examples/") && strings.HasSuffix(p, ".md") && strings.Count(p, "/") == 1:
		return nil
	}
	return fmt.Errorf("%q: generate writes only under skills/<name>/, scripts/ and examples/*.md", p)
}

// WriteFiles writes generated files into the draft.
func (w *Workshop) WriteFiles(id string, files map[string]string) error {
	for p := range files {
		if err := allowedPath(p); err != nil {
			return err
		}
	}
	for p := range files {
		// A component replaced by a symbolic link (a delivery merged into the
		// draft) must not lead the write out of the draft.
		cur := w.Dir(id)
		for _, part := range strings.Split(p, "/") {
			cur = filepath.Join(cur, part)
			if fi, err := os.Lstat(cur); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
				return fmt.Errorf("%q: a symbolic link in the draft", p)
			}
		}
	}
	for p, content := range files {
		full := filepath.Join(w.Dir(id), filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(p, "scripts/") {
			mode = 0o700
		}
		if err := fsutil.WriteFile(full, []byte(content), mode); err != nil {
			return err
		}
	}
	return nil
}

// ScriptTooBig says why a script is not 造 bot's to write: over
// MaxScriptLines, or it installs dependencies. "" when it may.
func ScriptTooBig(p, content string) string {
	lines := strings.Count(content, "\n")
	if !strings.HasSuffix(content, "\n") && content != "" {
		lines++
	}
	if lines > MaxScriptLines {
		return fmt.Sprintf("%s 有 %d 行，超过 %d 行", p, lines, MaxScriptLines)
	}
	base := path.Base(p)
	for _, manifest := range []string{"package.json", "requirements.txt", "pyproject.toml", "go.mod", "Gemfile", "Cargo.toml"} {
		if base == manifest {
			return p + " 要装依赖"
		}
	}
	if depInstall.MatchString(content) {
		return p + " 要装依赖"
	}
	return ""
}

var depInstall = regexp.MustCompile(`(?m)\b(pip3? install|npm (i|install)|yarn add|pnpm add|go get|gem install|cargo add|brew install)\b`)

// WriteSpec writes BOT.md, bot.json, SOUL.md and the interview record.
func (w *Workshop) WriteSpec(d Def, botMD, soul, interview string) error {
	dir := w.Dir(d.ID)
	if err := os.MkdirAll(filepath.Join(dir, "examples"), 0o700); err != nil {
		return err
	}
	if len(soul) > MaxSoul {
		return fmt.Errorf("SOUL.md is at most %d bytes", MaxSoul)
	}
	for name, data := range map[string]string{"BOT.md": botMD, "SOUL.md": soul, "interview.md": interview} {
		if data == "" && name != "interview.md" {
			continue
		}
		if err := fsutil.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			return err
		}
	}
	return fsutil.WriteJSON(filepath.Join(dir, "bot.json"), d, 0o600)
}

// Def reads the draft's bot.json.
func (w *Workshop) Def(id string) (Def, error) {
	var d Def
	err := fsutil.ReadJSON(filepath.Join(w.Dir(id), "bot.json"), &d)
	return d, err
}

// Soul reads the draft's SOUL.md.
func (w *Workshop) Soul(id string) string {
	raw, _ := os.ReadFile(filepath.Join(w.Dir(id), "SOUL.md"))
	return string(raw)
}

// Examples reads the draft's examples.
func (w *Workshop) Examples(id string) ([]Example, []error) {
	entries, _ := os.ReadDir(filepath.Join(w.Dir(id), "examples"))
	var out []Example
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(w.Dir(id), "examples", e.Name()))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		ex, err := ParseExample("examples/"+e.Name(), raw)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, ex)
	}
	return out, errs
}

// kept are what a bot folder carries from a draft (memory/ and home/ stay
// with the installed bot).
var kept = []string{"bot.json", "SOUL.md", "BOT.md", "avatar.png", "skills", "scripts", "examples"}

// Open copies an installed bot into a fresh draft, for 维护.
func (w *Workshop) Open(id, maker string, now time.Time) (DraftState, error) {
	b, err := w.Store.Get(id)
	if err != nil {
		return DraftState{}, err
	}
	dir := w.Dir(id)
	prev, _ := w.State(id) // its revisions go on, so message ids stay new
	// The draft's git history stays: 维护 is the next commits on it.
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.Name() != ".git" && e.Name() != ".gitignore" {
				if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
					return DraftState{}, err
				}
			}
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return DraftState{}, err
	}
	for _, name := range kept {
		if err := copyTree(filepath.Join(b.Dir, name), filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return DraftState{}, err
		}
	}
	st := DraftState{ID: id, Maker: maker, Stage: StageOpened, Base: b.Version, Revision: prev.Revision, Coded: installedCoded(b.Dir), SkillSources: InstalledSkillSources(b.Dir), Updated: now}
	return st, w.SaveState(st)
}

// skillsFromFile, in an installed bot's folder, names the owner's skill
// folder each of its skills came from, so 维护 can tell when the owner has
// changed one since (SkillDrift) and the check holds a regenerated skill
// to it again. A dot file, so exports leave it out.
const skillsFromFile = ".skills-from.json"

// InstalledSkillSources are the skill sources recorded in an installed
// bot's folder dir, for the skills it still has.
func InstalledSkillSources(dir string) map[string]string {
	var src map[string]string
	_ = fsutil.ReadJSON(filepath.Join(dir, skillsFromFile), &src)
	for name := range src {
		if fi, err := os.Stat(filepath.Join(dir, "skills", name)); err != nil || !fi.IsDir() {
			delete(src, name)
		}
	}
	if len(src) == 0 {
		return nil
	}
	return src
}

// codedFile, in an installed bot's folder, lists the scripts the coding bot
// delivered for it: 维护 carries them into the draft so the check still
// lets them past 造 bot's own limit. A dot file, so exports leave it out.
const codedFile = ".coded.json"

// installedCoded are the delivered scripts an installed bot still has.
func installedCoded(dir string) []string {
	var coded []string
	_ = fsutil.ReadJSON(filepath.Join(dir, codedFile), &coded)
	return slices.DeleteFunc(coded, func(p string) bool {
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p)))
		return allowedPath(p) != nil || !strings.HasPrefix(p, "scripts/") || err != nil || !fi.Mode().IsRegular()
	})
}

// Install copies the draft into <bots>/<id>/, keeping memory/ and home/,
// with d as bot.json.
func (w *Workshop) Install(d Def) (Bot, error) {
	src, dst := w.Dir(d.ID), w.Store.dir(d.ID)
	if err := os.MkdirAll(filepath.Join(dst, "memory"), 0o700); err != nil {
		return Bot{}, err
	}
	// Copy everything aside first: a failed copy leaves the bot as it was;
	// then each part is swapped in by rename.
	stage := filepath.Join(dst, ".installing")
	if err := os.RemoveAll(stage); err != nil {
		return Bot{}, err
	}
	defer os.RemoveAll(stage)
	for _, name := range kept {
		if name == "bot.json" {
			continue
		}
		if err := copyTree(filepath.Join(src, name), filepath.Join(stage, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Bot{}, err
		}
	}
	for _, name := range kept {
		if name == "bot.json" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dst, name)); err != nil {
			return Bot{}, err
		}
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(dst, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Bot{}, err
		}
	}
	// The scripts the coding bot delivered stay marked as its (see codedFile).
	st, _ := w.State(d.ID)
	var coded []string
	for _, p := range st.Coded {
		if fi, err := os.Lstat(filepath.Join(dst, filepath.FromSlash(p))); err == nil && fi.Mode().IsRegular() && !slices.Contains(coded, p) {
			coded = append(coded, p)
		}
	}
	if len(coded) > 0 {
		if err := fsutil.WriteJSON(filepath.Join(dst, codedFile), coded, 0o600); err != nil {
			return Bot{}, err
		}
	} else if err := os.Remove(filepath.Join(dst, codedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Bot{}, err
	}
	from := map[string]string{}
	for name, src := range st.SkillSources {
		if fi, err := os.Stat(filepath.Join(dst, "skills", name)); err == nil && fi.IsDir() {
			from[name] = src
		}
	}
	if len(from) > 0 {
		if err := fsutil.WriteJSON(filepath.Join(dst, skillsFromFile), from, 0o600); err != nil {
			return Bot{}, err
		}
	} else if err := os.Remove(filepath.Join(dst, skillsFromFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Bot{}, err
	}
	soul, _ := os.ReadFile(filepath.Join(src, "SOUL.md"))
	return w.Store.Put(d, string(soul))
}

func copyTree(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		raw, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		return fsutil.WriteFile(dst, raw, fi.Mode().Perm())
	}
	return filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if e.Type()&fs.ModeSymlink != 0 {
			return nil // a draft holds plain files only
		}
		if e.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return fsutil.WriteFile(target, raw, info.Mode().Perm())
	})
}

// CopyForTrial copies the draft's folder parts into dir, the temporary
// bot's folder.
func (w *Workshop) CopyForTrial(id, dir string) error {
	if err := os.MkdirAll(filepath.Join(dir, "memory"), 0o700); err != nil {
		return err
	}
	for _, name := range kept {
		if name == "bot.json" {
			continue // not a contact: no bot.json in the trial folder
		}
		if err := copyTree(filepath.Join(w.Dir(id), name), filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Commit records the draft's files in its git repository (草稿区 git 管版本).
// It answers the commit, or "" when git is not there.
func (w *Workshop) Commit(ctx context.Context, id, message string) (string, error) {
	dir := w.Dir(id)
	git, err := exec.LookPath("git")
	if err != nil {
		return "", nil
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, git, append([]string{"-C", dir, "-c", "user.name=造 bot", "-c", "user.email=maker@alcove.local", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); errors.Is(err, fs.ErrNotExist) {
		if _, err := run("init", "-q"); err != nil {
			return "", err
		}
		if err := fsutil.WriteFile(filepath.Join(dir, ".gitignore"), []byte("state.json\n.trial/\n"), 0o600); err != nil {
			return "", err
		}
	}
	if _, err := run("add", "-A"); err != nil {
		return "", err
	}
	if out, _ := run("status", "--porcelain"); out == "" {
		return run("rev-parse", "--short", "HEAD")
	}
	if _, err := run("commit", "-q", "-m", message); err != nil {
		return "", err
	}
	return run("rev-parse", "--short", "HEAD")
}

// Check runs design 9 on a draft. plugins are the installed plugins.
func (w *Workshop) Check(id string, plugins []string, firstParty bool, coded []string) CheckResult {
	var r CheckResult
	bad := func(format string, args ...any) { r.Errors = append(r.Errors, fmt.Sprintf(format, args...)) }
	warn := func(format string, args ...any) { r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...)) }
	dir := w.Dir(id)
	d, err := w.Def(id)
	if err != nil {
		bad("bot.json: %v", err)
		return r
	}
	if d.ID != id {
		bad("bot.json 的 id 是 %q，草稿是 %q", d.ID, id)
	}
	if err := ValidID(d.ID); err != nil {
		bad("%v", err)
	}
	if err := Validate(d); err != nil {
		bad("bot.json: %v", err)
	}
	// Tools: builtin, or a plugin's (named <plugin>_… with the plugin in
	// requires.plugins and installed).
	for _, t := range d.Tools {
		if t == MakeTool && !firstParty {
			bad("工具 %s 只给第一方的 Loom", t)
			continue
		}
		if builtinMatch(t) {
			continue
		}
		owner := ""
		for _, p := range d.Requires.Plugins {
			if strings.HasPrefix(t, pluginPrefix(p)) {
				owner = p
			}
		}
		switch {
		case owner == "":
			bad("工具 %s 既不是内置工具，也不属于 requires.plugins 里的插件", t)
		case !slices.Contains(plugins, owner):
			bad("要插件「%s」：还没装，要去插件页装", owner)
		}
	}
	// Tools the SOUL and skills name must be on the whitelist.
	named := map[string][]string{}
	scan := func(file string, text string) {
		for _, m := range toolNameRe.FindAllString(text, -1) {
			if knownTool(m, d.Requires.Plugins) && !Allowed(d.Tools, m) {
				named[m] = append(named[m], file)
			}
		}
	}
	scan("SOUL.md", w.Soul(id))
	size := int64(0)
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() && (e.Name() == ".git" || e.Name() == ".trial") {
			return filepath.SkipDir
		}
		if info, err := e.Info(); err == nil && !e.IsDir() {
			size += info.Size()
		}
		return nil
	})
	if size > MaxBotSize {
		bad("bot 文件夹 %d 字节，超过 20 MB", size)
	}
	if soul := w.Soul(id); len(soul) > MaxSoul {
		bad("SOUL.md 超过 16 KiB")
	} else if strings.TrimSpace(soul) == "" {
		bad("没有 SOUL.md")
	}
	st, _ := w.State(id) // none yet: nothing to hold it to
	skills, _ := filepath.Glob(filepath.Join(dir, "skills", "*", "SKILL.md"))
	for _, s := range skills {
		raw, _ := os.ReadFile(s)
		rel, _ := filepath.Rel(dir, s)
		scan(filepath.ToSlash(rel), string(raw))
		if lost := missingFiles(filepath.Dir(s)); len(lost) > 0 {
			say := bad
			if st.Digest != "" {
				say = warn // someone else's package: the owner decides
			}
			say("%s 提到的文件没有带上：%s。已有的技能用 skills_from 整个复制", filepath.ToSlash(rel), strings.Join(lost, "、"))
		}
	}
	// A skill that is the owner's comes whole: every file its folder has.
	srcNames := make([]string, 0, len(st.SkillSources))
	for name := range st.SkillSources {
		srcNames = append(srcNames, name)
	}
	sort.Strings(srcNames)
	for _, name := range srcNames {
		dst := filepath.Join(dir, "skills", name)
		if _, err := os.Stat(dst); err != nil {
			continue
		}
		src := st.SkillSources[name]
		if missing, total := MissingFromSource(src, dst); len(missing) > 0 {
			shown := missing
			if len(shown) > 8 {
				shown = append(slices.Clone(shown[:8]), fmt.Sprintf("等 %d 个", len(missing)))
			}
			// Its SKILL.md word for word is the owner's skill missing the
			// rest; a SKILL.md of its own may be another skill of that name.
			a, _ := os.ReadFile(filepath.Join(src, "SKILL.md"))
			b, _ := os.ReadFile(filepath.Join(dst, "SKILL.md"))
			switch {
			case st.Digest == "" && len(a) > 0 && bytes.Equal(a, b):
				bad("skills/%s 少了来源 %s 里的 %d/%d 个文件：%s。用 skills_from 把整个文件夹复制过来", name, src, len(missing), total, strings.Join(shown, "、"))
			default:
				warn("本机的技能 %s 有 %d 个文件，草稿的 skills/%s 少了 %s。要的就是它就用 skills_from 整个复制；是另写的技能就换个名字", src, total, name, strings.Join(shown, "、"))
			}
		}
	}
	for _, e := range CheckParts(dir, st.Parts, coded) {
		bad("%s", e)
	}
	// skills names folders under skills/ (SkillName), each with a SKILL.md.
	for _, sk := range d.Skills {
		name, ok := SkillName(sk)
		if !ok {
			bad("skills 里的 %q 要写 skills/<名字> 或技能文件夹名", sk)
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "skills", name, "SKILL.md")); err != nil {
			bad("skills 列了 %s，bot 文件夹里没有 skills/%s/SKILL.md：没有 SKILL.md 的文件夹不算技能，bot 和替它干活的执行者都拿不到", sk, name)
		}
	}
	names := make([]string, 0, len(named))
	for n := range named {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		bad("%s 用到工具 %s，它不在 tools 白名单里", strings.Join(slices.Compact(named[n]), "、"), n)
	}
	// Scripts: static, only a reminder; the sandbox is the boundary.
	_ = filepath.WalkDir(filepath.Join(dir, "scripts"), func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if why := ScriptTooBig(rel, string(raw)); why != "" && !slices.Contains(coded, rel) {
			bad("%s：要交给 Mason", why)
		}
		for _, m := range urlRe.FindAllStringSubmatch(string(raw), -1) {
			if !hostAllowed(d.Permissions.Network, m[1]) {
				warn("%s 访问 %s，不在 permissions.network 里（沙盒会拦下）", rel, m[1])
			}
		}
		for _, m := range envRe.FindAllStringSubmatch(string(raw), -1) {
			name := firstNonEmpty(m[1:]...)
			if isSecretEnv(name) && !declaredSecret(d.Permissions.Secrets, name) {
				warn("%s 读环境变量 %s，它不是声明过的密钥", rel, name)
			}
		}
		return nil
	})
	examples, errs := w.Examples(id)
	for _, e := range errs {
		bad("试跑用例 %v", e)
	}
	// A live Loom guessed the format four times (expected:, a YAML list,
	// expect lines after the front matter) before one passed.
	if len(errs) > 0 {
		bad("试跑用例的格式：开头 --- 之间一行一个键，trigger: chat（或 card、schedule）、input: 发来的话、expect: 好回答里会有的一句（每句一行 expect:，不用列表），再一行 --- 结束；后面可以写说明")
	}
	if len(examples) == 0 {
		bad("至少要一个试跑用例（examples/*.md）")
	}
	for _, ex := range examples {
		if ex.Script != "" {
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(ex.Script))); err != nil {
				bad("%s 要跑的 %s 不存在", ex.File, ex.Script)
			}
		}
	}
	r.OK = len(r.Errors) == 0
	return r
}

var (
	toolNameRe = regexp.MustCompile(`\b[a-z]+_[a-z_]+\b`)
	urlRe      = regexp.MustCompile(`https?://([a-zA-Z0-9.-]+)`)
	envRe      = regexp.MustCompile(`(?:os\.environ(?:\.get)?\(\s*["']([A-Z0-9_]+)["']|os\.environ\[\s*["']([A-Z0-9_]+)["']|getenv\(\s*["']([A-Z0-9_]+)["']|process\.env\.([A-Z0-9_]+)|\$\{?([A-Z][A-Z0-9_]+))`)
)

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// isSecretEnv tells environment variables that look like credentials from
// the ordinary ones (HOME, PATH).
func isSecretEnv(name string) bool {
	for _, w := range []string{"TOKEN", "SECRET", "KEY", "PASSWORD", "PASS", "AUTH", "CREDENTIAL"} {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

// declaredSecret matches an environment variable to a declared secret
// name (github-token → GITHUB_TOKEN).
func declaredSecret(secrets []string, env string) bool {
	for _, s := range secrets {
		if strings.EqualFold(strings.NewReplacer("-", "_", ".", "_").Replace(s), env) || strings.HasSuffix(env, "_"+strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(s))) {
			return true
		}
	}
	return false
}

func pluginPrefix(p string) string {
	return strings.NewReplacer("-", "_", ".", "_", "@", "", "/", "_").Replace(strings.ToLower(p)) + "_"
}

// knownTool reports whether a word in a SOUL or skill names a tool (a
// builtin one or one of the required plugins').
func knownTool(word string, plugins []string) bool {
	for _, t := range BuiltinTools {
		if toolMatches(t.Name, word) {
			return true
		}
	}
	for _, p := range plugins {
		if strings.HasPrefix(word, pluginPrefix(p)) {
			return true
		}
	}
	return false
}

func hostAllowed(network []string, host string) bool {
	host = strings.ToLower(host)
	for _, n := range network {
		n = strings.ToLower(n)
		switch {
		case n == "*", n == host:
			return true
		case strings.HasPrefix(n, "*.") && strings.HasSuffix(host, n[1:]):
			return true
		}
	}
	return false
}

// PermItem is one line of the add-contact page.
type PermItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
	// Changed and Expanded are for 维护: the page lists only what changed,
	// and what grew is marked red.
	Changed  bool `json:"changed,omitempty"`
	Expanded bool `json:"expanded,omitempty"`
	// Tick names a box the owner ticks one by one (network "*", a send
	// target set to auto); Checked is its default, always false.
	Tick    string `json:"tick,omitempty"`
	Checked bool   `json:"checked"`
}

// Page is the add-contact page (design 8).
type Page struct {
	// Stamp names what this page shows (spec revision, trial round); the
	// owner's confirmation carries it, and a draft that moved on since
	// refuses it.
	Stamp     string       `json:"stamp"`
	Draft     string       `json:"draft"`
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Signature string       `json:"signature,omitempty"`
	Avatar    string       `json:"avatar,omitempty"`
	Source    string       `json:"source"`
	Version   int          `json:"version"`
	Base      int          `json:"base,omitempty"`
	Items     []PermItem   `json:"items"`
	Check     CheckResult  `json:"check"`
	Trial     *TrialReport `json:"trial,omitempty"`
	Spec      string       `json:"spec"`
	// Origin is where an imported or distributed bot came from.
	Origin string `json:"origin,omitempty"`
}

// PageStamp names the draft version a page shows.
func PageStamp(st DraftState) string {
	ended := ""
	if st.Trial != nil {
		ended = st.Trial.Ended.UTC().Format(time.RFC3339Nano)
	}
	return fmt.Sprintf("r%d.%d.%s", st.Revision, st.Rounds, ended)
}

// TickNetworkAll is the box for network "*"; TickSend+target for a send
// target set to auto.
const (
	TickNetworkAll = "network:*"
	TickSend       = "send:"
)

func joinOr(xs []string, none string) string {
	if len(xs) == 0 {
		return none
	}
	return strings.Join(xs, "、")
}

func triggersText(ts []Trigger) string {
	var out []string
	for _, t := range ts {
		switch t.Kind {
		case "chat":
			out = append(out, "对话里叫它")
		case "card":
			out = append(out, "看板派卡")
		case "schedule":
			out = append(out, fmt.Sprintf("定时 %s %s：%s", t.Cron, t.TZ, t.Card))
		case "file":
			out = append(out, "丢来 "+strings.Join(t.Extensions, "、")+" 文件")
		}
	}
	return joinOr(out, "无")
}

func devicesText(v any) string {
	switch x := v.(type) {
	case nil:
		return "允许跑 bot 的全部设备"
	case string:
		if x == "" {
			return "允许跑 bot 的全部设备"
		}
		if x == "any" {
			return "允许跑 bot 的全部设备"
		}
		if x == "home" {
			return "只在设备上"
		}
		return x
	case []any:
		var s []string
		for _, e := range x {
			s = append(s, fmt.Sprint(e))
		}
		return strings.Join(s, "、")
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func sendText(send map[string]string) string {
	if len(send) == 0 {
		return "不外发"
	}
	keys := make([]string, 0, len(send))
	for k := range send {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		mode := "每次确认"
		if send[k] == "auto" {
			mode = "自动（需单独勾选）"
		}
		out = append(out, k+"："+mode)
	}
	return strings.Join(out, "、")
}

func budgetText(b Budget) string {
	var out []string
	if b.CardsPerDay > 0 {
		out = append(out, fmt.Sprintf("每天 %d 张卡", b.CardsPerDay))
	}
	if b.TokensPerCard > 0 {
		out = append(out, fmt.Sprintf("每张 %d token", b.TokensPerCard))
	}
	if b.WallTime != "" {
		out = append(out, "每张最长 "+b.WallTime)
	}
	return joinOr(out, "缺省")
}

// orgIssuesKey is the page line of orgIssues, there only when declared.
const orgIssuesKey = "orgIssues"

// OrgIssuesLabel names orgIssues wherever the owner sees it.
const OrgIssuesLabel = "可接组织代码 Issue"

// OrgIssuesText is orgIssues as the owner reads it: the repository
// patterns, or that it takes none.
func OrgIssuesText(o *OrgIssues) string {
	if o == nil {
		return "不接"
	}
	return joinOr(o.Repos, "不接")
}

// items are a definition's page lines, by key.
func items(d Def) []PermItem {
	ws := d.Hands.Workspaces
	if ws == "" {
		ws = "none"
	}
	network := slices.DeleteFunc(slices.Clone(d.Permissions.Network), func(n string) bool { return n == "*" })
	out := []PermItem{
		{Key: "triggers", Label: "触发", Value: triggersText(d.Triggers)},
		{Key: "tools", Label: "工具", Value: joinOr(d.Tools, "无")},
		{Key: "plugins", Label: "要的插件", Value: joinOr(d.Requires.Plugins, "无")},
		{Key: "devices", Label: "能去哪些设备", Value: devicesText(d.Hands.Devices)},
		{Key: "sandbox", Label: "沙盒", Value: map[bool]string{true: "要沙盒", false: "不开沙盒"}[d.Hands.Sandbox || ws == WorkspaceIsolated]},
		{Key: "executors", Label: "执行者", Value: joinOr(d.Hands.ActiveExecutors(), "无")},
		{Key: "workspaces", Label: "能不能碰工作区", Value: map[string]string{"none": "不碰", "ask": "每张卡片选一个", "bound": "加好友时选定", WorkspaceIsolated: "每个任务自动隔离"}[ws]},
		{Key: "network", Label: "网络", Value: joinOr(network, "不联网")},
		{Key: "secrets", Label: "密钥", Value: joinOr(d.Permissions.Secrets, "无")},
		{Key: "send", Label: "外发目标", Value: sendText(d.Permissions.Send)},
		{Key: "budget", Label: "预算", Value: budgetText(d.Permissions.Budget)},
	}
	if d.OrgIssues != nil {
		out = append(out, PermItem{Key: orgIssuesKey, Label: OrgIssuesLabel, Value: OrgIssuesText(d.OrgIssues)})
	}
	if slices.Contains(d.Permissions.Network, "*") {
		out = append(out, PermItem{Key: "network-all", Label: "网络：放开全部（*）", Value: "任何网站", Tick: TickNetworkAll})
	}
	keys := make([]string, 0, len(d.Permissions.Send))
	for k, v := range d.Permissions.Send {
		if v == "auto" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, PermItem{Key: "send-auto:" + k, Label: "外发「" + k + "」不问就发", Value: "自动", Tick: TickSend + k})
	}
	return out
}

// grew reports whether the new value of key allows more than the old.
func grew(key string, old, cur Def) bool {
	sub := func(a, b []string) bool { // a ⊄ b
		for _, x := range a {
			if !slices.Contains(b, x) {
				return true
			}
		}
		return false
	}
	switch key {
	case "tools":
		return sub(cur.Tools, old.Tools)
	case "plugins":
		return sub(cur.Requires.Plugins, old.Requires.Plugins)
	case "executors":
		return sub(cur.Hands.Executors, old.Hands.Executors)
	case "network":
		return sub(cur.Permissions.Network, old.Permissions.Network)
	case "secrets":
		return sub(cur.Permissions.Secrets, old.Permissions.Secrets)
	case orgIssuesKey:
		var was []string
		if old.OrgIssues != nil {
			was = old.OrgIssues.Repos
		}
		return cur.OrgIssues != nil && sub(cur.OrgIssues.Repos, was)
	case "send":
		for k := range cur.Permissions.Send {
			if _, ok := old.Permissions.Send[k]; !ok {
				return true
			}
		}
		return false
	case "triggers":
		seen := map[string]bool{}
		for _, t := range old.Triggers {
			raw, _ := json.Marshal(t)
			seen[string(raw)] = true
		}
		for _, t := range cur.Triggers {
			if raw, _ := json.Marshal(t); !seen[string(raw)] {
				return true
			}
		}
		return false
	case "devices", "workspaces", "sandbox", "budget":
		return true // any change to where it may act counts
	}
	return strings.HasPrefix(key, "network-all") || strings.HasPrefix(key, "send-auto:")
}

// BuildPage is the add-contact page of a draft; old is the installed bot
// for 维护 (nil for a new one): then only changed lines are listed.
func BuildPage(st DraftState, d Def, old *Def, spec string) Page {
	p := Page{Stamp: PageStamp(st), Draft: st.ID, ID: d.ID, Name: d.Name, Signature: d.Signature, Avatar: d.Avatar, Source: d.Source, Version: max(st.Base, 0) + 1, Base: st.Base, Spec: spec}
	if st.Check != nil {
		p.Check = *st.Check
	}
	p.Trial = st.Trial
	cur := items(d)
	if old == nil {
		p.Items = cur
		return p
	}
	prev := map[string]PermItem{}
	for _, it := range items(*old) {
		prev[it.Key] = it
	}
	for _, it := range cur {
		o, had := prev[it.Key]
		if it.Tick != "" && had {
			// A box the owner ticked for the version installed: shown every
			// time, ticked as it was, since confirming without it takes it away.
			it.Checked = true
			p.Items = append(p.Items, it)
			continue
		}
		if had && o.Value == it.Value {
			continue
		}
		it.Changed = true
		it.Expanded = !had || grew(it.Key, *old, d)
		p.Items = append(p.Items, it)
	}
	if old.OrgIssues != nil && d.OrgIssues == nil {
		// The line is there only when declared: taking it away shows too.
		p.Items = append(p.Items, PermItem{Key: orgIssuesKey, Label: OrgIssuesLabel, Value: OrgIssuesText(nil), Changed: true})
	}
	return p
}

// ApplyTicks narrows a confirmed definition to what the owner ticked:
// network "*" and send auto need their box, unticked by default.
func ApplyTicks(d Def, ticks map[string]bool) Def {
	if slices.Contains(d.Permissions.Network, "*") && !ticks[TickNetworkAll] {
		d.Permissions.Network = slices.DeleteFunc(slices.Clone(d.Permissions.Network), func(n string) bool { return n == "*" })
	}
	if len(d.Permissions.Send) > 0 {
		send := map[string]string{}
		for k, v := range d.Permissions.Send {
			if v == "auto" && !ticks[TickSend+k] {
				v = "confirm"
			}
			send[k] = v
		}
		d.Permissions.Send = send
	}
	return d
}
