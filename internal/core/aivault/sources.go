package aivault

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func (x *scan) root(env, relative string) string {
	if env != "" && x.Env != nil {
		if dir := x.Env(env); filepath.IsAbs(dir) {
			return dir
		}
	}
	return filepath.Join(x.Home, relative)
}
func parent(path string, n int) string {
	for range n {
		path = filepath.Dir(path)
	}
	return path
}

// Agents are those whose sessions are found.
var Agents = []string{"claude", "codex", "gemini", "qwen", "copilot", "droid", "cursor-agent", "kimi", "amp", "goose", "opencode", "agy"}

func (x *scan) discover() {
	data := x.root("XDG_DATA_HOME", ".local/share")
	codex := x.root("CODEX_HOME", ".codex")
	titles := map[string]string{}
	x.index(codex, "session_index.jsonl", func(o object) { titles[str(o, "id")] = str(o, "thread_name", "title") })
	var projects map[string]string
	cursor := map[string]object{}
	x.match(x.Home, ".cursor/chats/*/*/meta.json", func(path string) { cursor[filepath.Base(parent(path, 1))] = x.metadata(path) })
	for _, src := range []struct{ agent, root, pattern string }{
		{"claude", x.root("CLAUDE_CONFIG_DIR", ".claude"), "projects/*/*.jsonl"},
		{"codex", codex, "sessions/*/*/*/*.jsonl*"},
		{"codex", codex, "sessions/*.jsonl*"},
		{"codex", codex, "archived_sessions/*.jsonl*"},
		{"gemini", x.Home, ".gemini/tmp/*/chats/*.json*"},
		{"qwen", x.Home, ".qwen/projects/*/chats/*.json*"},
		{"qwen", x.Home, ".qwen/tmp/*/chats/*.json*"},
		{"copilot", x.root("COPILOT_HOME", ".copilot"), "session-state/*/events.jsonl"},
		{"copilot", x.root("COPILOT_HOME", ".copilot"), "session-state/*.jsonl"},
		{"droid", x.Home, ".factory/sessions/*/*.jsonl"},
		{"droid", x.Home, ".factory/sessions/*.jsonl"},
		{"droid", x.Home, ".factory/projects/*/*.jsonl"},
		{"cursor-agent", x.Home, ".cursor/projects/*/agent-transcripts/*/*.jsonl"},
		{"cursor-agent", x.Home, ".cursor/projects/*/agent-transcripts/*.jsonl"},
		{"kimi", x.Home, ".kimi/sessions/*/*/context.jsonl"},
		{"amp", data, "amp/threads/*.json"},
		{"goose", data, "goose/sessions/*.jsonl"},
		{"goose", data, "goose/sessions/sessions.db"},
		{"goose", x.root("APPDATA", "AppData/Roaming"), "Block/goose/data/sessions/sessions.db"},
		{"goose", x.root("LOCALAPPDATA", "AppData/Local"), "Block/goose/data/sessions/sessions.db"},
		{"goose", x.Home, "Library/Application Support/Block/goose/sessions/sessions.db"},
		{"opencode", data, "opencode/opencode*.db"},
	} {
		x.match(src.root, src.pattern, func(path string) {
			if ext := filepath.Ext(path); ext != ".jsonl" && ext != ".json" && ext != ".db" && !strings.HasSuffix(path, ".jsonl.zst") {
				return
			}
			var id string
			if filepath.Base(path) == "events.jsonl" || filepath.Base(path) == "context.jsonl" {
				id = filepath.Base(parent(path, 1))
			}
			for _, s := range x.read(src.agent, path, id) {
				switch s.Agent {
				case "codex":
					s.Title = first(titles[s.ID], s.Title)
				case "cursor-agent":
					o := cursor[s.ID]
					s.Title = first(str(o, "title"), s.Title)
					s.Dir = first(str(o, "cwd"), s.Dir)
					if s.Dir == "" {
						if projects == nil {
							projects = x.cursorProjects()
						}
						rel, _ := filepath.Rel(filepath.Join(x.Home, ".cursor", "projects"), path)
						slug, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
						s.Dir = projects[slug]
					}
					s.touch(o["updatedAt"])
				case "gemini", "qwen":
					if s.Dir == "" {
						x.match(parent(path, 2), ".project_root", func(file string) { s.Dir = strings.TrimSpace(string(x.small(file))) })
					}
				}
				x.publish(s)
			}
		})
	}
	if !slices.Contains(x.Skip, "kimi") {
		x.kimi(x.root("KIMI_CODE_HOME", ".kimi-code"))
	}
	if !slices.Contains(x.Skip, "agy") {
		x.antigravity(x.root("ANTIGRAVITY_CLI_HOME", ".gemini/antigravity-cli"), false)
		for _, name := range []string{"antigravity", "antigravity-ide", "antigravity-acp"} {
			x.antigravity(filepath.Join(x.Home, ".gemini", name), true)
		}
	}
	if !slices.Contains(x.Skip, "opencode") {
		x.openCodeJSON(filepath.Join(data, "opencode", "storage"))
	}
}

func (x *scan) small(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		x.issue(err)
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16<<20))
	x.issue(err)
	return b
}
func (x *scan) metadata(path string) object {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		x.issue(err)
		return nil
	}
	c := x.cache[path]
	if !unchanged(info, c.info) {
		c = cached{info: info, metadata: decode(x.small(path))}
	}
	if c.metadata != nil {
		x.next[path] = c
	}
	return c.metadata
}
func (x *scan) index(root, name string, visit func(object)) {
	x.match(root, name, func(path string) {
		f, err := os.Open(path)
		if err != nil {
			x.issue(err)
			return
		}
		defer f.Close()
		_, err = lines(x.ctx, f, func(line []byte) {
			if r := decode(line); r != nil {
				visit(r)
			}
		})
		x.issue(err)
	})
}
func (x *scan) kimi(root string) {
	dirs := map[string]string{}
	x.index(root, "session_index.jsonl", func(o object) { dirs[str(o, "sessionId")] = str(o, "workDir") })
	x.match(root, "sessions/*/*/state.json", func(path string) {
		state := x.metadata(path)
		dir := parent(path, 1)
		id := filepath.Base(dir)
		main := "main"
		for k, v := range obj(state["agents"]) {
			if str(obj(v), "type") == "main" && obj(v)["parentAgentId"] == nil {
				main = k
				break
			}
		}
		s := Session{ID: id, Agent: "kimi", Path: path}
		x.match(dir, "agents/*/wire.jsonl", func(wire string) {
			if filepath.Base(parent(wire, 1)) == main {
				if rows := x.read("kimi", wire, id); len(rows) > 0 {
					s = rows[0]
				}
			}
		})
		s.Dir = first(dirs[id], s.Dir)
		s.Title = str(state, "title", "lastPrompt")
		s.touch(state["createdAt"], state["updatedAt"])
		x.publish(s)
	})
}

func (x *scan) antigravity(root string, reference bool) {
	dirs := map[string]string{}
	x.index(root, "history.jsonl", func(o object) {
		id, dir := str(o, "conversationId"), str(o, "workspace")
		if prior, ok := dirs[id]; ok && prior != dir {
			dir = ""
		}
		dirs[id] = dir
	})
	var summaries object
	x.match(root, "cache/conversation_metadata.json", func(path string) { summaries = obj(x.metadata(path)["conversations"]) })
	// One representation per conversation, the first that says anything: the
	// CLI's whole transcripts, then the chunk series some versions write
	// instead (naturally ordered: chunk_2 precedes chunk_10).
	seen, empty := map[string]bool{}, map[string]Session{}
	for _, kind := range []string{"transcript_full.jsonl", "transcript.jsonl", "chunks/transcript_full/*.jsonl", "chunks/transcript/*.jsonl"} {
		series := strings.HasPrefix(kind, "chunks/")
		groups := map[string][]string{}
		x.match(root, "brain/*/.system_generated/logs/"+kind, func(path string) {
			up := 3
			if series {
				up = 5
			}
			id := filepath.Base(parent(path, up))
			groups[id] = append(groups[id], path)
		})
		for id, paths := range groups {
			if seen[id] {
				continue
			}
			termsess.SortChunks(paths)
			summary := obj(obj(summaries[id])["summary"])
			s := Session{Agent: "agy", ID: id, Path: paths[0], Dir: dirs[id], Title: str(summary, "Title"), Reference: reference}
			if series {
				s.Path = parent(paths[0], 1) // the series is the transcript
			}
			if uris := list(summary["WorkspaceURIs"]); len(uris) == 1 {
				uri, _ := uris[0].(string)
				s.Dir = first(s.Dir, uri)
			}
			for _, path := range paths {
				for _, part := range x.read("agy", path, id) {
					s.Messages = append(s.Messages, part.Messages...)
					if part.Updated.After(s.Updated) {
						s.Updated = part.Updated
					}
				}
			}
			if len(s.Messages) > 0 {
				seen[id] = true
				x.publish(s)
			} else if _, ok := empty[id]; !ok {
				empty[id] = s
			}
		}
	}
	for id, s := range empty {
		if !seen[id] {
			x.publish(s)
		}
	}
}

// Legacy OpenCode keeps three independent trees. Join by directory/file
// keys; a forged id in metadata must not cause a read outside storage.
func (x *scan) openCodeJSON(root string) {
	sessions := map[string]*Session{}
	x.match(root, "session/*/*.json", func(path string) {
		o := x.metadata(path)
		id := str(o, "id")
		// A session the database took over is told by the database alone:
		// archived there, its leftover file must not bring it back.
		if id == "" || x.stored[id] || str(o, "parentID") != "" || !timestamp(obj(o["time"])["archived"]).IsZero() {
			return
		}
		s := &Session{Agent: "opencode", Path: path, ID: id, Dir: str(o, "directory"), Title: str(o, "title")}
		s.touch(obj(o["time"])["updated"])
		sessions[id] = s
	})
	if len(sessions) == 0 {
		return
	}
	parts := map[string][]string{}
	x.match(root, "part/*/*.json", func(path string) {
		id := filepath.Base(parent(path, 1))
		if t := content(x.metadata(path)); t != "" {
			parts[id] = append(parts[id], t)
		}
	})
	x.match(root, "message/*/*.json", func(path string) {
		if s := sessions[filepath.Base(parent(path, 1))]; s != nil {
			m := x.metadata(path)
			s.add(str(m, "role"), strings.Join(parts[strings.TrimSuffix(filepath.Base(path), ".json")], "\n"))
			s.touch(obj(m["time"])["created"])
		}
	})
	for _, s := range sessions {
		x.publish(*s)
	}
}

var slugSeparators = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// Cursor desktop often omits cwd. Only use its own workspace records if
// exactly one folder matches the transcript's lossy directory name.
func (x *scan) cursorProjects() map[string]string {
	dirs := map[string]string{}
	for _, root := range []string{filepath.Join(x.Home, "Library", "Application Support"), x.root("APPDATA", "AppData/Roaming"), x.root("XDG_CONFIG_HOME", ".config")} {
		x.match(root, "Cursor/User/workspaceStorage/*/workspace.json", func(path string) {
			folder := localDir(str(x.metadata(path), "folder"))
			if folder == "" {
				return
			}
			key := strings.Trim(slugSeparators.ReplaceAllString(folder, "-"), "-")
			if old, ok := dirs[key]; ok && old != folder {
				folder = ""
			}
			dirs[key] = folder
		})
	}
	return dirs
}
