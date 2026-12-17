package projectsecrets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// ErrNotFound is returned when a workspace has no entry with a name.
var ErrNotFound = errors.New("未找到这个项目密钥")

// Store keeps project secret bindings at <data>/project-secrets.json and
// literal values in the credential store.
type Store struct {
	DataDir string
	Path    string
	Secrets credentials.SecretStore
	mu      sync.Mutex
}

// NewStore returns a store rooted at dataDir.
func NewStore(dataDir string, secrets credentials.SecretStore) *Store {
	return &Store{DataDir: dataDir, Path: filepath.Join(dataDir, "project-secrets.json"), Secrets: secrets}
}

// SecretKey is the credential store key of a workspace secret literal.
func SecretKey(workspaceID, name string) string {
	return "project-secret/" + workspaceID + "/" + name
}

func readObject(path string) (map[string]json.RawMessage, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, fmt.Errorf("读取项目密钥配置失败：%w", err)
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	return obj, nil
}

func backupFile(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path+".bak", b, 0o600)
}

func readProjects(top map[string]json.RawMessage) (map[string]map[string]json.RawMessage, error) {
	out := map[string]map[string]json.RawMessage{}
	raw, ok := top["projects"]
	if !ok || len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return out, nil
	}
	var rawProjects map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawProjects); err != nil {
		return nil, fmt.Errorf("读取项目密钥配置失败：%w", err)
	}
	for id, rawProject := range rawProjects {
		project := map[string]json.RawMessage{}
		if len(bytes.TrimSpace(rawProject)) > 0 && !bytes.Equal(bytes.TrimSpace(rawProject), []byte("null")) {
			if err := json.Unmarshal(rawProject, &project); err != nil {
				return nil, fmt.Errorf("读取工作区 %s 的项目密钥配置失败：%w", id, err)
			}
		}
		out[id] = project
	}
	return out, nil
}

func entriesFromProject(project map[string]json.RawMessage) ([]Entry, error) {
	raw, ok := project["secrets"]
	if !ok || len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("读取项目密钥列表失败：%w", err)
	}
	out := make([]Entry, 0, len(list))
	for _, item := range list {
		var e Entry
		if err := json.Unmarshal(item, &e); err != nil {
			return nil, fmt.Errorf("读取项目密钥条目失败：%w", err)
		}
		out = append(out, e)
	}
	return out, nil
}

var entryKeys = []string{
	"name", "description", "required", "stage", "provider", "reference",
	"account", "secretId", "jsonKey", "region", "profile", "envVarName",
}

func entryRaw(e Entry) (map[string]json.RawMessage, error) {
	e.HasValue = false
	b, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func mergeEntryRaw(existing json.RawMessage, e Entry) (json.RawMessage, error) {
	merged := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 && !bytes.Equal(bytes.TrimSpace(existing), []byte("null")) {
		if err := json.Unmarshal(existing, &merged); err != nil {
			return nil, fmt.Errorf("读取已有密钥条目失败：%w", err)
		}
	}
	for _, k := range entryKeys {
		delete(merged, k)
	}
	fresh, err := entryRaw(e)
	if err != nil {
		return nil, err
	}
	for k, v := range fresh {
		merged[k] = v
	}
	return json.Marshal(merged)
}

func projectEntriesRaw(project map[string]json.RawMessage) []json.RawMessage {
	raw, ok := project["secrets"]
	if !ok {
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

func writeProjects(path string, top map[string]json.RawMessage, projects map[string]map[string]json.RawMessage) error {
	outProjects := make(map[string]json.RawMessage, len(projects))
	for id, project := range projects {
		if len(project) == 0 {
			continue
		}
		b, err := json.Marshal(project)
		if err != nil {
			return err
		}
		outProjects[id] = b
	}
	projectsRaw, err := json.Marshal(outProjects)
	if err != nil {
		return err
	}
	top["projects"] = projectsRaw
	if _, ok := top["version"]; !ok {
		top["version"] = json.RawMessage("1")
	}
	b, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := backupFile(path); err != nil {
		return fmt.Errorf("备份项目密钥配置失败：%w", err)
	}
	return fsutil.WriteFile(path, b, 0o600)
}

// All returns every workspace's entries, without literal values.
func (s *Store) All() (map[string][]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	top, err := readObject(s.Path)
	if err != nil {
		return nil, err
	}
	projects, err := readProjects(top)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]Entry, len(projects))
	for id, project := range projects {
		entries, err := entriesFromProject(project)
		if err != nil {
			return nil, err
		}
		out[id] = entries
	}
	return out, nil
}

// List returns the non-sensitive entries of one workspace.
func (s *Store) List(workspaceID string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	top, err := readObject(s.Path)
	if err != nil {
		return nil, err
	}
	projects, err := readProjects(top)
	if err != nil {
		return nil, err
	}
	entries, err := entriesFromProject(projects[workspaceID])
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].Provider == ProviderVault {
			if s.Secrets != nil {
				if _, err := s.Secrets.Get(SecretKey(workspaceID, entries[i].Name)); err == nil {
					entries[i].HasValue = true
				}
			}
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

// Get returns one entry.
func (s *Store) Get(workspaceID, name string) (Entry, bool, error) {
	list, err := s.List(workspaceID)
	if err != nil {
		return Entry{}, false, err
	}
	name = strings.ToUpper(strings.TrimSpace(name))
	for _, e := range list {
		if e.Name == name {
			return e, true, nil
		}
	}
	return Entry{}, false, nil
}

// Save validates and stores e. For host-vault entries literalValue replaces
// the credential-store value; empty keeps an existing value on edit.
func (s *Store) Save(workspaceID string, e Entry, literalValue string) error {
	if strings.TrimSpace(workspaceID) == "" {
		return fmt.Errorf("缺少工作区")
	}
	normalized, err := Normalize(e)
	if err != nil {
		return err
	}
	e = normalized
	s.mu.Lock()
	defer s.mu.Unlock()
	top, err := readObject(s.Path)
	if err != nil {
		return err
	}
	projects, err := readProjects(top)
	if err != nil {
		return err
	}
	project := projects[workspaceID]
	if project == nil {
		project = map[string]json.RawMessage{}
	}
	existingEntries, err := entriesFromProject(project)
	if err != nil {
		return err
	}
	var old *Entry
	for i := range existingEntries {
		if existingEntries[i].Name == e.Name {
			copy := existingEntries[i]
			old = &copy
			break
		}
	}
	key := SecretKey(workspaceID, e.Name)
	if e.Provider == ProviderVault {
		if s.Secrets == nil {
			return fmt.Errorf("没有可用的系统凭据存储")
		}
		if literalValue != "" {
			if err := s.Secrets.Set(key, []byte(literalValue)); err != nil {
				return fmt.Errorf("把密钥存进钥匙串失败：%w", err)
			}
		} else {
			if old == nil || old.Provider != ProviderVault {
				return fmt.Errorf("请填写密钥值")
			}
			if _, err := s.Secrets.Get(key); err != nil {
				if errors.Is(err, credentials.ErrNotFound) {
					return fmt.Errorf("请填写密钥值；钥匙串里没有这个密钥")
				}
				return fmt.Errorf("读取钥匙串失败：%w", err)
			}
		}
	}

	rawEntries := projectEntriesRaw(project)
	updated := false
	for i, raw := range rawEntries {
		var stub struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &stub) == nil && stub.Name == e.Name {
			merged, err := mergeEntryRaw(raw, e)
			if err != nil {
				return err
			}
			rawEntries[i] = merged
			updated = true
			break
		}
	}
	if !updated {
		merged, err := mergeEntryRaw(nil, e)
		if err != nil {
			return err
		}
		rawEntries = append(rawEntries, merged)
	}
	encoded, err := json.Marshal(rawEntries)
	if err != nil {
		return err
	}
	project["secrets"] = encoded
	projects[workspaceID] = project
	if err := writeProjects(s.Path, top, projects); err != nil {
		return err
	}
	// Switching away from the vault removes the old literal only after the
	// new binding is safely written.
	if old != nil && old.Provider == ProviderVault && e.Provider != ProviderVault && s.Secrets != nil {
		if err := s.Secrets.Delete(key); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return fmt.Errorf("项目密钥已保存，但旧钥匙串值未能删除：%w", err)
		}
	}
	return nil
}

// Delete removes one entry and its literal secret.
func (s *Store) Delete(workspaceID, name string) error {
	name = strings.ToUpper(strings.TrimSpace(name))
	if strings.TrimSpace(workspaceID) == "" || name == "" {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	top, err := readObject(s.Path)
	if err != nil {
		return err
	}
	projects, err := readProjects(top)
	if err != nil {
		return err
	}
	project := projects[workspaceID]
	if project == nil {
		return ErrNotFound
	}
	rawEntries := projectEntriesRaw(project)
	out := make([]json.RawMessage, 0, len(rawEntries))
	found, wasVault := false, false
	for _, raw := range rawEntries {
		var stub struct {
			Name     string `json:"name"`
			Provider string `json:"provider"`
		}
		if json.Unmarshal(raw, &stub) == nil && stub.Name == name {
			found = true
			wasVault = stub.Provider == ProviderVault
			continue
		}
		out = append(out, raw)
	}
	if !found {
		return ErrNotFound
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return err
	}
	project["secrets"] = encoded
	if len(out) == 0 {
		delete(project, "secrets")
	}
	if len(project) == 0 {
		delete(projects, workspaceID)
	}
	if err := writeProjects(s.Path, top, projects); err != nil {
		return err
	}
	if wasVault && s.Secrets != nil {
		if err := s.Secrets.Delete(SecretKey(workspaceID, name)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return fmt.Errorf("密钥条目已删除，但钥匙串值未能删除：%w", err)
		}
	}
	return nil
}

// DeleteWorkspace removes every project secret declaration for a workspace
// and then deletes its host-vault values from the credential store.
func (s *Store) DeleteWorkspace(workspaceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	top, err := readObject(s.Path)
	if err != nil {
		return err
	}
	projects, err := readProjects(top)
	if err != nil {
		return err
	}
	project, ok := projects[workspaceID]
	if !ok {
		return nil
	}
	var names []string
	for _, rawEntry := range projectEntriesRaw(project) {
		var stub struct {
			Name     string `json:"name"`
			Provider string `json:"provider"`
		}
		if json.Unmarshal(rawEntry, &stub) != nil || stub.Name == "" {
			continue
		}
		if stub.Provider == ProviderVault || stub.Provider == "" {
			names = append(names, stub.Name)
		}
	}
	delete(projects, workspaceID)
	if err := writeProjects(s.Path, top, projects); err != nil {
		return err
	}
	if s.Secrets == nil {
		return nil
	}
	var errs []string
	for _, name := range names {
		if err := s.Secrets.Delete(SecretKey(workspaceID, name)); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			errs = append(errs, fmt.Sprintf("%s：%v", name, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("项目密钥配置已删除，但钥匙串值未能全部删除：%s", strings.Join(errs, "；"))
	}
	return nil
}
