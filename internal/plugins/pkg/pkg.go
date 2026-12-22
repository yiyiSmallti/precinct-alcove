// Package pkg reads an Alcove plugin package before anything is installed.
//
// Packages are self-contained npm archives with an alcove declaration. dsh
// metadata is optional; Alcove checks its syntax and patch path (ADR 0009).
package pkg

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// Protocol is the host-extension protocol major version this Alcove speaks.
const Protocol = 1

// Package is the subset of package.json Alcove reads.
type Package struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Engines     struct {
		Dsh string `json:"dsh"`
	} `json:"engines"`
	Dsh struct {
		Bundle *struct {
			Patch string `json:"patch"`
		} `json:"bundle"`
	} `json:"dsh"`
	Dependencies       map[string]string `json:"dependencies"`
	BundleDependencies []string          `json:"bundleDependencies"`
	files              map[string]bool
	Scripts            map[string]string `json:"scripts"`
	Alcove             *Alcove           `json:"alcove"`
}

// Alcove is the host-side declaration (SPEC 3.2).
type Alcove struct {
	Contributes  *Contributions    `json:"contributes,omitempty"`
	Protocol     int               `json:"protocol"`
	Host         string            `json:"host"`
	Requires     []string          `json:"requires"`
	Capabilities []string          `json:"capabilities"`
	Profiles     []string          `json:"profiles"`
	Sidecar      map[string]string `json:"sidecar"`
	UI           []json.RawMessage `json:"ui"`
	// Title and Avatar (a PNG inside the package) name the plugin in the
	// window; a plugin holding inbox with an avatar is listed as an
	// assistant of its own in the sidebar.
	Title  string `json:"title"`
	Avatar string `json:"avatar"`
	// Assistant marks the plugin that is Index's assistant side (Charter
	// ADR 0010): the window names it after the SOUL and shows Index's
	// picture, first among the assistants; Title is then only for the
	// plugin page and the log. One Alcove has at most one: the first
	// installed of those declaring it.
	Assistant bool `json:"assistant"`
	// Previews are the kinds of file the plugin shows in the workspace's
	// pane, by extension (".docx"). Alcove keeps them with the install
	// record: a click on such a file starts the workspace's runtime and
	// waits for the plugin to say where its page is (the bridge's
	// preview.register) instead of opening the default application.
	Previews  []string `json:"previews"`
	SkillDirs []string `json:"skillDirs"`
	// MCP are the package's MCP servers by name (Charter protocols,
	// "插件 MCP 与宿主调用"): runtimes start them for the workspaces the
	// plugin is enabled in.
	MCP map[string]MCPServer `json:"mcp"`
}

// MCPServer is one alcove.mcp entry. Command is "node" (Alcove's Node), a
// package-relative path, or a GOOS-keyed map of package-relative paths.
type MCPServer struct {
	Command json.RawMessage   `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// NodeCommand is the alcove.mcp command (and alcove.sidecar key) meaning
// the Node that Alcove ships.
const NodeCommand = "node"

// PackagePlaceholder in alcove.mcp args and env values is replaced with the
// installed package directory.
const PackagePlaceholder = "${package}"

// mcpNameRe is what an alcove.mcp server name looks like.
var mcpNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// mcpReservedEnv are variables a plugin may not set for its MCP servers:
// the host's own (ALCOVE_*) and ones that would change how Node or dsh run.
func mcpReservedEnv(key string) bool {
	upper := strings.ToUpper(key)
	return strings.HasPrefix(upper, "ALCOVE_") || upper == "PATH" || upper == "NODE_OPTIONS" || upper == "DSH_HOME"
}

// CommandFor resolves the server's command for goos: "node" or a
// package-relative path; ok is false when there is none for goos.
func (m MCPServer) CommandFor(goos string) (string, bool) {
	var one string
	if err := json.Unmarshal(m.Command, &one); err == nil {
		return one, one != ""
	}
	var byOS map[string]string
	if err := json.Unmarshal(m.Command, &byOS); err == nil {
		rel, ok := byOS[goos]
		return rel, ok && rel != ""
	}
	return "", false
}

// SidecarFor is the sidecar for goos: a script run with Alcove's Node
// (node true) when alcove.sidecar has a "node" entry, else the GOOS entry.
func (a *Alcove) SidecarFor(goos string) (rel string, node bool, ok bool) {
	if rel, ok := a.Sidecar[NodeCommand]; ok {
		return rel, true, true
	}
	rel, ok = a.Sidecar[goos]
	return rel, false, ok
}

// previewRe is what an alcove.previews entry looks like: a dot and a lower
// case extension, as filepath.Ext gives it once lowered.
var previewRe = regexp.MustCompile(`^\.[a-z0-9]{1,16}$`)

// ValidPreview reports whether ext can be declared in alcove.previews.
func ValidPreview(ext string) bool { return previewRe.MatchString(ext) }

// Capabilities a package may declare (internal/plugins/caps).
var KnownCapabilities = map[string]bool{
	"settings_page":       true,
	"sidebar_item":        true,
	"web_page":            true,
	"workspace_hook":      true,
	"runtime_launch_hook": true,
	"provider_endpoint":   true,
	"workspace_session":   true,
	"workspace_task":      true,
	"session_export":      true,
	"code_delivery":       true,
	"task_source":         true,
	"background":          true,
	"inbox":               true,
	"deep_link":           true,
	"policy_write":        true,
	"plugin_install":      true,
	"browser":             true,
	"personal_context":    true,
	"personal_history":    true,
	"runtime_provider":    true,
	"bots":                true,
	"mesh":                true,
}

// Lifecycle scripts would make installation depend on a package manager and
// executable build hooks; self-contained archives must not need either.
var installScripts = []string{"preinstall", "install", "postinstall", "prepare"}

// Inspect reads package/package.json from a .tgz without extracting anything else.
func Inspect(tgz string) (*Package, error) {
	f, err := os.Open(tgz)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%s: not a gzip tarball: %w", tgz, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var p *Package
	files := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if p == nil {
				return nil, fmt.Errorf("%s: no package/package.json", tgz)
			}
			if _, err := io.Copy(io.Discard, gz); err != nil {
				return nil, err
			}
			p.files = files
			return p, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", tgz, err)
		}
		rel, err := ArchivePath(h)
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeRegA {
			files[rel] = true
		}
		if rel != "package.json" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, 1<<20))
		if err != nil {
			return nil, err
		}
		if p != nil || h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			return nil, fmt.Errorf("duplicate or non-file package.json")
		}
		p = &Package{}
		if err := json.Unmarshal(exactKeys(data, reflect.TypeOf(p)), p); err != nil {
			return nil, fmt.Errorf("%s: package.json: %w", tgz, err)
		}
		if p.Name == "" || p.Version == "" {
			return nil, fmt.Errorf("%s: package.json has no name or version", tgz)
		}
	}
}

// exactKeys drops, from every object decoded into a struct of type t, the
// keys that name a field only up to case folding ("Scripts", "ſcripts" for
// "scripts"). encoding/json would let such a key overwrite the field;
// npm, pnpm and Node read package.json keys exactly, so the checks must
// see what they see. Anything that is not an object of the expected shape
// is left for json.Unmarshal to report.
func exactKeys(data []byte, t reflect.Type) []byte {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var obj map[string]json.RawMessage
	switch t.Kind() {
	case reflect.Struct:
		if json.Unmarshal(data, &obj) != nil || obj == nil {
			return data
		}
		fields := map[string]reflect.Type{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() || name == "-" {
				continue
			}
			if name == "" {
				name = f.Name
			}
			fields[name] = f.Type
		}
		for k, v := range obj {
			if ft, ok := fields[k]; ok {
				obj[k] = exactKeys(v, ft)
				continue
			}
			for name := range fields {
				if strings.EqualFold(k, name) {
					delete(obj, k)
					break
				}
			}
		}
	case reflect.Map:
		if json.Unmarshal(data, &obj) != nil || obj == nil {
			return data
		}
		for k, v := range obj {
			obj[k] = exactKeys(v, t.Elem())
		}
	default:
		return data
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return data
	}
	return out
}

// Problem is one reason a package cannot be installed.
type Problem struct {
	Code    string // stable id for the UI: not-alcove, protocol, host-range, engines, not-bundle, scripts, capability, sidecar, profiles, previews, skill-dirs, dependencies, name, version
	Message string
}

func (p Problem) String() string { return p.Code + ": " + p.Message }

// Env is what the package is checked against.
type Env struct {
	AlcoveVersion string
	GOOS          string // sidecar key: windows, darwin, linux
}

// Check returns every problem that blocks installation; none means installable.
func (p *Package) Check(env Env) []Problem {
	var out []Problem
	add := func(code, format string, a ...any) { out = append(out, Problem{code, fmt.Sprintf(format, a...)}) }

	if !ValidName(p.Name) {
		add("name", "invalid or reserved package name %q", p.Name)
	}
	if !ValidSegment(p.Version) {
		add("version", "invalid version %q", p.Version)
	} else if _, err := semver.NewVersion(p.Version); err != nil {
		add("version", "invalid version %q", p.Version)
	}
	if p.Dsh.Bundle != nil && (!safeRel(p.Dsh.Bundle.Patch) || !p.files[path.Clean(p.Dsh.Bundle.Patch)]) {
		add("not-bundle", "dsh.bundle.patch must name a file inside the package")
	}
	if p.Engines.Dsh != "" {
		if _, err := semver.NewConstraint(p.Engines.Dsh); err != nil {
			add("engines", "engines.dsh %q: %v", p.Engines.Dsh, err)
		}
	}
	out = append(out, p.DependencyProblems()...)
	for _, s := range installScripts {
		if _, ok := p.Scripts[s]; ok {
			add("scripts", "package declares a %q script; Alcove does not run install scripts", s)
		}
	}
	a := p.Alcove
	if a == nil {
		add("not-alcove", "package.json has no alcove field")
		return out
	}
	if err := a.Contributes.Check(len(a.Sidecar) > 0, p.files); err != nil {
		add("contributes", "%s", err)
	} else if a.Contributes.readsContent() && len(a.Profiles) == 0 {
		add("profiles", "插件会读取工作区内容（边车钩子或网页编辑器），必须用 alcove.profiles 写明启用范围")
	}
	if a.Protocol != Protocol {
		add("protocol", "alcove.protocol %d, this Alcove speaks %d", a.Protocol, Protocol)
	}
	if a.Host == "" {
		add("host-range", "alcove.host is empty")
	} else if ok, err := satisfies(env.AlcoveVersion, a.Host); err != nil {
		add("host-range", "alcove.host %q: %v", a.Host, err)
	} else if !ok {
		add("host-range", "requires Alcove %s, this is %s", a.Host, env.AlcoveVersion)
	}
	for _, c := range a.Capabilities {
		if !KnownCapabilities[c] {
			add("capability", "unknown capability %q", c)
		}
	}
	if len(a.Sidecar) > 0 {
		rel, node, ok := a.SidecarFor(env.GOOS)
		if !ok {
			add("sidecar", "no sidecar for %s", env.GOOS)
		} else if !safeRel(rel) {
			add("sidecar", "sidecar path %q must be relative and stay inside the package", rel)
		} else if node && len(a.Sidecar) > 1 {
			add("sidecar", "a node sidecar cannot be combined with per-OS sidecars")
		}
	}
	for _, name := range sortedKeys(a.MCP) {
		srv := a.MCP[name]
		if !mcpNameRe.MatchString(name) {
			add("mcp", "mcp server name %q must match %s", name, mcpNameRe)
		}
		if cmd, ok := srv.CommandFor(env.GOOS); !ok {
			add("mcp", "mcp server %q has no command for %s", name, env.GOOS)
		} else if cmd != NodeCommand && !safeRel(cmd) {
			add("mcp", "mcp server %q command %q must be \"node\" or a relative path inside the package", name, cmd)
		}
		for key := range srv.Env {
			if key == "" || strings.ContainsAny(key, "=\x00") || mcpReservedEnv(key) {
				add("mcp", "mcp server %q may not set environment variable %q", name, key)
			}
		}
	}
	if a.Avatar != "" && (!safeRel(a.Avatar) || !strings.HasSuffix(strings.ToLower(a.Avatar), ".png")) {
		add("avatar", "avatar %q must be a .png inside the package", a.Avatar)
	}
	for _, prof := range a.Profiles {
		if prof == "" || strings.ContainsAny(prof, `/\ `) {
			add("profiles", "invalid profile name %q", prof)
		}
	}
	for _, ext := range a.Previews {
		if !ValidPreview(ext) {
			add("previews", "previews entry %q must be a file extension like \".docx\" (lower case, with the dot)", ext)
		}
	}
	seen := map[string]bool{}
	for _, dir := range a.SkillDirs {
		key := path.Clean(strings.ReplaceAll(dir, `\`, "/"))
		if strings.TrimSpace(dir) == "" || !safeRel(dir) {
			add("skill-dirs", "skillDirs entry %q must be relative and stay inside the package", dir)
		} else if seen[key] {
			add("skill-dirs", "skillDirs entry %q repeats a directory", dir)
		}
		seen[key] = true
	}
	return out
}

// Requirement is one parsed entry of alcove.requires ("<name>@<range>").
type Requirement struct{ Name, Range string }

// Requirements parses alcove.requires; scoped names keep their leading @.
func (p *Package) Requirements() ([]Requirement, error) {
	if p.Alcove == nil {
		return nil, nil
	}
	var out []Requirement
	for _, r := range p.Alcove.Requires {
		i := strings.LastIndex(r, "@")
		if i <= 0 {
			out = append(out, Requirement{Name: r, Range: "*"})
			continue
		}
		out = append(out, Requirement{Name: r[:i], Range: r[i+1:]})
	}
	return out, nil
}

// Satisfies reports whether version is in the npm-style range.
func Satisfies(version, rng string) (bool, error) { return satisfies(version, rng) }

func satisfies(version, rng string) (bool, error) {
	v, err := semver.NewVersion(version)
	if err != nil {
		return false, fmt.Errorf("version %q: %w", version, err)
	}
	rng = npmComparators(rng)
	c, err := semver.NewConstraint(rng)
	if err != nil {
		return false, err
	}
	if v.Prerelease() == "" {
		return c.Check(v), nil
	}
	// npm admits a prerelease only when a comparator in the same "||" set
	// names a prerelease of the same major.minor.patch (">=0.2.1-rc.5 <0.3.0"
	// admits 0.2.1-rc.7 but not 0.2.2-rc.1; "1.0.0 - 2.0.0" admits none).
	// Masterminds is looser, so check only those sets, prereleases enabled.
	sets := strings.Split(rng, "||")
	if slices.ContainsFunc(sets, anySet) {
		return false, nil
	}
	for _, set := range sets {
		eligible := false
		for _, m := range prereleaseRe.FindAllStringSubmatch(set, -1) {
			if pv, err := semver.NewVersion(m[1]); err == nil &&
				pv.Major() == v.Major() && pv.Minor() == v.Minor() && pv.Patch() == v.Patch() {
				eligible = true
			}
		}
		if !eligible {
			continue
		}
		// node-semver drops comparators that admit every version; with
		// prereleases enabled Masterminds would hold 0.0.0's back.
		fields := slices.DeleteFunc(strings.Fields(set), anySet)
		sc, err := semver.NewConstraint(strings.Join(fields, " "))
		if err != nil {
			return false, err
		}
		sc.IncludePrerelease = true
		if sc.Check(v) {
			return true, nil
		}
	}
	return false, nil
}

// comparatorRe is one comparator of a range: operator, partial version
// (major, minor, patch, each a number or x), prerelease, build.
var comparatorRe = regexp.MustCompile(`^(>=|<=|>|<|=|~>|~|\^)?v?(\d+|[xX*])(?:\.(\d+|[xX*]))?(?:\.(\d+|[xX*]))?(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// npmComparators rewrites the comparators Masterminds reads differently
// from node-semver into node-semver's own expansion: an operator on "*"
// (">=*" is any version, ">*" none), ">=0.0.0" (any), ">" on a partial
// version (">1.1" is ">=1.2.0", which no 1.2.0 prerelease meets), "<" and
// "<=" on one ("<1.1" is "<1.1.0-0", which no 1.1.0 prerelease meets), "~0.0.0"
// (">=0.0.0 <0.1.0-0"; Masterminds sets no upper bound) and hyphen ranges
// ("1.2 - 2" is ">=1.2.0 <3.0.0-0", "1 - *" is ">=1.0.0"). Anything it does
// not recognise is left as it is.
func npmComparators(rng string) string {
	sets := strings.Split(rng, "||")
	for i, set := range sets {
		if m := hyphenRe.FindStringSubmatch(set); m != nil {
			sets[i] = npmHyphen(m[1:6], m[6:11])
			continue
		}
		if strings.Contains(set, " - ") {
			continue
		}
		fields := strings.Fields(set)
		for j, f := range fields {
			m := comparatorRe.FindStringSubmatch(f)
			if m == nil || m[1] == "" || m[6] != "" {
				continue
			}
			op, major, minor, patch, pre := m[1], m[2], m[3], m[4], m[5]
			isX := isXPart
			switch {
			case isX(major):
				if pre != "" {
					continue
				}
				if op == ">" || op == "<" {
					fields[j] = "<0.0.0-0"
				} else {
					fields[j] = "*"
				}
			case op == ">=" && pre == "" && major == "0" && (isX(minor) || minor == "0") && (isX(patch) || patch == "0"):
				fields[j] = "*" // node-semver drops ">=0.0.0": it holds back no prerelease
			case op == ">" && pre == "" && (isX(minor) || isX(patch)):
				M, _ := strconv.Atoi(major)
				if isX(minor) {
					fields[j] = fmt.Sprintf(">=%d.0.0", M+1)
				} else {
					n, _ := strconv.Atoi(minor)
					fields[j] = fmt.Sprintf(">=%d.%d.0", M, n+1)
				}
			case (op == "<" || op == "<=") && pre == "" && (isX(minor) || isX(patch)):
				// "<1.1" is "<1.1.0-0" and "<=1.1" is "<1.2.0-0": no
				// prerelease of the bound itself.
				M, _ := strconv.Atoi(major)
				n, _ := strconv.Atoi(minor)
				switch {
				case op == "<" && isX(minor):
					fields[j] = fmt.Sprintf("<%d.0.0-0", M)
				case op == "<":
					fields[j] = fmt.Sprintf("<%d.%d.0-0", M, n)
				case isX(minor):
					fields[j] = fmt.Sprintf("<%d.0.0-0", M+1)
				default:
					fields[j] = fmt.Sprintf("<%d.%d.0-0", M, n+1)
				}
			case (op == "~" || op == "~>") && major == "0" && minor == "0" && patch == "0":
				fields[j] = "<0.1.0-0"
				if pre != "" {
					fields[j] = ">=0.0.0" + pre + " <0.1.0-0"
				}
			}
		}
		sets[i] = strings.Join(fields, " ")
	}
	return strings.Join(sets, " || ")
}

// hyphenRe is a hyphen range "A - B" of two (partial) versions.
var hyphenRe = regexp.MustCompile(`^\s*[v=]*` + hyphenSide + `\s+-\s+[v=]*` + hyphenSide + `\s*$`)

const hyphenSide = `(\d+|[xX*])(?:\.(\d+|[xX*])(?:\.(\d+|[xX*])(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?)?)?`

func isXPart(s string) bool { return s == "" || s == "x" || s == "X" || s == "*" }

// npmHyphen is node-semver's expansion of "from - to" (major, minor, patch,
// prerelease, build of each side): a partial lower bound starts at its .0,
// a partial upper bound excludes the next minor or major, an x side is open.
func npmHyphen(from, to []string) string {
	var out []string
	switch {
	case isXPart(from[0]):
	case isXPart(from[1]):
		out = append(out, ">="+from[0]+".0.0")
	case isXPart(from[2]):
		out = append(out, ">="+from[0]+"."+from[1]+".0")
	default:
		out = append(out, ">="+from[0]+"."+from[1]+"."+from[2]+from[3])
	}
	switch {
	case isXPart(to[0]):
	case isXPart(to[1]):
		M, _ := strconv.Atoi(to[0])
		out = append(out, fmt.Sprintf("<%d.0.0-0", M+1))
	case isXPart(to[2]):
		n, _ := strconv.Atoi(to[1])
		out = append(out, fmt.Sprintf("<%s.%d.0-0", to[0], n+1))
	default:
		out = append(out, "<="+to[0]+"."+to[1]+"."+to[2]+to[3])
	}
	if len(out) == 0 {
		return "*"
	}
	return strings.Join(out, " ")
}

// anySet reports whether a "||" set (after npmComparators) admits every
// version: node-semver then reduces the whole range to "*", which admits
// no prerelease.
func anySet(set string) bool {
	fields := strings.Fields(set)
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		m := comparatorRe.FindStringSubmatch(f)
		if m == nil || m[5] != "" {
			return false
		}
		switch op := m[1]; {
		case isXPart(m[2]) && (op == "" || op == "="):
		case op == ">=" && m[2] == "0" && (isXPart(m[3]) || m[3] == "0") && (isXPart(m[4]) || m[4] == "0"):
		default:
			return false
		}
	}
	return true
}

// prereleaseRe finds versions carrying a prerelease tag ("0.2.1-rc.5"); the
// spaced " - " of a hyphen range does not match.
var prereleaseRe = regexp.MustCompile(`v?(\d+\.\d+\.\d+-[0-9A-Za-z.-]+)`)

func safeRel(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || strings.Contains(p, ":") {
		return false
	}
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}

// DependencyProblems is shared by new installs and retained-archive migration.
func (p *Package) DependencyProblems() []Problem {
	var out []Problem
	bundled := map[string]bool{}
	for _, name := range p.BundleDependencies {
		bundled[name] = true
	}
	for name := range p.Dependencies {
		if !ValidName(name) || !bundled[name] || !p.files["node_modules/"+name+"/package.json"] {
			out = append(out, Problem{Code: "dependencies", Message: fmt.Sprintf("dependency %q must be listed in bundleDependencies and included in node_modules", name)})
		}
	}
	return out
}

// ValidSegment rejects Win32 aliases even when the host is not Windows.
func ValidSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, `/\:<>"|?*`) || strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") {
		return false
	}
	for _, r := range segment {
		if r < 32 {
			return false
		}
	}
	base, _, _ := strings.Cut(strings.ToUpper(segment), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return false
	}
	return true
}

// reservedNames are entries Alcove itself keeps directly under plugins/
// (installer metadata, task grants, inbox, plugin settings); a package
// directory of the same name would collide with them.
var reservedNames = []string{"packages", "staging", "installed.json", "preinstalled.json", "task-grants.json", "inbox", "settings"}

// ValidName also keeps package directories away from the installer's metadata.
func ValidName(name string) bool {
	for _, part := range strings.Split(strings.TrimPrefix(name, "@"), "/") {
		if !ValidSegment(part) {
			return false
		}
	}
	lower := strings.ToLower(name)
	return nameRe.MatchString(name) && !slices.Contains(reservedNames, lower)
}

var nameRe = regexp.MustCompile(`^(?:@[A-Za-z0-9][A-Za-z0-9._-]*/)?[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ArchivePath is shared by inspection and extraction so validation cannot
// accept an entry that the extractor interprets differently on another OS.
func ArchivePath(h *tar.Header) (string, error) {
	if !safeRel(h.Name) || strings.Contains(h.Name, `\`) || !(h.Name == "package" || strings.HasPrefix(h.Name, "package/")) {
		return "", fmt.Errorf("unsafe archive path %q", h.Name)
	}
	switch h.Typeflag {
	case tar.TypeReg, tar.TypeRegA, tar.TypeDir:
	default:
		return "", fmt.Errorf("unsafe archive entry %q: only regular files and directories are allowed", h.Name)
	}
	// Clean before dropping the leading "/": "package//package.json" is
	// package.json to npm and pnpm, not "/package.json".
	rel := strings.TrimPrefix(path.Clean(strings.TrimPrefix(h.Name, "package")), "/")
	if rel == "" {
		rel = "."
	}
	if rel == "." && h.Typeflag != tar.TypeDir {
		return "", fmt.Errorf("invalid package root %q", h.Name)
	}
	return rel, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
