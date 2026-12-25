package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func cardProjectApp(t *testing.T, workspaces string) (*App, bots.Bot, string) {
	t.Helper()
	a := invApp(t)
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.ScratchDir = scratch
	executors := []string{"fake"}
	if workspaces == bots.WorkspaceIsolated {
		executors = []string{"index"}
	}
	b, err := a.Bots.Put(bots.Def{ID: "maker", Name: "小助手", Source: bots.SourceSelf, Home: a.Identity.ID,
		Hands: bots.Hands{Workspaces: workspaces, Executors: executors}}, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, b, scratch
}

func putCard(t *testing.T, a *App, c board.Card) board.Card {
	t.Helper()
	if c.ID == "" {
		c.ID = board.NewID()
	}
	if c.Title == "" {
		c.Title = "标题"
	}
	if c.Assignee == "" {
		c.Assignee = "maker"
	}
	if c.Home == "" {
		c.Home = a.Identity.ID
	}
	if c.State == "" {
		c.State = board.Queued
	}
	if c.Origin == "" {
		c.Origin = "me"
	}
	if c.Device == "" {
		c.Device = "auto"
	}
	if c.Depth == 0 {
		c.Depth = 1
	}
	out, err := a.Board.Put(c)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func cardProjectMessages(t *testing.T, a *App, bot, text string) int {
	t.Helper()
	conv, err := a.Chats.Get(a.Identity.ID, bot)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range conv.Messages {
		if m.Text == text {
			n++
		}
	}
	return n
}

func scratchEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	slices.Sort(out)
	return out
}

// A personal card with no workspace starts in a new project under ScratchDir
// named after the card, at the user's default permission, and its bot says
// so once in the conversation.
func TestCardAutoProjectStartsUnboundCard(t *testing.T) {
	h := startHands(t)
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.ScratchDir = scratch
	b, err := h.Bots.Get("code")
	if err != nil {
		t.Fatal(err)
	}
	b.Hands.Workspaces = "ask"
	b.Hands.Executors = []string{"fake"}
	if _, err = h.Bots.Put(b.Def, ""); err != nil {
		t.Fatal(err)
	}
	c, err := h.createCard(t.Context(), CardInput{Title: "整理发票", Assignee: "code"}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.Claim("claim/"+c.ID, cardJob(c), "test"); err != nil {
		t.Fatal(err)
	}
	if c, err = h.SandboxOpen(t.Context(), "code", c.ID, h.Identity.ID, "", HandNeeds{Executors: []string{"fake"}}); err != nil {
		t.Fatal(err)
	}
	if c.WorkspaceID != "" {
		t.Fatalf("test card already bound to %s", c.WorkspaceID)
	}
	res, err := h.CardTaskStart(t.Context(), "code", c.ID, CardTaskRequest{Executor: "fake", Brief: "做事"})
	if err != nil {
		t.Fatal(err)
	}
	c, err = h.homeCardGet(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.WorkspaceID == "" || c.PendingProjectDir != "" {
		t.Fatalf("card after start: %+v", c)
	}
	w, err := h.Workspaces.Find(c.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "整理发票" || w.Dir != filepath.Join(scratch, "整理发票") || w.OwnerName() != workspace.Personal || w.Isolation != nil {
		t.Fatalf("new project %+v", w)
	}
	// The new project runs at the user's default tier, not a raised one.
	task, ok := h.Tasks.Get(w.ID, res.SessionID)
	if !ok || task.Permission != h.DefaultPermission() {
		t.Fatalf("task permission %q, default %q (found=%v)", task.Permission, h.DefaultPermission(), ok)
	}
	st, err := h.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if p := st.Projects[w.ID].Permission; p != "" {
		t.Fatalf("new project got its own permission %q", p)
	}
	if n := cardProjectMessages(t, h.App, "code", "放在项目「整理发票」里"); n != 1 {
		t.Fatalf("conversation said the project %d times", n)
	}
	if _, err = h.ensureCardWorkspace(t.Context(), "code", c.ID); err != nil {
		t.Fatal(err)
	}
	if n := cardProjectMessages(t, h.App, "code", "放在项目「整理发票」里"); n != 1 {
		t.Fatalf("conversation repeated the project %d times", n)
	}
	if got := scratchEntries(t, scratch); len(got) != 1 || got[0] != "整理发票" {
		t.Fatalf("scratch has %v", got)
	}
	_, _ = h.hostStop(t.Context(), "", c.ID)
}

// The brain's task.start with a card (codecards.go) also binds an unbound
// personal card to a new project before placing its hand and starting.
func TestCardAutoProjectCodeTaskStart(t *testing.T) {
	h := startHands(t)
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.ScratchDir = scratch
	b, err := h.Bots.Get("code")
	if err != nil {
		t.Fatal(err)
	}
	b.Hands.Workspaces, b.Hands.Executors = "ask", []string{"fake"}
	if _, err = h.Bots.Put(b.Def, ""); err != nil {
		t.Fatal(err)
	}
	h.Sidecars.Env = append(h.Sidecars.Env, "ALCOVE_FAKE_BRAIN="+filepath.Join(t.TempDir(), "brain.log"), "GORACE=atexit_sleep_ms=0")
	if err = h.Sidecars.Start(t.Context(), sidecar.Spec{Name: "@test/brain", Version: "1.0.0", Exe: os.Args[0], Dir: t.TempDir(), Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Sidecars.StopAll(context.Background()) })
	c, err := h.createCard(t.Context(), CardInput{Title: "代码任务", Assignee: "code"}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.Claim("claim/"+c.ID, cardJob(c), "test"); err != nil {
		t.Fatal(err)
	}
	res, err := h.cardTaskStart(t.Context(), "@test/brain", sidecar.TaskRequest{ID: "t-code-auto", Bot: "code", CardID: c.ID, Title: "代码任务", Prompt: "做事", Executor: "fake"})
	if err != nil || !res.Accepted || res.WorkspaceID == "" {
		t.Fatalf("start %+v, %v", res, err)
	}
	got, err := h.homeCardGet(c.ID)
	if err != nil || got.WorkspaceID != res.WorkspaceID {
		t.Fatalf("card %+v, %v", got, err)
	}
	if entries := scratchEntries(t, scratch); len(entries) != 1 || entries[0] != "代码任务" {
		t.Fatalf("scratch has %v", entries)
	}
	if n := cardProjectMessages(t, h.App, "code", "放在项目「代码任务」里"); n != 1 {
		t.Fatalf("said %d times", n)
	}
	_, _ = h.hostStop(t.Context(), "", c.ID)
}

func TestCardAutoProjectNames(t *testing.T) {
	a, _, scratch := cardProjectApp(t, "ask")
	for i, want := range []string{"整理发票", "整理发票 2", "整理发票 3"} {
		c := putCard(t, a, board.Card{Title: "整理发票"})
		c, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
		if err != nil {
			t.Fatal(err)
		}
		w, err := a.Workspaces.Find(c.WorkspaceID)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if w.Name != want || filepath.Base(w.Dir) != want || filepath.Dir(w.Dir) != scratch {
			t.Fatalf("%d: workspace %+v, want name %q", i, w, want)
		}
	}
	if got := scratchEntries(t, scratch); !slices.Equal(got, []string{"整理发票", "整理发票 2", "整理发票 3"}) {
		t.Fatalf("scratch has %v", got)
	}
	// A title of dots must not escape ScratchDir.
	c := putCard(t, a, board.Card{Title: ".."})
	c, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Find(c.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(w.Dir) != scratch || w.Name != "新任务" {
		t.Fatalf("dot title escaped: %+v", w)
	}
}

func TestCardAutoProjectBoundBot(t *testing.T) {
	a, _, scratch := cardProjectApp(t, "bound")
	c := putCard(t, a, board.Card{Title: "绑定项目"})
	got, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
	if err != nil || got.WorkspaceID == "" {
		t.Fatalf("bound bot did not get its bound project: %+v %v", got, err)
	}
	w, err := a.Workspaces.Find(got.WorkspaceID)
	if err != nil || w.Name != "绑定项目" || filepath.Dir(w.Dir) != scratch {
		t.Fatalf("workspace %+v %v", w, err)
	}
}

func TestCardAutoProjectLeavesExistingFoldersAlone(t *testing.T) {
	a, _, scratch := cardProjectApp(t, "ask")
	taken := filepath.Join(scratch, "整理发票")
	if err := os.Mkdir(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(taken, "keep.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(scratch, "整理发票 2")
	linked := os.Symlink(target, link) == nil
	want := "整理发票 3"
	if !linked {
		want = "整理发票 2"
	}
	c := putCard(t, a, board.Card{Title: "整理发票"})
	c, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.Workspaces.Find(c.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != want || w.Dir != filepath.Join(scratch, want) {
		t.Fatalf("workspace %+v, want %q", w, want)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "mine" {
		t.Fatalf("existing folder changed: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(target, "keep.txt")); err != nil || string(b) != "outside" {
		t.Fatalf("symlink target changed: %q %v", b, err)
	}
}

func TestCardAutoProjectParentChildShares(t *testing.T) {
	t.Run("creates for the topmost parent", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		root := putCard(t, a, board.Card{Title: "季度报告"})
		mid := putCard(t, a, board.Card{Title: "中间", ParentID: root.ID, Depth: 2})
		leaf := putCard(t, a, board.Card{Title: "子卡片", ParentID: mid.ID, Depth: 3})
		got, err := a.ensureCardWorkspace(t.Context(), "maker", leaf.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.WorkspaceID == "" {
			t.Fatal("leaf stayed unbound")
		}
		for _, id := range []string{root.ID, mid.ID, leaf.ID} {
			c, err := a.homeCardGet(id)
			if err != nil || c.WorkspaceID != got.WorkspaceID || c.PendingProjectDir != "" {
				t.Fatalf("card %s: %+v %v", id, c, err)
			}
		}
		w, err := a.Workspaces.Find(got.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		if w.Name != "季度报告" || w.Dir != filepath.Join(scratch, "季度报告") {
			t.Fatalf("project %+v", w)
		}
		if n := cardProjectMessages(t, a, "maker", "放在项目「季度报告」里"); n != 1 {
			t.Fatalf("said %d times", n)
		}
		if got := scratchEntries(t, scratch); len(got) != 1 {
			t.Fatalf("scratch has %v", got)
		}
		// A sibling binds the same project without another folder or message.
		sib := putCard(t, a, board.Card{Title: "另一个", ParentID: root.ID, Depth: 2})
		if _, err := a.ensureCardWorkspace(t.Context(), "maker", sib.ID); err != nil {
			t.Fatal(err)
		}
		sc, _ := a.homeCardGet(sib.ID)
		if sc.WorkspaceID != got.WorkspaceID {
			t.Fatalf("sibling %q, want %q", sc.WorkspaceID, got.WorkspaceID)
		}
		if got := scratchEntries(t, scratch); len(got) != 1 {
			t.Fatalf("scratch has %v", got)
		}
		if n := cardProjectMessages(t, a, "maker", "放在项目「季度报告」里"); n != 1 {
			t.Fatalf("said %d times", n)
		}
	})
	t.Run("uses the parent project", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		dir := filepath.Join(scratch, "已有项目")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		parentWS, err := a.Workspaces.Create("已有项目", dir)
		if err != nil {
			t.Fatal(err)
		}
		root := putCard(t, a, board.Card{Title: "父卡片", WorkspaceID: parentWS.ID})
		child := putCard(t, a, board.Card{Title: "子卡片", ParentID: root.ID, Depth: 2})
		got, err := a.ensureCardWorkspace(t.Context(), "maker", child.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.WorkspaceID != parentWS.ID {
			t.Fatalf("child bound to %q, want %q", got.WorkspaceID, parentWS.ID)
		}
		if entries := scratchEntries(t, scratch); !slices.Equal(entries, []string{"已有项目"}) {
			t.Fatalf("scratch has %v", entries)
		}
	})
	t.Run("nearest bound parent wins", func(t *testing.T) {
		a, _, _ := cardProjectApp(t, "ask")
		mk := func(name string) *workspace.Workspace {
			w, err := a.Workspaces.Create(name, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			return w
		}
		rootWS, midWS := mk("根项目"), mk("中间项目")
		root := putCard(t, a, board.Card{Title: "根", WorkspaceID: rootWS.ID})
		mid := putCard(t, a, board.Card{Title: "中间", ParentID: root.ID, Depth: 2, WorkspaceID: midWS.ID})
		leaf := putCard(t, a, board.Card{Title: "叶子", ParentID: mid.ID, Depth: 3})
		got, err := a.ensureCardWorkspace(t.Context(), "maker", leaf.ID)
		if err != nil || got.WorkspaceID != midWS.ID {
			t.Fatalf("leaf bound to %q, want immediate parent's %q (%v)", got.WorkspaceID, midWS.ID, err)
		}
	})
}

func TestCardAutoProjectConcurrentCreatesOne(t *testing.T) {
	a, _, scratch := cardProjectApp(t, "ask")
	root := putCard(t, a, board.Card{Title: "并发项目"})
	cards := []board.Card{root}
	for range 4 {
		cards = append(cards, putCard(t, a, board.Card{Title: "子任务", ParentID: root.ID, Depth: 2}))
	}
	start := make(chan struct{})
	type result struct {
		id  string
		err error
	}
	results := make(chan result, len(cards)*2)
	var wg sync.WaitGroup
	for _, c := range cards {
		for range 2 {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				<-start
				got, err := a.ensureCardWorkspace(context.Background(), "maker", id)
				results <- result{got.WorkspaceID, err}
			}(c.ID)
		}
	}
	close(start)
	wg.Wait()
	close(results)
	ids := map[string]bool{}
	for res := range results {
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.id == "" {
			t.Fatal("concurrent call left a card unbound")
		}
		ids[res.id] = true
	}
	if len(ids) != 1 {
		t.Fatalf("created workspaces %v", ids)
	}
	for _, c := range cards {
		got, err := a.homeCardGet(c.ID)
		if err != nil || !ids[got.WorkspaceID] {
			t.Fatalf("card %s: %+v %v", c.ID, got, err)
		}
	}
	all, err := a.Workspaces.All()
	if err != nil || len(all) != 1 {
		t.Fatalf("workspaces %+v %v", all, err)
	}
	if got := scratchEntries(t, scratch); len(got) != 1 || got[0] != "并发项目" {
		t.Fatalf("scratch has %v", got)
	}
	if n := cardProjectMessages(t, a, "maker", "放在项目「并发项目」里"); n != 1 {
		t.Fatalf("said %d times", n)
	}
}

func TestCardAutoProjectRefusals(t *testing.T) {
	t.Run("org project card", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		c := putCard(t, a, board.Card{Title: "组织任务", Project: &board.Project{ProjectID: "p", IssueID: "i", Repo: "org/repo"}})
		if _, err := a.cardTaskStartNow(t.Context(), "maker", c.ID, CardTaskRequest{Executor: "fake", Brief: "x"}); err == nil || !strings.Contains(err.Error(), "没有绑定工作区") {
			t.Fatalf("org card refused with %v", err)
		}
		if got := scratchEntries(t, scratch); len(got) != 0 {
			t.Fatalf("created folders %v", got)
		}
	})
	t.Run("org bot card", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		c := putCard(t, a, board.Card{Title: "组织任务", Assignee: "org:code"})
		if _, err := a.ensureCardWorkspace(t.Context(), "org:code", c.ID); err == nil {
			t.Fatal("org bot card was accepted")
		}
		if got := scratchEntries(t, scratch); len(got) != 0 {
			t.Fatalf("created folders %v", got)
		}
	})
	t.Run("other device cards", func(t *testing.T) {
		for name, change := range map[string]func(*board.Card){
			"home":     func(c *board.Card) { c.Home = "other-device" },
			"fromPeer": func(c *board.Card) { c.FromPeer = true },
			"device":   func(c *board.Card) { c.Device = "other-device" },
			"pending":  func(c *board.Card) { c.Pending = true },
		} {
			a, _, scratch := cardProjectApp(t, "ask")
			c := board.Card{Title: "别处来的"}
			change(&c)
			c = putCard(t, a, c)
			if _, err := a.cardTaskStartNow(t.Context(), "maker", c.ID, CardTaskRequest{Executor: "fake", Brief: "x"}); err == nil || !strings.Contains(err.Error(), "没有绑定工作区") {
				t.Fatalf("%s: refused with %v", name, err)
			}
			if got := scratchEntries(t, scratch); len(got) != 0 {
				t.Fatalf("%s: created folders %v", name, got)
			}
		}
	})
	t.Run("workspaces none", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "none")
		c := putCard(t, a, board.Card{Title: "不碰工作区"})
		if _, err := a.cardTaskStartNow(t.Context(), "maker", c.ID, CardTaskRequest{Executor: "fake", Brief: "x"}); err == nil || !strings.Contains(err.Error(), "没有绑定工作区") {
			t.Fatalf("none bot refused with %v", err)
		}
		if got := scratchEntries(t, scratch); len(got) != 0 {
			t.Fatalf("created folders %v", got)
		}
	})
	t.Run("workspaces isolated", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "isolated")
		c := putCard(t, a, board.Card{Title: "隔离"})
		if _, err := a.cardTaskStartNow(t.Context(), "maker", c.ID, CardTaskRequest{Executor: "fake", Brief: "x"}); err == nil || !strings.Contains(err.Error(), "隔离任务") {
			t.Fatalf("isolated bot refused with %v", err)
		}
		if got := scratchEntries(t, scratch); len(got) != 0 {
			t.Fatalf("created folders %v", got)
		}
	})
	t.Run("policy disables own bots", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		if err := a.Sidecars.Settings.Write(sidecar.PolicyNS, []byte(`{"alcove_bots":{"enabled":false}}`)); err != nil {
			t.Fatal(err)
		}
		c := putCard(t, a, board.Card{Title: "被停用"})
		if _, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID); err == nil || !strings.Contains(err.Error(), "组织策略停用") {
			t.Fatalf("refused with %v", err)
		}
		if got := scratchEntries(t, scratch); len(got) != 0 {
			t.Fatalf("created folders %v", got)
		}
		all, _ := a.Workspaces.All()
		if len(all) != 0 {
			t.Fatalf("left workspaces %+v", all)
		}
	})
	t.Run("policy disables local execution", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		if err := a.Sidecars.Settings.Write(sidecar.PolicyNS, []byte(`{"executors":{"local":{"enabled":false}}}`)); err != nil {
			t.Fatal(err)
		}
		c := putCard(t, a, board.Card{Title: "本机执行关闭"})
		if _, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID); err == nil || !strings.Contains(err.Error(), "本机执行") {
			t.Fatalf("refused with %v", err)
		}
		if got := scratchEntries(t, scratch); len(got) != 0 {
			t.Fatalf("created folders %v", got)
		}
	})
}

func TestCardAutoProjectResumesInterrupted(t *testing.T) {
	t.Run("empty folder without record", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		c := putCard(t, a, board.Card{Title: "报告"})
		dir := filepath.Join(scratch, "报告")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Board.Update(c.ID, func(x *board.Card) error { x.PendingProjectDir = dir; return nil }); err != nil {
			t.Fatal(err)
		}
		got, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
		if err != nil {
			t.Fatal(err)
		}
		w, err := a.Workspaces.Find(got.WorkspaceID)
		if err != nil || w.Dir != dir || w.Name != "报告" || got.PendingProjectDir != "" {
			t.Fatalf("workspace %+v card %+v err %v", w, got, err)
		}
		again, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
		if err != nil || again.WorkspaceID != got.WorkspaceID {
			t.Fatalf("retry moved project: %+v %v", again, err)
		}
		if got := scratchEntries(t, scratch); !slices.Equal(got, []string{"报告"}) {
			t.Fatalf("scratch has %v", got)
		}
		if n := cardProjectMessages(t, a, "maker", "放在项目「报告」里"); n != 1 {
			t.Fatalf("said %d times", n)
		}
	})
	t.Run("folder and record without binding", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		c := putCard(t, a, board.Card{Title: "报告"})
		dir := filepath.Join(scratch, "报告")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		w0, err := a.Workspaces.Create("报告", dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Board.Update(c.ID, func(x *board.Card) error { x.PendingProjectDir = dir; return nil }); err != nil {
			t.Fatal(err)
		}
		got, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.WorkspaceID != w0.ID {
			t.Fatalf("bound %q, want existing %q", got.WorkspaceID, w0.ID)
		}
		all, _ := a.Workspaces.All()
		if len(all) != 1 || len(scratchEntries(t, scratch)) != 1 {
			t.Fatalf("duplicated: workspaces %+v folders %v", all, scratchEntries(t, scratch))
		}
		if n := cardProjectMessages(t, a, "maker", "放在项目「报告」里"); n != 1 {
			t.Fatalf("said %d times", n)
		}
	})
	t.Run("pending folder with content is left alone", func(t *testing.T) {
		a, _, scratch := cardProjectApp(t, "ask")
		c := putCard(t, a, board.Card{Title: "报告"})
		dir := filepath.Join(scratch, "报告")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("user"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Board.Update(c.ID, func(x *board.Card) error { x.PendingProjectDir = dir; return nil }); err != nil {
			t.Fatal(err)
		}
		got, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID)
		if err != nil {
			t.Fatal(err)
		}
		w, err := a.Workspaces.Find(got.WorkspaceID)
		if err != nil || w.Name != "报告 2" {
			t.Fatalf("workspace %+v err %v", w, err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "keep.txt")); err != nil || string(b) != "user" {
			t.Fatalf("existing folder changed: %q %v", b, err)
		}
	})
}

func TestCardAutoProjectFailureLeavesNothing(t *testing.T) {
	a, _, _ := cardProjectApp(t, "ask")
	// A ScratchDir inside Alcove's data directory is refused by the
	// workspace store after the folder is made.
	scratch := filepath.Join(a.Layout.Root, "scratch-projects")
	a.cfg.ScratchDir = scratch
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	c := putCard(t, a, board.Card{Title: "失败项目"})
	if _, err := a.ensureCardWorkspace(t.Context(), "maker", c.ID); err == nil {
		t.Fatal("creation inside the data dir succeeded")
	}
	if got := scratchEntries(t, scratch); len(got) != 0 {
		t.Fatalf("left folders %v", got)
	}
	all, err := a.Workspaces.All()
	if err != nil || len(all) != 0 {
		t.Fatalf("left workspaces %+v %v", all, err)
	}
	got, err := a.homeCardGet(c.ID)
	if err != nil || got.WorkspaceID != "" || got.PendingProjectDir != "" {
		t.Fatalf("card %+v err %v", got, err)
	}
}

func TestCardChangeWorkspace(t *testing.T) {
	a, _, _ := cardProjectApp(t, "ask")
	mk := func(name string) *workspace.Workspace {
		t.Helper()
		w, err := a.Workspaces.Create(name, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	one, two := mk("项目一"), mk("项目二")
	c := putCard(t, a, board.Card{Title: "可换", WorkspaceID: one.ID})
	out, err := a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: c.ID, Action: "workspace", WorkspaceID: two.ID})
	if err != nil || out.WorkspaceID != two.ID {
		t.Fatalf("switch: %+v %v", out, err)
	}
	got, _ := a.homeCardGet(c.ID)
	if got.WorkspaceID != two.ID {
		t.Fatalf("stored workspace %q", got.WorkspaceID)
	}

	running := putCard(t, a, board.Card{Title: "在跑", WorkspaceID: one.ID, State: board.Running, Hand: &board.Hand{Device: a.Identity.ID, State: board.HandOpen, Executors: []board.HandExec{{SessionID: "s1", Executor: "fake"}}}})
	if _, err := a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: running.ID, Action: "workspace", WorkspaceID: two.ID}); err == nil || !strings.Contains(err.Error(), "执行者在跑") {
		t.Fatalf("running card switched with %v", err)
	}
	if got, _ := a.homeCardGet(running.ID); got.WorkspaceID != one.ID {
		t.Fatalf("running card moved to %q", got.WorkspaceID)
	}
	planning := putCard(t, a, board.Card{Title: "进行中", WorkspaceID: one.ID, State: board.Planning})
	if _, err := a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: planning.ID, Action: "workspace", WorkspaceID: two.ID}); err == nil || !strings.Contains(err.Error(), "执行者在跑") {
		t.Fatalf("planning card switched with %v", err)
	}
	done := putCard(t, a, board.Card{Title: "结束", WorkspaceID: one.ID, State: board.Done})
	if _, err := a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: done.ID, Action: "workspace", WorkspaceID: two.ID}); err == nil {
		t.Fatal("terminal card switched")
	}
	org := putCard(t, a, board.Card{Title: "组织", WorkspaceID: one.ID, Project: &board.Project{ProjectID: "p", IssueID: "i", Repo: "org/repo"}})
	if _, err := a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: org.ID, Action: "workspace", WorkspaceID: two.ID}); err == nil || !strings.Contains(err.Error(), "组织") {
		t.Fatalf("org card switched with %v", err)
	}
	orgWS := mk("组织区")
	if err := a.Workspaces.SetOwner(orgWS.ID, "org:cloister"); err != nil {
		t.Fatal(err)
	}
	plain := putCard(t, a, board.Card{Title: "个人", WorkspaceID: one.ID})
	if _, err := a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: plain.ID, Action: "workspace", WorkspaceID: orgWS.ID}); err == nil {
		t.Fatal("personal card moved into an org workspace")
	}
	if _, err := a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: plain.ID, Action: "workspace", WorkspaceID: "missing"}); err == nil {
		t.Fatal("missing workspace accepted")
	}
	// A card whose project is created automatically can be switched afterwards.
	unbound := putCard(t, a, board.Card{Title: "自动"})
	unbound, err = a.ensureCardWorkspace(t.Context(), "maker", unbound.ID)
	if err != nil || unbound.WorkspaceID == "" {
		t.Fatalf("auto project: %+v %v", unbound, err)
	}
	if out, err = a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: unbound.ID, Action: "workspace", WorkspaceID: one.ID}); err != nil || out.WorkspaceID != one.ID {
		t.Fatalf("switch auto project: %+v %v", out, err)
	}
}

// The auto-project path uses the user's default tier, never a raised one.
func TestCardAutoProjectPermissionDefault(t *testing.T) {
	a, _, _ := cardProjectApp(t, "ask")
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultPermission = permission.ReadOnly
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	c := putCard(t, a, board.Card{Title: "只读"})
	c, err = a.ensureCardWorkspace(t.Context(), "maker", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	st2, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if st2.Projects[c.WorkspaceID].Permission != "" {
		t.Fatalf("auto project changed permission: %+v", st2.Projects[c.WorkspaceID])
	}
	tier, why := a.taskPermission("")
	if why != "" || tier != permission.ReadOnly {
		t.Fatalf("default tier %q %q", tier, why)
	}
}
