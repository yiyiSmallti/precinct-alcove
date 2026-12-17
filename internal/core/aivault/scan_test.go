package aivault

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func fixture(t *testing.T, home, name, text string) string {
	t.Helper()
	path := filepath.Join(home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func scanAll(t *testing.T, sc *Scanner) []Session {
	t.Helper()
	out, err := sc.Scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHistorySources(t *testing.T) {
	sc := &Scanner{Home: t.TempDir()}
	for path, text := range map[string]string{
		".claude/projects/p/c.jsonl": `{"type":"user","message":{"content":"hello"}}
{"type":"assistant","message":{"content":[{"type":"thinking","text":"hidden"},{"type":"text","text":"world"}]}}
{"type":"custom-title","customTitle":"renamed"}`,
		".claude/projects/p/c/subagents/agent-a.jsonl": `{"type":"user","message":{"content":"skip"}}`,
		".codex/sessions/2026/12/16/rollout-abc.jsonl": `{"type":"session_meta","payload":{"id":"z","cwd":"/repo"}}
{"type":"event_msg","payload":{"type":"user_message","message":"hello"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}
{"type":"event_msg","payload":{"type":"agent_message","message":"world"}}`,
		".codex/session_index.jsonl": `{"id":"z","thread_name":"renamed"}`,
		".codex/sessions/sub.jsonl": `{"type":"session_meta","payload":{"source":{"subagent":{}}}}
{"type":"event_msg","payload":{"type":"user_message","message":"skip"}}`,
		".gemini/tmp/repo/chats/session-a.jsonl": `{"sessionId":"g"}
{"type":"user","content":[{"text":"<session_context>\n- **Workspace Directories:**\n  - /repo"}]}
{"type":"user","content":[{"text":"hello"}]}
{"type":"gemini","content":"world"}`,
		".qwen/projects/p/chats/q.json":         `{"sessionId":"q","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"world"}]}`,
		".gemini/antigravity-cli/history.jsonl": `{"conversationId":"a","workspace":"/repo"}`,
		".gemini/antigravity-cli/brain/a/.system_generated/logs/chunks/transcript_full/chunk_2.jsonl":  `{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<USER_REQUEST>hello</USER_REQUEST>ignore"}`,
		".gemini/antigravity-cli/brain/a/.system_generated/logs/chunks/transcript_full/chunk_10.jsonl": `{"type":"PLANNER_RESPONSE","source":"MODEL","content":"world"}`,
		".factory/sessions/p/d.jsonl": `{"type":"session_start","id":"d"}
{"type":"message","message":{"role":"user","content":"hello"}}
{"type":"message","message":{"role":"user","visibility":"llm_only","content":"skip"}}
{"type":"message","role":"assistant","text":"world"}`,
		".cursor/projects/p/agent-transcripts/b/b.jsonl": `{"role":"user","message":{"content":"<user_query>hello</user_query>"}}
{"role":"assistant","content":"world"}`,
		".cursor/chats/hash/b/meta.json": `{"title":"renamed","cwd":"/repo"}`,
		".copilot/session-state/github/events.jsonl": `{"type":"session.start","data":{"sessionId":"github","context":{"gitRoot":"/repo"}}}
{"type":"user.message","data":{"content":"hello","transformedContent":"skip"}}
{"type":"assistant.message","data":{"content":"world"}}`,
		".kimi-code/session_index.jsonl":             `{"sessionId":"session_k","workDir":"/repo"}`,
		".kimi-code/sessions/p/session_k/state.json": `{"title":"renamed","agents":{"root":{"type":"main"}}}`,
		".kimi-code/sessions/p/session_k/agents/root/wire.jsonl": `{"type":"context.append_message","message":{"role":"user","origin":{"kind":"user"},"content":"hello"}}
{"type":"context.append_loop_event","event":{"type":"content.part","part":{"type":"text","text":"wo"}}}
{"type":"context.append_loop_event","event":{"type":"content.part","part":{"type":"text","text":"rld"}}}`,
		".local/share/amp/threads/T-1.json": `{"id":"T-1","messages":[{"role":"user","content":[{"type":"text","text":"hello"}]},{"role":"assistant","content":"world"}]}`,
		".local/share/goose/sessions/old.jsonl": `{"role":"user","content":"hello"}
{"role":"assistant","content":"world"}`,
		".local/share/opencode/storage/session/p/ses.json":  `{"id":"ses","directory":"/repo"}`,
		".local/share/opencode/storage/message/ses/m1.json": `{"role":"user"}`,
		".local/share/opencode/storage/message/ses/m2.json": `{"role":"assistant"}`,
		".local/share/opencode/storage/part/m1/p.json":      `{"type":"text","text":"hello"}`,
		".local/share/opencode/storage/part/m2/p.json":      `{"type":"text","text":"world"}`,
	} {
		fixture(t, sc.Home, path, text)
	}
	got := scanAll(t, sc)
	if len(got) != 12 {
		t.Fatalf("%d: %+v", len(got), got)
	}
	for _, s := range got {
		if !reflect.DeepEqual(s.Messages, []Message{{true, "hello"}, {false, "world"}}) || !s.CanResume() {
			t.Errorf("%+v", s)
		}
		switch s.Agent {
		case "claude", "codex", "cursor-agent", "kimi":
			if s.Title != "renamed" {
				t.Errorf("title %+v", s)
			}
		}
		switch s.Agent {
		case "codex", "gemini", "agy", "cursor-agent", "copilot", "kimi", "opencode":
			if s.Dir != localDir("/repo") {
				t.Errorf("project %+v", s)
			}
		}
	}
}

func TestIncrementalHistory(t *testing.T) {
	sc := &Scanner{Home: t.TempDir(), DataDir: t.TempDir()}
	name := ".claude/projects/a/s.jsonl"
	first := `{"type":"user","timestamp":"2026-12-01T00:00:00Z","message":{"content":"开始"}}` + "\n"
	path := fixture(t, sc.Home, name, first)
	a := scanAll(t, sc)[0]
	checkpoint := sc.cache[path].state
	if checkpoint == nil || len(scanAll(t, sc)) != 1 || sc.cache[path].state != checkpoint {
		t.Fatal("cache miss")
	}
	second := `{"type":"assistant","timestamp":"2026-12-02T00:00:00Z","message":{"content":"Answer + 关键字"}}` + "\n"
	fixture(t, sc.Home, name, first+second)
	b := scanAll(t, sc)
	if len(a.Messages) != 1 || len(b[0].Messages) != 2 || !b[0].Updated.After(a.Updated) {
		t.Fatal(a, b)
	}
	if hits := Search(t.Context(), b, Filter{Agent: "claude", Since: a.Updated, Query: "answer + 关键字"}); len(hits) != 1 || hits[0].Message != 1 {
		t.Fatal(hits)
	}
	for _, f := range []Filter{{Project: "other"}, {Agent: "codex"}, {Since: b[0].Updated.Add(time.Hour)}} {
		if len(Search(t.Context(), b, f)) != 0 {
			t.Fatal(f)
		}
	}
	fixture(t, sc.Home, name, first+second+first[:11])
	if len(scanAll(t, sc)[0].Messages) != 2 {
		t.Fatal("incomplete line")
	}
	fixture(t, sc.Home, name, first+second+first)
	if len(scanAll(t, sc)[0].Messages) != 3 {
		t.Fatal("append after incomplete line")
	}
	fixture(t, sc.Home, name, second)
	if got := scanAll(t, sc)[0]; len(got.Messages) != 1 || got.Messages[0].User {
		t.Fatal(got)
	}
	if err := Remove(sc.DataDir, a); err != nil {
		t.Fatal(err)
	}
	sc.cache = nil
	if len(scanAll(t, sc)) != 0 {
		t.Fatal("removed session came back")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != second {
		t.Fatal("source modified")
	}
	if b, err := os.ReadFile(removedPath(sc.DataDir)); err != nil || strings.Contains(string(b), "开始") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := sc.Scan(ctx); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestHistorySQLiteAndArchive(t *testing.T) {
	sc := &Scanner{Home: filepath.Join(t.TempDir(), "test #1")}
	for file, schema := range map[string]string{
		"opencode/opencode.db": `create table session(id,title,directory,time_updated); create table message(id,session_id,time_created,data);create table part(id,message_id,data);
 create table session_v2(id,title,directory,time_updated); create table session_message(id,session_id,time_created,seq,type,data);
 insert into session_v2 values('v2','title','/repo',1734000000000);
 insert into session_message values('m2','v2',1,1,'assistant','{"content":[{"type":"text","text":"sample"}]}');
 insert into session values('ses','title','/repo',1734000000000);
 insert into message values('m','ses',0,'{"role":"user"}');insert into part values('p','m','{"type":"text","text":"sample"}');`,
		"goose/sessions/sessions.db": `create table sessions(id,name,working_dir,updated_at);create table messages(id,session_id,role,content_json);
 insert into sessions values('g','title','/repo','2026-12-02 00:00:00');insert into messages values(1,'g','user','[{"type":"text","text":"sample"}]');`,
	} {
		path := fixture(t, sc.Home, ".local/share/"+file, "")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(schema); err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	z, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	fixture(t, sc.Home, ".codex/sessions/rollout-z.jsonl.zst", string(z.EncodeAll([]byte(`{"type":"event_msg","payload":{"type":"user_message","message":"sample"}}`), nil)))
	got := scanAll(t, sc)
	if len(got) != 4 {
		t.Fatal(got)
	}
	for _, s := range got {
		if len(s.Messages) != 1 || s.Messages[0].Text != "sample" || s.Updated.IsZero() {
			t.Fatal(s)
		}
	}
}
func TestHistoryResumeArgs(t *testing.T) {
	for _, id := range []string{"-flag", "$(cmd)", "../foo", "x\ny", ""} {
		if ResumeArgs("claude", id) != nil {
			t.Fatal(id)
		}
	}
	for a, want := range map[string]string{"codex": "codex resume abc", "copilot": "copilot --resume=abc", "opencode": "opencode --session abc", "amp": "amp threads continue abc", "agy": "agy --conversation abc"} {
		if got := strings.Join(ResumeArgs(a, "abc"), " "); got != want {
			t.Fatal(got)
		}
	}
}

func TestHistoryWorkspaceFallback(t *testing.T) {
	sc := &Scanner{Home: t.TempDir()}
	fixture(t, sc.Home, ".cursor/projects/Users-foo-bar/agent-transcripts/c.jsonl", `{"role":"user","content":"<timestamp>yesterday</timestamp>go"}`)
	root := "Library/Application Support/Cursor/User/workspaceStorage/"
	fixture(t, sc.Home, root+"a/workspace.json", `{"folder":"file:///Users/foo/bar"}`)
	got := scanAll(t, sc)
	if len(got) != 1 || got[0].Dir != localDir("/Users/foo/bar") || got[0].Title != "go" {
		t.Fatal(got)
	}
	fixture(t, sc.Home, root+"b/workspace.json", `{"folder":"file:///Users/foo-bar"}`)
	if scanAll(t, sc)[0].Dir != "" {
		t.Fatal("ambiguous slug")
	}
	fixture(t, sc.Home, ".copilot/session-state/c/events.jsonl", `{"type":"session.info","data":{"message":"Folder /repo has been added to trusted folders."}}
{"type":"user.message","data":{"source":"agent-worker","content":"ignore"}}
{"type":"user.message","data":{"content":"question"}}`)
	rows := Search(t.Context(), scanAll(t, sc), Filter{Agent: "copilot"})
	if len(rows) != 1 || rows[0].Session.Title != "question" || rows[0].Session.Dir != localDir("/repo") {
		t.Fatal(rows)
	}
}

// A fork's rollout carries its parent's session_meta (and turns) after its
// own: it stays the fork, also when it is read on from where it was.
func TestHistoryCodexFork(t *testing.T) {
	sc := &Scanner{Home: t.TempDir(), DataDir: t.TempDir()}
	dir := ".codex/sessions/2026/12/16/"
	fixture(t, sc.Home, dir+"rollout-parent.jsonl", `{"type":"session_meta","payload":{"id":"parent","cwd":"/parent"}}
{"type":"event_msg","payload":{"type":"user_message","message":"parent question"}}
`)
	fork := `{"type":"session_meta","payload":{"id":"fork","cwd":"/fork","source":"cli"}}
{"type":"session_meta","payload":{"id":"parent","cwd":"/parent","source":{"subagent":"review"}}}
{"type":"event_msg","payload":{"type":"user_message","message":"parent question"}}
`
	fixture(t, sc.Home, dir+"rollout-fork.jsonl", fork)
	check := func(messages int) (fork Session) {
		t.Helper()
		got := scanAll(t, sc)
		if len(got) != 2 {
			t.Fatalf("%+v", got)
		}
		for _, s := range got {
			if s.Dir != localDir("/"+s.ID) {
				t.Fatalf("%+v", s)
			}
			if s.ID == "fork" {
				fork = s
			}
		}
		if len(fork.Messages) != messages {
			t.Fatalf("%+v", fork)
		}
		return fork
	}
	check(1)
	fixture(t, sc.Home, dir+"rollout-fork.jsonl", fork+`{"type":"session_meta","payload":{"id":"parent","cwd":"/parent"}}
{"type":"event_msg","payload":{"type":"user_message","message":"fork question"}}
`)
	if err := Remove(sc.DataDir, check(2)); err != nil {
		t.Fatal(err)
	}
	if got := scanAll(t, sc); len(got) != 1 || got[0].ID != "parent" {
		t.Fatalf("removing the fork: %+v", got)
	}
}

func sqliteFixture(t *testing.T, home, name, sqlText string) {
	t.Helper()
	db, err := sql.Open("sqlite", fixture(t, home, name, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(sqlText); err != nil {
		t.Fatal(err)
	}
}

// OpenCode 2 keeps version 1's tables beside its own after the import.
func TestHistoryOpenCodeVersions(t *testing.T) {
	sc := &Scanner{Home: t.TempDir(), DataDir: t.TempDir()}
	root := ".local/share/opencode/"
	sqliteFixture(t, sc.Home, root+"opencode.db", `
 create table session(id,parent_id,title,directory,time_created,time_updated,time_archived);
 create table message(id,session_id,time_created,data); create table part(id,message_id,data);
 create table session_v2(id,parent_id,title,directory,time_created,time_updated,time_archived);
 create table session_message(id,session_id,time_created,seq,type,data);
 create table kv(key,value,time_updated);
 insert into kv values('migration.v1-v2','{"phase":"completed"}',1734000001000);
 insert into session values('both',null,'old','/repo',1733000000000,1735000000000,null),
  ('archived2',null,'old','/repo',1733000000000,1735000000000,null),
  ('deleted2',null,'old','/repo',1733000000000,1733000000000,null),
  ('child1','both','old','/repo',1735000000000,1735000000000,null),
  ('archived1',null,'old','/repo',1735000000000,1735000000000,1735000000001),
  ('after',null,'kept','/repo',1735000000000,1735000000000,null);
 insert into session_v2 values('both',null,'new','/repo',1733000000000,1734000000000,null),
  ('archived2',null,'new','/repo',1733000000000,1734000000000,1734000000001),
  ('child2','both','new','/repo',1734000000000,1734000000000,null);
 insert into session_message values('m1','both',1,1,'user','{"text":["第一段","第二段"]}'),
  ('m2','both',2,2,'assistant','{"content":[{"type":"text","text":"答"}]}');`)
	// What the version before the databases left behind.
	for _, id := range []string{"archived2", "child1", "both"} {
		fixture(t, sc.Home, root+"storage/session/p/"+id+".json", `{"id":"`+id+`","title":"stale","time":{"updated":1736000000000}}`)
	}
	fixture(t, sc.Home, root+"storage/session/p/sub.json", `{"id":"sub","title":"stale","parentID":"both"}`)
	fixture(t, sc.Home, root+"storage/session/p/shelved.json", `{"id":"shelved","title":"stale","time":{"archived":1736000000000}}`)
	for range 2 { // read, then from the cache
		got := map[string]Session{}
		rows := scanAll(t, sc)
		for _, s := range rows {
			got[s.ID] = s
		}
		if len(rows) != 2 || got["both"].Agent != "opencode2" || got["both"].Title != "new" || got["after"].Agent != "opencode" {
			t.Fatalf("%+v", rows)
		}
		if want := []Message{{true, "第一段\n第二段"}, {false, "答"}}; !reflect.DeepEqual(got["both"].Messages, want) {
			t.Fatalf("%+v", got["both"].Messages)
		}
		if hits := Search(t.Context(), rows, Filter{Query: "第二段"}); len(hits) != 1 || hits[0].Message != 0 {
			t.Fatal(hits)
		}
	}
	// Removed as version 2's, it does not come back as version 1's.
	if err := Remove(sc.DataDir, Session{Agent: "opencode2", ID: "both"}); err != nil {
		t.Fatal(err)
	}
	if (Session{Agent: "opencode", ID: "both"}).Key() != (Session{Agent: "opencode2", ID: "both"}).Key() {
		t.Fatal("two keys for one conversation")
	}
	if rows := scanAll(t, sc); len(rows) != 1 || rows[0].ID != "after" {
		t.Fatalf("%+v", rows)
	}
}

// A chunk series is named by its folder, which the conversation view reads
// whole; a whole transcript beside it comes first.
func TestHistoryAntigravityPath(t *testing.T) {
	sc := &Scanner{Home: t.TempDir()}
	brain := ".gemini/antigravity-cli/brain/"
	line := `{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"hello"}`
	chunk := fixture(t, sc.Home, brain+"a/.system_generated/logs/chunks/transcript_full/chunk_1.jsonl", line)
	fixture(t, sc.Home, brain+"b/.system_generated/logs/chunks/transcript/chunk_1.jsonl", line)
	whole := fixture(t, sc.Home, brain+"b/.system_generated/logs/transcript.jsonl", line)
	for _, s := range scanAll(t, sc) {
		if want := map[string]string{"a": filepath.Dir(chunk), "b": whole}[s.ID]; s.Path != want || len(s.Messages) != 1 {
			t.Errorf("%+v, want %s", s, want)
		}
	}
}

// A Claude log that later names another folder still belongs to the first
// folder it named.
func TestClaudeKeepsFirstCwd(t *testing.T) {
	sc := &Scanner{Home: t.TempDir()}
	fixture(t, sc.Home, ".claude/projects/p/c.jsonl", `{"type":"user","message":{"content":"hello"}}
{"type":"user","cwd":"/one","message":{"content":"one"}}
{"type":"assistant","cwd":"/two","message":{"content":"two"}}`)
	got := scanAll(t, sc)
	if len(got) != 1 || got[0].Dir != localDir("/one") {
		t.Fatalf("%+v", got)
	}
}
