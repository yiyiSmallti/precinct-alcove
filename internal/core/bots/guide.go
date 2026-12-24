package bots

// What 造 bot is told about bot.json: the fields (from Def itself, so a
// field added there shows up here), what an existing bot leaves unset, and
// the folders of the owner's skills a draft's skills should match.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
)

// Field is one bot.json field as 造 bot is told about it.
type Field struct {
	Key  string `json:"key"`
	Type string `json:"type"`
	What string `json:"what,omitempty"`
	// Host marks a field the host fills in: what 造 bot writes is replaced.
	Host bool `json:"host,omitempty"`
}

// fieldWhat explains the fields of Def by their JSON path.
var fieldWhat = map[string]string{
	"id":                               "bot 的 id：小写字母、数字和 -，最多 40 个",
	"version":                          "版本",
	"name":                             "名字，联系人列表里显示",
	"avatar":                           "头像",
	"signature":                        "一句话介绍，联系人列表里名字下面那行（不是 description）",
	"source":                           "来源：first-party、self、imported、org",
	"home":                             "住处设备",
	"brain":                            "大脑用哪个运行时、凭据、模型；不写就是 Index 运行时加默认凭据和模型",
	"brain.runtime":                    "运行时，缺省 index",
	"brain.credential":                 "凭据 id，缺省 default",
	"brain.model":                      "模型，缺省 default",
	"skills":                           "常驻设定里的技能：skills/ 下带 SKILL.md 的文件夹，写 skills/<名字> 或 <名字>；没列的技能按需加载",
	"mcpOff":                           "这个 bot 用不到的 MCP 服务器名（在 bot 管理页关掉的）",
	"tools":                            "工具白名单：内置工具名（op=tools 的 builtin），或已装插件的 <插件前缀>_*；末尾 * 匹配一组。对话里 skill、web_search、web_fetch 和只读的 read、glob、grep、subagent 总是有的，不用列、也关不掉；能不能写文件、跑命令看 hands",
	"requires":                         "依赖",
	"requires.plugins":                 "用到工具的插件名，要已经装了",
	"triggers":                         "怎么接活，每项一种",
	"triggers[].kind":                  "chat（对话）、card（看板卡片）、schedule（定时）、file（文件）",
	"triggers[].cron":                  "schedule：cron 表达式",
	"triggers[].tz":                    "schedule：时区",
	"triggers[].card":                  "schedule：每次建的卡片标题（schedule 必填）",
	"triggers[].extensions":            "file：认哪些扩展名（file 必填）",
	"triggers[].id":                    "schedule：这条定时自己的名字",
	"triggers[].prompt":                "schedule：每次要做什么（卡片正文）",
	"triggers[].workspace":             "schedule：在哪个工作区做，空着让 bot 自己挑",
	"triggers[].paused":                "schedule：先不开",
	"hands":                            "手：能不能动手、在哪动手",
	"hands.sandbox":                    "跑命令、读写文件要不要开沙盒（脚本只在沙盒里跑）",
	"hands.executors":                  "能起的执行者，如 [\"claude-code\", \"codex\"]；改代码、跑构建靠它们",
	"hands.devices":                    "能去哪些设备：any、home 或设备 id 列表",
	"hands.workspaces":                 "能不能碰工作区：none（不碰）、ask（每张卡片选一个）、bound（加好友时选定）、isolated（本机自建 Bot 每个新任务自动创建空工作区，用 Index 强制隔离，失败即停止）",
	"hands.concurrency":                "同时做几张卡片，缺省 1",
	"permissions":                      "权限上限，宿主强制",
	"permissions.network":              "沙盒里能访问的域名；* 是放开全部（要单独勾选）",
	"permissions.secrets":              "能用的密钥名（从钥匙串取，只作环境变量）",
	"permissions.send":                 "外发目标 → confirm（每次确认）或 auto（不问就发，要单独勾选）",
	"permissions.assign":               "不用写：bot 之间不互相派卡，写了也不生效",
	"permissions.budget":               "卡片预算",
	"permissions.budget.cardsPerDay":   "每天最多几张卡",
	"permissions.budget.tokensPerCard": "每张卡最多多少 token",
	"permissions.budget.wallTime":      "每张卡最长多久，如 30m",
}

// hostFields are filled in by the host whatever 造 bot writes.
var hostFields = []string{"id", "version", "source", "home", "triggers[].localRule"}

// FieldGuide lists every bot.json field, walked from Def.
func FieldGuide() []Field {
	var out []Field
	walkFields(reflect.TypeFor[Def](), "", func(key string, t reflect.Type) {
		out = append(out, Field{Key: key, Type: typeName(t), What: fieldWhat[key], Host: slices.Contains(hostFields, key)})
	})
	return out
}

func walkFields(t reflect.Type, prefix string, visit func(string, reflect.Type)) {
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" || !f.IsExported() {
			continue
		}
		key := prefix + name
		visit(key, f.Type)
		switch inner := f.Type; {
		case inner.Kind() == reflect.Struct:
			walkFields(inner, key+".", visit)
		case inner.Kind() == reflect.Slice && inner.Elem().Kind() == reflect.Struct:
			walkFields(inner.Elem(), key+"[].", visit)
		}
	}
}

func typeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "bool"
	case reflect.Int:
		return "int"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Struct {
			return "object[]"
		}
		return typeName(t.Elem()) + "[]"
	case reflect.Map:
		return "object"
	case reflect.Struct:
		return "object"
	case reflect.Interface:
		return "any"
	}
	return t.Kind().String()
}

// UnknownFields are the keys of raw (a bot.json object) that are not
// bot.json fields, with what was likely meant where it is known.
func UnknownFields(raw json.RawMessage) []string {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return nil
	}
	known := map[string]bool{}
	for _, f := range FieldGuide() {
		if !strings.Contains(f.Key, ".") {
			known[f.Key] = true
		}
	}
	meant := map[string]string{"description": "signature", "intro": "signature", "model": "brain.model", "runtime": "brain.runtime", "executors": "hands.executors", "sandbox": "hands.sandbox", "workspaces": "hands.workspaces", "plugins": "requires.plugins", "network": "permissions.network"}
	var out []string
	for k := range top {
		if known[k] {
			continue
		}
		if m := meant[k]; m != "" {
			out = append(out, fmt.Sprintf("%s（要写的是 %s 吧）", k, m))
		} else {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Gaps are what a bot's bot.json leaves unset, for 造 bot to go through
// with the owner.
func Gaps(d Def) []string {
	var out []string
	if strings.TrimSpace(d.Signature) == "" {
		out = append(out, "signature 没写：联系人列表里名字下面没有一句话介绍")
	}
	if d.Brain == (Brain{}) {
		out = append(out, "brain 没写：用 Index 运行时和默认凭据、默认模型（要固定别的模型才写）")
	}
	if len(d.Triggers) == 0 {
		out = append(out, "triggers 是空的：没写这个 bot 怎么接活（chat 对话、card 看板卡片、schedule 定时、file 文件）")
	}
	if len(d.Tools) == 0 {
		out = append(out, "tools 是空的：白名单里没有内置工具（记忆、待办、定时、看板建卡、沙盒）也没有插件工具")
	}
	if !d.Hands.Sandbox && len(d.Hands.Executors) == 0 {
		out = append(out, "hands 没开沙盒、也没有执行者：这个 bot 不能跑命令、改文件，也起不了 Claude Code、Codex")
	}
	if len(d.Hands.Executors) > 0 && (d.Hands.Workspaces == "" || d.Hands.Workspaces == "none") {
		out = append(out, "hands.workspaces 是 none：执行者碰不了工作区（要改代码写 ask 或 bound）")
	}
	if len(d.Requires.Plugins) == 0 && slices.ContainsFunc(d.Tools, func(t string) bool { return !builtinMatch(t) }) {
		out = append(out, "tools 里有插件工具，requires.plugins 却是空的")
	}
	return out
}

// specParts are the parts a spec (BOT.md) should have, each found by a
// heading that has one of its words.
var specParts = []struct {
	words []string
	gap   string
}{
	{[]string{"目标", "目的"}, "目标：这件事做成了得到什么结果（不是某个步骤）"},
	{[]string{"做完", "完成", "验收"}, "怎么算做完：做到哪一步才算真的做完、怎么检查"},
	{[]string{"拿不准", "冲突", "例外", "停下来问"}, "拿不准时：两处信息对不上信哪个、什么情况停下来问"},
}

// SpecGaps are the parts the spec has no heading for. A bot that starts on
// its own (schedule, file) should also say what a second trigger on the
// same thing does.
func SpecGaps(spec string, d Def) []string {
	var heads []string
	for l := range strings.Lines(spec) {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "#") {
			heads = append(heads, t)
		}
	}
	has := func(words ...string) bool {
		return slices.ContainsFunc(heads, func(h string) bool {
			return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(h, w) })
		})
	}
	var out []string
	for _, p := range specParts {
		if !has(p.words...) {
			out = append(out, p.gap)
		}
	}
	if slices.ContainsFunc(d.Triggers, func(t Trigger) bool { return t.Kind == "schedule" || t.Kind == "file" }) && !has("重复") {
		out = append(out, "重复触发：同一件事又触发一次时怎么办（做过的不再做、没做完的接着做）")
	}
	return out
}

// SkillName is the skill folder a skills entry names: "skills/<name>" (as
// ADR 0012 writes it) or "<name>". ok is false for anything else.
func SkillName(entry string) (string, bool) {
	name := strings.TrimPrefix(entry, "skills/")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || !filepath.IsLocal(name) {
		return "", false
	}
	return name, true
}

// SettingsText is a definition's settings, one line each, the way the
// add-contact page shows them.
func SettingsText(d Def) string {
	var b strings.Builder
	for _, it := range items(d) {
		if it.Tick != "" {
			continue
		}
		fmt.Fprintf(&b, "- %s：%s\n", it.Label, it.Value)
	}
	return strings.TrimRight(b.String(), "\n")
}

// SkillGap is a skill of the draft that lacks files its source has.
type SkillGap struct {
	Skill   string
	Source  string
	Missing []string
	Total   int
}

// MissingFromSource lists the regular files under src that dst lacks
// (paths relative to src, slash-separated), skipping .git and .DS_Store,
// and how many files src has.
func MissingFromSource(src, dst string) (missing []string, total int) {
	_ = filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() && e.Name() == ".git" {
			return filepath.SkipDir
		}
		if !e.Type().IsRegular() || e.Name() == ".DS_Store" {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		total++
		if fi, err := os.Stat(filepath.Join(dst, rel)); err != nil || !fi.Mode().IsRegular() {
			missing = append(missing, filepath.ToSlash(rel))
		}
		return nil
	})
	return missing, total
}

// SkillDrift is how the owner's skill folder src has moved on from the
// bot's copy dst: files src has that dst lacks, and files both have that
// differ.
func SkillDrift(src, dst string) (added, changed []string) {
	_ = filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() && e.Name() == ".git" {
			return filepath.SkipDir
		}
		if !e.Type().IsRegular() || e.Name() == ".DS_Store" {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		theirs, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil {
			added = append(added, filepath.ToSlash(rel))
			return nil
		}
		if ours, err := os.ReadFile(p); err == nil && !bytes.Equal(ours, theirs) {
			changed = append(changed, filepath.ToSlash(rel))
		}
		return nil
	})
	return added, changed
}

// DriftGaps are a line for each skill in skillsDir whose source (by name)
// the owner has changed since it was copied.
func DriftGaps(sources map[string]string, skillsDir string) []string {
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []string
	for _, name := range names {
		src := sources[name]
		if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
			out = append(out, fmt.Sprintf("技能 %s 的来源 %s 已经不在了，bot 里的这份留着", name, src))
			continue
		}
		added, changed := SkillDrift(src, filepath.Join(skillsDir, name))
		if len(added)+len(changed) == 0 {
			continue
		}
		var parts []string
		if len(added) > 0 {
			parts = append(parts, "多了 "+listSome(added))
		}
		if len(changed) > 0 {
			parts = append(parts, "改了 "+listSome(changed))
		}
		out = append(out, fmt.Sprintf("技能 %s 在本机（%s）上变了：%s。要跟上就在 generate 时用 skills_from 重新整个复制；本来就是另写的就不用管", name, src, strings.Join(parts, "，")))
	}
	return out
}

func listSome(files []string) string {
	if len(files) > 6 {
		return strings.Join(files[:6], "、") + fmt.Sprintf(" 等 %d 个", len(files))
	}
	return strings.Join(files, "、")
}
