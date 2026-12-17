package projectsecrets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

const defaultCacheTTL = 5 * time.Minute

// Options configures a Resolver.
type Options struct {
	Secrets     credentials.SecretStore
	ReadHostEnv func(string) (string, bool)
	Run         Runner
	Now         func() time.Time
	CacheTTL    time.Duration
}

// Check is one resolved or failed secret in a Result.
type Check struct {
	Name     string `json:"name"`
	Provider string `json:"provider,omitempty"`
	Required bool   `json:"required"`
	Status   string `json:"status"` // resolved | failed
	Error    string `json:"error,omitempty"`
}

// Result is the outcome of resolving a workspace's active secrets.
type Result struct {
	Ready   bool
	Entries []Check
	Env     map[string]string
}

// SecretPair is a remembered secret value for redaction.
type SecretPair struct {
	Name  string
	Value string
}

// Fingerprint is a non-reversible digest of the resolved environment, safe
// to place in launch tuning.
func (r Result) Fingerprint() string {
	if len(r.Env) == 0 {
		return ""
	}
	names := make([]string, 0, len(r.Env))
	for name := range r.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write([]byte(r.Env[name]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (r Result) clone() Result {
	out := Result{Ready: r.Ready, Entries: append([]Check(nil), r.Entries...), Env: make(map[string]string, len(r.Env))}
	for k, v := range r.Env {
		out.Env[k] = v
	}
	return out
}

type cacheEntry struct {
	result    Result
	expiresAt time.Time
}

type flight struct {
	done   chan struct{}
	result Result
	err    error
}

type knownSecret struct {
	name  string
	value string
}

// Resolver resolves and caches project secrets. It also keeps values seen
// in this process so logs and persisted session records can mask them.
type Resolver struct {
	opts Options

	mu       sync.Mutex
	global   uint64
	gens     map[string]uint64
	cache    map[string]cacheEntry
	inflight map[string]*flight
	known    map[string]knownSecret
	// resolvedAll marks workspaces whose active secrets all resolved in
	// this process. After a restart it is empty: providers such as
	// 1Password, AWS and host environment variables have not been read, so
	// old transcripts recovered from disk must not be auto-archived until
	// they are resolved (their values cannot be masked yet).
	resolvedAll map[string]bool
}

// NewResolver returns a resolver with default OS/env/CLI behavior.
func NewResolver(opts Options) *Resolver {
	if opts.Secrets == nil {
		opts.Secrets = &credentials.MemorySecrets{}
	}
	if opts.ReadHostEnv == nil {
		opts.ReadHostEnv = os.LookupEnv
	}
	if opts.Run == nil {
		opts.Run = ExecRunner()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.CacheTTL == 0 {
		opts.CacheTTL = defaultCacheTTL
	}
	return &Resolver{opts: opts, gens: map[string]uint64{}, cache: map[string]cacheEntry{}, inflight: map[string]*flight{}, known: map[string]knownSecret{}, resolvedAll: map[string]bool{}}
}

func (r *Resolver) generation(workspaceID string) string {
	return fmt.Sprintf("%d:%d", r.global, r.gens[workspaceID])
}

// Invalidate drops cached results for one workspace, or all when empty.
func (r *Resolver) Invalidate(workspaceID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if workspaceID == "" {
		r.global++
		r.gens = map[string]uint64{}
		r.cache = map[string]cacheEntry{}
		r.inflight = map[string]*flight{}
		r.resolvedAll = map[string]bool{}
		return
	}
	r.gens[workspaceID]++
	delete(r.resolvedAll, workspaceID)
	prefix := workspaceID + "\x00"
	for key := range r.cache {
		if strings.HasPrefix(key, prefix) {
			delete(r.cache, key)
		}
	}
	for key := range r.inflight {
		if strings.HasPrefix(key, prefix) {
			delete(r.inflight, key)
		}
	}
}

// Remember records a secret value in process memory for masking.
func (r *Resolver) Remember(name, value string) {
	if len(value) < 4 || name == "" {
		return
	}
	r.remember(name, value)
}

// RememberDistinct records a resolved or stored project secret for masking
// only when its value is distinctive enough to replace safely. Very short
// or common values (test, 3000, true, dev, ...) occur in ordinary prose and
// generated HTML/Markdown; masking them would corrupt records and archived
// artifacts. They stay usable as environment variables but are not redacted.
func (r *Resolver) RememberDistinct(name, value string) {
	if name == "" || !redactableSecretValue(value) {
		return
	}
	r.remember(name, value)
}

func (r *Resolver) remember(name, value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.known == nil {
		r.known = map[string]knownSecret{}
	}
	r.known[value] = knownSecret{name: name, value: value}
}

// commonSecretValues are ordinary words, booleans and service ports that
// appear constantly in code, logs and prose. Treating them as redaction
// patterns would turn normal text into «secret:...» markers.
var commonSecretValues = map[string]bool{
	"test": true, "tests": true, "testing": true,
	"dev": true, "development": true, "local": true, "localhost": true,
	"prod": true, "production": true, "stage": true, "staging": true,
	"true": true, "false": true, "yes": true, "no": true,
	"null": true, "none": true, "nil": true, "undefined": true,
	"ok": true, "success": true, "error": true, "default": true,
	"admin": true, "root": true, "user": true, "password": true,
	"secret": true, "token": true, "example": true, "sample": true, "demo": true,
	"3000": true, "3001": true, "5000": true, "5173": true, "8000": true, "8080": true,
	"5432": true, "3306": true, "6379": true, "27017": true,
}

func redactableSecretValue(value string) bool {
	if utf8.RuneCountInString(value) < 6 {
		return false
	}
	trimmed := strings.TrimSpace(value)
	if commonSecretValues[strings.ToLower(trimmed)] {
		return false
	}
	if allDigits(trimmed) && len(trimmed) <= 6 {
		return false
	}
	return true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Redact masks every remembered project secret in text. Longer values are
// replaced first so one secret that contains another is still fully hidden.
func (r *Resolver) Redact(text string) string {
	if text == "" {
		return text
	}
	r.mu.Lock()
	list := make([]knownSecret, 0, len(r.known))
	for _, s := range r.known {
		list = append(list, s)
	}
	r.mu.Unlock()
	if len(list) == 0 {
		return text
	}
	sort.Slice(list, func(i, j int) bool {
		if len(list[i].value) != len(list[j].value) {
			return len(list[i].value) > len(list[j].value)
		}
		return list[i].name < list[j].name
	})
	var b strings.Builder
	for len(text) > 0 {
		limit := len(text)
		markerEnd := -1
		if at := strings.Index(text, "«secret:"); at >= 0 {
			if rel := strings.Index(text[at:], "»"); rel >= 0 {
				limit = at
				markerEnd = at + rel + len("»")
			}
		}
		at, length, name := -1, 0, ""
		for _, s := range list {
			j := indexSecret(text[:limit], s.value)
			if j < 0 {
				continue
			}
			if at < 0 || j < at || (j == at && len(s.value) > length) {
				at, length, name = j, len(s.value), s.name
			}
		}
		if at >= 0 {
			b.WriteString(text[:at])
			b.WriteString("«secret:" + name + "»")
			text = text[at+length:]
			continue
		}
		if markerEnd >= 0 {
			b.WriteString(text[:markerEnd])
			text = text[markerEnd:]
			continue
		}
		b.WriteString(text)
		break
	}
	return b.String()
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// indexSecret finds value in text. Short values only match on word
// boundaries so a value like "test" cannot corrupt "latest" or "user" cannot
// corrupt "username"; longer values still match as substrings. Even with
// boundaries, common short values are filtered out before they reach here
// (RememberDistinct) because they would still corrupt ordinary standalone
// words in prose and generated artifacts.
func indexSecret(text, value string) int {
	if value == "" {
		return -1
	}
	if utf8.RuneCountInString(value) >= 8 {
		return strings.Index(text, value)
	}
	for from := 0; from+len(value) <= len(text); {
		j := strings.Index(text[from:], value)
		if j < 0 {
			return -1
		}
		at := from + j
		beforeOK := true
		if at > 0 {
			r, _ := utf8.DecodeLastRuneInString(text[:at])
			beforeOK = !isWordRune(r)
		}
		afterOK := true
		end := at + len(value)
		if end < len(text) {
			r, _ := utf8.DecodeRuneInString(text[end:])
			afterOK = !isWordRune(r)
		}
		if beforeOK && afterOK {
			return at
		}
		from = at + 1
	}
	return -1
}

// Secrets returns every remembered secret pair.
func (r *Resolver) Secrets() []SecretPair {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SecretPair, 0, len(r.known))
	for _, s := range r.known {
		out = append(out, SecretPair{Name: s.name, Value: s.value})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func activeEntries(entries []Entry, stage string) []Entry {
	if stage == "" {
		stage = StageRuntime
	}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if e.ActiveFor(stage) {
			out = append(out, e)
		}
	}
	return out
}

func cacheKey(workspaceID, stage, salt string, entries []Entry) string {
	keys := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, map[string]any{
			"name": e.Name, "required": e.Required, "stage": e.StageOf(), "provider": e.Provider,
			"reference": e.Reference, "account": e.Account, "secretId": e.SecretID,
			"jsonKey": e.JSONKey, "region": e.Region, "profile": e.Profile, "envVarName": e.EnvVarName,
		})
	}
	b, _ := json.Marshal(keys)
	sum := sha256.Sum256(b)
	return workspaceID + "\x00" + stage + "\x00" + salt + "\x00" + hex.EncodeToString(sum[:])
}

// Resolve resolves active entries for workspaceID at stage. Required
// failures make Ready false and return an error; optional failures are
// recorded and skipped. Results with any failure are not cached.
func (r *Resolver) Resolve(ctx context.Context, workspaceID, stage, cacheSalt string, entries []Entry, fresh bool) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if stage == "" {
		stage = StageRuntime
	}
	active := activeEntries(entries, stage)
	key := cacheKey(workspaceID, stage, cacheSalt, active)
	now := r.opts.Now()

	r.mu.Lock()
	if !fresh {
		if c, ok := r.cache[key]; ok && c.expiresAt.After(now) {
			out := c.result.clone()
			r.mu.Unlock()
			return out, readinessError(out)
		}
	}
	runKey := key + "\x00" + requiredSignature(active)
	if f, ok := r.inflight[runKey]; ok {
		r.mu.Unlock()
		select {
		case <-f.done:
			return f.result.clone(), f.err
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	r.inflight[runKey] = f
	startGen := r.generation(workspaceID)
	r.mu.Unlock()

	result := r.resolveUncached(ctx, workspaceID, active)
	err := readinessError(result)
	allResolved := true
	for _, e := range result.Entries {
		if e.Status != "resolved" {
			allResolved = false
		}
	}
	// Empty workspaces carry no secrets and need no cache entry.
	cacheable := allResolved && len(result.Entries) > 0

	r.mu.Lock()
	f.result, f.err = result.clone(), err
	close(f.done)
	if r.inflight[runKey] == f {
		delete(r.inflight, runKey)
	}
	if r.resolvedAll == nil {
		r.resolvedAll = map[string]bool{}
	}
	r.resolvedAll[workspaceID] = allResolved
	if cacheable && r.generation(workspaceID) == startGen {
		r.cache[key] = cacheEntry{result: result.clone(), expiresAt: r.opts.Now().Add(r.opts.CacheTTL)}
	}
	r.mu.Unlock()
	return result, err
}

// ResolvedAll reports whether every active secret of workspaceID resolved
// in this process. A workspace with no entries counts as resolved.
func (r *Resolver) ResolvedAll(workspaceID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resolvedAll[workspaceID]
}

func requiredSignature(entries []Entry) string {
	var b strings.Builder
	for _, e := range entries {
		if e.Required {
			b.WriteString("1")
		} else {
			b.WriteString("0")
		}
	}
	return b.String()
}

func readinessError(r Result) error {
	var failed []string
	for _, e := range r.Entries {
		if e.Status == "resolved" {
			continue
		}
		if e.Required {
			msg := e.Name
			if e.Error != "" {
				msg += "：" + e.Error
			}
			failed = append(failed, msg)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("项目密钥无法解析：%s", strings.Join(failed, "；"))
}

func (r *Resolver) resolveUncached(ctx context.Context, workspaceID string, active []Entry) Result {
	result := Result{Ready: true, Env: map[string]string{}, Entries: make([]Check, 0, len(active))}
	if len(active) == 0 {
		return result
	}
	values := map[string]string{}
	errs := map[string]string{}

	var awsQueries []awsQuery
	var opEntries []Entry
	for _, e := range active {
		switch e.Provider {
		case ProviderVault:
			if r.opts.Secrets == nil {
				errs[e.Name] = "没有可用的系统凭据存储"
				continue
			}
			b, err := r.opts.Secrets.Get(SecretKey(workspaceID, e.Name))
			switch {
			case errors.Is(err, credentials.ErrNotFound):
				errs[e.Name] = "尚未在钥匙串中保存值"
			case err != nil:
				errs[e.Name] = "读取钥匙串失败：" + err.Error()
			default:
				values[e.Name] = string(b)
			}
		case ProviderHostEnv:
			v, ok := r.opts.ReadHostEnv(e.EnvVarName)
			if !ok {
				errs[e.Name] = "宿主环境变量 " + e.EnvVarName + " 未设置"
			} else {
				values[e.Name] = v
			}
		case ProviderAWS:
			if !isSafeAWSSecretID(e.SecretID) {
				errs[e.Name] = "AWS Secret ID 无效"
				continue
			}
			if e.Region != "" && !isSafeAWSArg(e.Region) {
				errs[e.Name] = "AWS 区域无效"
				continue
			}
			if e.Profile != "" && !isSafeAWSArg(e.Profile) {
				errs[e.Name] = "AWS profile 无效"
				continue
			}
			awsQueries = append(awsQueries, awsQuery{name: e.Name, entry: e, key: awsKey(e)})
		case ProviderOnePassword:
			opEntries = append(opEntries, e)
		default:
			errs[e.Name] = "不支持的密钥来源"
		}
	}
	if len(awsQueries) > 0 {
		for name, res := range resolveAWSBatch(ctx, r.opts.Run, awsQueries) {
			if res.err != nil {
				errs[name] = res.err.Error()
			} else {
				values[name] = res.value
			}
		}
	}
	if len(opEntries) > 0 {
		for name, res := range resolveOnePasswordBatch(ctx, r.opts.Run, opEntries) {
			if res.err != nil {
				errs[name] = res.err.Error()
			} else {
				values[name] = res.value
			}
		}
	}
	for _, e := range active {
		check := Check{Name: e.Name, Provider: e.Provider, Required: e.Required}
		if msg, failed := errs[e.Name]; failed {
			check.Status, check.Error = "failed", msg
			if e.Required {
				result.Ready = false
			}
		} else {
			check.Status = "resolved"
			result.Env[e.Name] = values[e.Name]
			r.RememberDistinct(e.Name, values[e.Name])
		}
		result.Entries = append(result.Entries, check)
	}
	return result
}
