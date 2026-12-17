// Package host installs, lists and removes Alcove plugin packages.
//
// Alcove owns the extracted package store and the atomic current marker.
// Kept archives remain available for integrity checks and legacy migration.
package host

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

// Host manages plugin packages on disk. Dir is Alcove's plugin directory
// (%LOCALAPPDATA%\Alcove\plugins): packages/ holds the stored .tgz files and
// installed.json the install records.
type Host struct {
	Dir           string
	AlcoveVersion string
	GOOS          string
	// TrustedKeys verify package signatures (built-in first-party key plus
	// organisation keys from policy).
	TrustedKeys []ed25519.PublicKey
	// AllowUnsigned skips the signature check; development builds only.
	AllowUnsigned bool

	Log func(string)

	mu sync.Mutex
}

// MCPServer is one alcove.mcp server as recorded: Command is "node" or a
// package-relative path; ${package} in Args and Env is not yet replaced.
type MCPServer struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Installed is one install record.
type Installed struct {
	Source      string             `json:"source,omitempty"`
	Contributes *pkg.Contributions `json:"contributes,omitempty"`

	Name                 string   `json:"name"`
	Version              string   `json:"version"`
	SHA256               string   `json:"sha256"`
	StoreDir             string   `json:"storeDir,omitempty"`
	LegacyCheckedVersion string   `json:"legacyCheckedVersion,omitempty"`
	Stored               string   `json:"stored"`  // .tgz inside the package store
	Targets              []string `json:"targets"` // alcove.profiles as declared, e.g. personal, daily
	Capabilities         []string `json:"capabilities"`
	Sidecar              string   `json:"sidecar,omitempty"` // relative path for this OS
	Title                string   `json:"title,omitempty"`
	Avatar               string   `json:"avatar,omitempty"`    // relative path of a PNG
	Assistant            bool     `json:"assistant,omitempty"` // alcove.assistant
	Previews             []string `json:"previews,omitempty"`  // alcove.previews: extensions it previews in the pane
	SkillDirs            []string `json:"skillDirs,omitempty"` // package-relative roots, kept for launches without reading the manifest
	// SidecarNode: Sidecar is a script run with Alcove's Node (alcove.sidecar.node).
	SidecarNode bool `json:"sidecarNode,omitempty"`
	// MCP are alcove.mcp resolved for this OS, sorted by name.
	MCP         []MCPServer `json:"mcp,omitempty"`
	SignedBy    int         `json:"signedBy"` // index into TrustedKeys, -1 when unsigned
	InstalledAt time.Time   `json:"installedAt"`
	// Incomplete marks a legacy failed install. Uninstall clears its record.
	Incomplete bool `json:"incomplete,omitempty"`
}

// Plan is what the install dialog shows before the user confirms.
type Plan struct {
	Source   string
	Path     string
	Package  *pkg.Package
	SHA256   string
	SignedBy int
	Problems []pkg.Problem
	// Replaces is the installed version this package updates, nil for a
	// new install. Installing it atomically switches the current version.
	Replaces  *Installed
	storedNew bool
}

// OK reports whether the plan can be installed.
func (p *Plan) OK() bool { return len(p.Problems) == 0 }

// StepError says which installation step failed.
type StepError struct {
	Step       string // signature, inspect, check, store
	Err        error
	RolledBack bool
}

func (e *StepError) Error() string {
	return fmt.Sprintf("plugin install failed at %s: %v", e.Step, e.Err)
}

func (e *StepError) Unwrap() error { return e.Err }

// Prepare checks a package file without changing anything: signature,
// package.json rules and host-side requirements.
func (h *Host) Prepare(ctx context.Context, tgz string) (*Plan, error) {
	tgz, err := filepath.Abs(tgz)
	if err != nil {
		return nil, err
	}
	// Work on a private snapshot: the signature check, inspection and
	// install all see the same bytes even if the source changes meanwhile.
	snap, err := h.snapshot(tgz)
	if err != nil {
		return nil, &StepError{Step: "inspect", Err: err}
	}
	plan := &Plan{Path: snap, SignedBy: -1}
	ok := false
	defer func() {
		if !ok {
			os.Remove(snap)
		}
	}()
	digest, err := sig.Digest(snap)
	if err != nil {
		return nil, &StepError{Step: "inspect", Err: err}
	}
	plan.SHA256 = hex.EncodeToString(digest)

	i, err := -1, error(sig.ErrUnsigned)
	if raw, rerr := os.ReadFile(tgz + ".sig"); rerr == nil {
		i, err = sig.VerifyDigest(digest, raw, tgz+".sig", h.TrustedKeys)
	} else if !errors.Is(rerr, os.ErrNotExist) {
		err = rerr
	}
	if err == nil {
		plan.SignedBy = i
	} else if !h.AllowUnsigned {
		return nil, &StepError{Step: "signature", Err: err}
	}

	p, err := pkg.Inspect(snap)
	if err != nil {
		return nil, &StepError{Step: "inspect", Err: err}
	}
	plan.Package = p

	if err := ctx.Err(); err != nil {
		return nil, &StepError{Step: "check", Err: err}
	}
	plan.Problems = p.Check(pkg.Env{AlcoveVersion: h.AlcoveVersion, GOOS: h.GOOS})
	for _, name := range p.MissingFiles(h.GOOS) {
		plan.Problems = append(plan.Problems, pkg.Problem{Code: "files", Message: "包里缺少清单声明的文件 " + name})
	}

	h.mu.Lock()
	installed, err := h.load()
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if cur, ok := installed[p.Name]; ok && !cur.Incomplete && cur.Version != p.Version {
		plan.Replaces = &cur
		plan.Problems = append(plan.Problems, dependentProblems(p, installed)...)
	}
	plan.Problems = append(plan.Problems, stateProblems(p, installed, plan.Replaces)...)

	ok = true
	return plan, nil
}

// snapshot copies src into Dir/staging and returns the copy's path.
func (h *Host) snapshot(src string) (string, error) {
	dir := filepath.Join(h.Dir, "staging")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "pkg-*.tgz")
	if err != nil {
		return "", err
	}
	f.Close()
	if err := copyFile(src, f.Name()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// Discard drops a plan that will not be installed. Install discards its plan
// itself, whatever the outcome.
func (h *Host) Discard(plan *Plan) {
	if plan != nil && filepath.Dir(plan.Path) == filepath.Join(h.Dir, "staging") {
		os.Remove(plan.Path)
	}
}

// stateProblems checks p against the installed records: not installed yet
// (or still at the version it replaces), and every required plugin present
// in a satisfying version.
func stateProblems(p *pkg.Package, installed map[string]Installed, replaces *Installed) []pkg.Problem {
	var out []pkg.Problem
	if cur, ok := installed[p.Name]; ok && (replaces == nil || cur.Incomplete || cur.SHA256 != replaces.SHA256) {
		msg := fmt.Sprintf("%s %s is installed; uninstall it first", cur.Name, cur.Version)
		if cur.Incomplete {
			msg = fmt.Sprintf("%s %s is left over from a failed install; uninstall it first", cur.Name, cur.Version)
		}
		out = append(out, pkg.Problem{Code: "already-installed", Message: msg})
	}
	reqs, _ := p.Requirements()
	for _, r := range reqs {
		cur, ok := installed[r.Name]
		if !ok {
			out = append(out, pkg.Problem{Code: "requires", Message: fmt.Sprintf("install %s@%s first", r.Name, r.Range)})
			continue
		}
		if cur.Incomplete {
			out = append(out, pkg.Problem{Code: "requires", Message: fmt.Sprintf("%s is left over from a failed install; uninstall and reinstall it first", r.Name)})
			continue
		}
		if ok, err := pkg.Satisfies(cur.Version, r.Range); err != nil || !ok {
			out = append(out, pkg.Problem{Code: "requires", Message: fmt.Sprintf("needs %s@%s, installed is %s", r.Name, r.Range, cur.Version)})
		}
	}
	return out
}

// dependentProblems reports installed plugins whose alcove.requires the new
// version of p no longer satisfies.
func dependentProblems(p *pkg.Package, installed map[string]Installed) []pkg.Problem {
	var out []pkg.Problem
	for _, rec := range installed {
		if rec.Name == p.Name || rec.Incomplete {
			continue
		}
		dep, err := pkg.Inspect(rec.Stored)
		if err != nil {
			continue
		}
		reqs, _ := dep.Requirements()
		for _, r := range reqs {
			if r.Name != p.Name {
				continue
			}
			if ok, err := pkg.Satisfies(p.Version, r.Range); err != nil || !ok {
				out = append(out, pkg.Problem{Code: "requires", Message: fmt.Sprintf("%s needs %s@%s; update or uninstall it first", rec.Name, r.Name, r.Range)})
			}
		}
	}
	return out
}

// Install carries out a confirmed plan. On failure everything already done
// is undone and the returned *StepError says where it stopped.
func (h *Host) Install(ctx context.Context, plan *Plan) (*Installed, error) {
	defer h.Discard(plan)
	if !plan.OK() {
		return nil, &StepError{Step: "check", Err: fmt.Errorf("%d problem(s): %s", len(plan.Problems), plan.Problems[0])}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	p := plan.Package

	// Re-check the file did not change between Prepare and Install.
	digest, err := sig.Digest(plan.Path)
	if err != nil || hex.EncodeToString(digest) != plan.SHA256 {
		return nil, &StepError{Step: "inspect", Err: errors.New("package file changed after it was checked")}
	}

	// Another install or uninstall may have run since Prepare: re-check the
	// installed state under the lock before touching files.
	installed, err := h.load()
	if err != nil {
		return nil, &StepError{Step: "check", Err: err}
	}
	probs := stateProblems(p, installed, plan.Replaces)
	if r := plan.Replaces; r != nil {
		if cur, ok := installed[p.Name]; !ok || cur.Incomplete || cur.SHA256 != r.SHA256 {
			probs = append(probs, pkg.Problem{Code: "already-installed", Message: fmt.Sprintf("%s %s is no longer the installed version", r.Name, r.Version)})
		}
		// A plugin installed since Prepare may need the version replaced.
		probs = append(probs, dependentProblems(p, installed)...)
	}
	if len(probs) > 0 {
		return nil, &StepError{Step: "check", Err: fmt.Errorf("installed plugins changed after the check: %s", probs[0])}
	}
	if plan.Replaces != nil {
		// Use the current record when switching versions.
		cur := installed[p.Name]
		plan.Replaces = &cur
	}

	stored := filepath.Join(h.Dir, "packages", storeName(p.Name, p.Version, plan.SHA256))
	plan.storedNew = false
	if digest, err := sig.Digest(stored); err == nil {
		// Reuse retained archives on downgrade; a failed attempt must not
		// remove an archive that predates this plan.
		if hex.EncodeToString(digest) != plan.SHA256 {
			return nil, &StepError{Step: "store", Err: errors.New("existing stored archive has a different digest")}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := copyFile(plan.Path, stored); err != nil {
			return nil, &StepError{Step: "store", Err: err}
		}
		plan.storedNew = true
	} else {
		return nil, &StepError{Step: "store", Err: err}
	}
	if digest, err := sig.Digest(stored); err != nil || hex.EncodeToString(digest) != plan.SHA256 {
		h.discardStored(plan, stored)
		return nil, &StepError{Step: "inspect", Err: errors.New("package file changed after it was checked")}
	}

	_, existingErr := os.Stat(h.storeDir(p.Name, p.Version))
	dir, err := h.extract(ctx, stored, p.Name, p.Version)
	if err != nil {
		h.discardStored(plan, stored)
		return nil, &StepError{Step: "store", Err: err, RolledBack: true}
	}
	committed := false
	defer func() {
		if !committed && errors.Is(existingErr, os.ErrNotExist) {
			os.RemoveAll(dir)
			os.Remove(filepath.Dir(dir))
		}
	}()
	rec, err := h.record(plan, stored)
	if err != nil {
		h.discardStored(plan, stored)
		return nil, err
	}
	committed = true
	if old := plan.Replaces; old != nil && old.Stored != stored {
		os.Remove(old.Stored)
	}
	return rec, nil
}

// record publishes an install record after its package tree is complete.
func (h *Host) record(plan *Plan, stored string) (*Installed, error) {
	p := plan.Package
	rec := Installed{
		Name: p.Name, Version: p.Version, SHA256: plan.SHA256, Stored: stored,
		StoreDir: h.storeDir(p.Name, p.Version),
		SignedBy: plan.SignedBy, InstalledAt: time.Now().UTC(),
	}
	// An update keeps when the package was first installed: Assistant picks
	// the first-installed assistant, which an update must not change.
	if r := plan.Replaces; r != nil && !r.InstalledAt.IsZero() {
		rec.InstalledAt = r.InstalledAt
	}
	if p.Alcove != nil {
		rec.Source, rec.Contributes = plan.Source, p.Alcove.Contributes
		rec.Capabilities = p.Alcove.Capabilities
		if rel, node, ok := p.Alcove.SidecarFor(h.GOOS); ok {
			rec.Sidecar, rec.SidecarNode = rel, node
		}
		for _, name := range slices.Sorted(maps.Keys(p.Alcove.MCP)) {
			srv := p.Alcove.MCP[name]
			cmd, _ := srv.CommandFor(h.GOOS)
			rec.MCP = append(rec.MCP, MCPServer{Name: name, Command: cmd, Args: srv.Args, Env: srv.Env})
		}
		rec.Targets = p.Alcove.Profiles
		rec.Title, rec.Avatar, rec.Assistant = p.Alcove.Title, p.Alcove.Avatar, p.Alcove.Assistant
		rec.Previews = p.Alcove.Previews
		rec.SkillDirs = p.Alcove.SkillDirs
	}
	all, err := h.load()
	if err == nil {
		all[p.Name] = rec
		err = h.save(all)
	}
	if err != nil {
		return nil, &StepError{Step: "store", Err: err}
	}
	return &rec, nil
}

// Uninstall removes the install record and retained archive. Version trees stay
// available to running processes; PruneVersions reclaims unused trees.
// The caller stops the sidecar first.
func (h *Host) Uninstall(ctx context.Context, name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	all, err := h.load()
	if err != nil {
		return err
	}
	rec, ok := all[name]
	if !ok {
		return fmt.Errorf("%s is not installed", name)
	}
	// A corrupted record must not point removal at shared or foreign trees.
	if rec.StoreDir != "" {
		if err := h.checkVersionDir(name, rec.StoreDir); err != nil {
			return err
		}
	}
	if err := os.Remove(rec.Stored); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(all, name)
	return h.save(all)
}

// List returns install records sorted by name.
func (h *Host) List() ([]Installed, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	all, err := h.load()
	if err != nil {
		return nil, err
	}
	out := make([]Installed, 0, len(all))
	for _, r := range all {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SidecarPath is the absolute sidecar executable of an installed package, or
// "" when it has none or its package has not been migrated.
func (h *Host) SidecarPath(rec Installed) string {
	if rec.Sidecar == "" || h.PackageDir(rec) == "" {
		return ""
	}
	return filepath.Join(h.PackageDir(rec), filepath.FromSlash(rec.Sidecar))
}

// AvatarPath is where an installed plugin's avatar is, or "" without one.
func (h *Host) AvatarPath(rec Installed) string {
	if rec.Avatar == "" || h.PackageDir(rec) == "" {
		return ""
	}
	return filepath.Join(h.PackageDir(rec), filepath.FromSlash(rec.Avatar))
}

func (h *Host) recordsPath() string { return filepath.Join(h.Dir, "installed.json") }

type diskRecord struct {
	Installed
	Removing bool `json:"removing"`
	Signer   *int `json:"signedBy"`
}

func (record diskRecord) installed() Installed {
	if record.Signer == nil {
		record.SignedBy = -1
	} else {
		record.SignedBy = *record.Signer
	}
	return record.Installed
}

func (h *Host) load() (map[string]Installed, error) {
	all := map[string]Installed{}
	data, err := os.ReadFile(h.recordsPath())
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	// The old removal marker is read only to discard its record. Profile
	// ownership and other dsh fields are deliberately ignored.
	records := map[string]diskRecord{}
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("%s: %w", h.recordsPath(), err)
	}
	// current is the commit point. An interrupted index write must not expose
	// a new version before its marker switches, or resurrect an uninstalled one.
	for name, rec := range records {
		if rec.StoreDir != "" {
			raw, err := os.ReadFile(h.currentPath(name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			rec = diskRecord{}
			if err := json.Unmarshal(raw, &rec); err != nil {
				return nil, err
			}
		}
		if !rec.Removing {
			all[name] = rec.installed()
		}
	}
	return all, nil
}

func (h *Host) save(all map[string]Installed) error {
	old, err := os.ReadFile(h.recordsPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	previous := map[string]diskRecord{}
	if old != nil {
		if err := json.Unmarshal(old, &previous); err != nil {
			return err
		}
	}
	for name, rec := range all {
		if prior, ok := previous[name]; ok && prior.StoreDir == "" && rec.StoreDir != "" {
			// Migration must still recover the legacy record if interrupted before
			// publishing its first store version.
			if err := atomicJSON(h.currentPath(name), prior.installed()); err != nil {
				return err
			}
		}
	}
	index, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	// An unchanged index (every start's Migrate) is not written again.
	if !bytes.Equal(index, old) {
		if err := atomicBytes(h.recordsPath(), index); err != nil {
			return err
		}
	}
	for name, rec := range all {
		if rec.StoreDir == "" {
			continue
		}
		data, err := json.MarshalIndent(rec, "", "  ")
		if err != nil {
			return err
		}
		if current, err := os.ReadFile(h.currentPath(name)); err == nil && bytes.Equal(current, data) {
			continue
		}
		if err := atomicBytes(h.currentPath(name), data); err != nil {
			// Before the marker switches the previous index remains authoritative.
			if old == nil {
				return errors.Join(err, os.Remove(h.recordsPath()))
			}
			return errors.Join(err, atomicBytes(h.recordsPath(), old))
		}
	}
	for name := range previous {
		if _, ok := all[name]; !ok {
			if !pkg.ValidName(name) {
				return fmt.Errorf("invalid store name %q", name)
			}
			if err := os.Remove(h.currentPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func (h *Host) discardStored(plan *Plan, stored string) {
	if plan.storedNew {
		os.Remove(stored)
	}
}

// storeName turns "@scope/name" + version into
// "scope__name-version-<sha256 prefix>.tgz". The readable part can collide
// ("@foo/bar" and "foo__bar"); the digest prefix keeps distinct archives apart.
func storeName(name, version, sha256 string) string {
	n := strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "__")
	if len(sha256) > 16 {
		sha256 = sha256[:16]
	}
	return n + "-" + version + "-" + sha256 + ".tgz"
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// Assistant is the name of the plugin that is Index's assistant side
// (alcove.assistant, Charter ADR 0010): of the complete installs declaring
// it and holding inbox, the first installed; "" when there is none.
func Assistant(recs []Installed) string {
	var best *Installed
	for i := range recs {
		r := &recs[i]
		if !r.Assistant || r.Incomplete || !slices.Contains(r.Capabilities, "inbox") {
			continue
		}
		if best == nil || r.InstalledAt.Before(best.InstalledAt) || r.InstalledAt.Equal(best.InstalledAt) && r.Name < best.Name {
			best = r
		}
	}
	if best == nil {
		return ""
	}
	return best.Name
}
