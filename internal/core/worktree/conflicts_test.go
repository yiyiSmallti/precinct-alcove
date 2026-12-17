package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConflictBlocks(t *testing.T) {
	text := "头\r\n<<<<<<< HEAD\r\n我\r\n||||||| base\r\n旧\r\n=======\r\n对方\r\n>>>>>>> b\r\n中\n<<<<<<<< ours\n========\nb\n>>>>>>>> end"
	b, markers := ConflictBlocks(text)
	if !markers || len(b) != 2 || b[0].Line != 2 || b[0].Base != "旧\r\n" || b[1].Mine != "" || b[1].Theirs != "b\n" {
		t.Fatalf("%+v", b)
	}
	got := text[:b[0].Start] + b[0].Mine + b[0].Theirs + text[b[0].End:b[1].Start] + b[1].Theirs + text[b[1].End:]
	if got != "头\r\n我\r\n对方\r\n中\nb\n" {
		t.Fatalf("%q", got)
	}
	if b, markers := ConflictBlocks("<<<<<<< a\nfoo\n=======\n"); !markers || len(b) > 0 {
		t.Fatal("partial marker lost")
	}
}

func conflictRepo(t *testing.T) (string, func(...string) string, func(string, string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git")
	}
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+k+"_NAME", "tester")
		t.Setenv("GIT_"+k+"_EMAIL", "tester@example.invalid")
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := git(dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-b", "main")
	write("中文 [a]", "base\n")
	write("中文 a", "base\n")
	run("add", "-A")
	run("commit", "-m", "base")
	return dir, run, write
}

func TestConflictOperation(t *testing.T) {
	for _, op := range []string{"merge", "rebase", "cherry-pick"} {
		for _, mode := range []string{"continue", "abort"} {
			t.Run(op+"/"+mode, func(t *testing.T) {
				dir, run, write := conflictRepo(t)
				run("switch", "-c", "other")
				for _, p := range []string{"中文 [a]", "中文 a"} {
					write(p, "other\n")
				}
				run("commit", "-am", "other")
				run("switch", "main")
				for _, p := range []string{"中文 [a]", "中文 a"} {
					write(p, "mine\n")
				}
				run("commit", "-am", "mine")
				prev := run("rev-parse", "HEAD")
				if _, err := git(dir, op, "other"); err == nil {
					t.Fatal("no conflict")
				}
				inspect := func() *ConflictState {
					s, err := InspectConflicts(dir, nil)
					if err != nil {
						t.Fatal(err)
					}
					return s
				}
				s := inspect()
				if s.Operation != op || len(s.Files) != 2 || s.Finish(false) == nil {
					t.Fatalf("%+v", s)
				}
				if mode == "abort" {
					if err := s.Finish(true); err != nil {
						t.Fatal(err)
					}
					if run("rev-parse", "HEAD") != prev || run("status", "--porcelain") != "" || s.Finish(true) == nil {
						t.Fatal("bad abort or stale action")
					}
					return
				}
				for _, p := range []string{"中文 [a]", "中文 a"} {
					f, err := s.Load(p)
					if err != nil {
						t.Fatal(err)
					}
					if s.Resolve(f, f.Text, "") == nil {
						t.Fatal("staged unresolved markers")
					}
					if err := s.Resolve(f, "合并\n", ""); err != nil {
						t.Fatal(err)
					}
					if s.Finish(true) == nil {
						t.Fatal("accepted stale state")
					}
					s = inspect()
				}
				if err := s.Finish(false); err != nil {
					t.Fatal(err)
				}
				if inspect().Operation != "" || run("status", "--porcelain") != "" || run("show", "HEAD:中文 [a]") != "合并" {
					t.Fatal("did not finish")
				}
			})
		}
	}
}

func TestConflictMergeAndStaleEdit(t *testing.T) {
	dir, run, write := conflictRepo(t)
	info, err := Create(dir, t.TempDir(), "case", "alcove/case")
	if err != nil {
		t.Fatal(err)
	}
	write("中文 a", "mine\n")
	run("commit", "-am", "mine")
	if err := os.WriteFile(filepath.Join(info.Path, "中文 a"), []byte("theirs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var ce *ConflictError
	if err := Merge(info, dir, "case"); !errors.As(err, &ce) || !strings.Contains(err.Error(), "中文 a") {
		t.Fatalf("%v", err)
	}
	s, err := InspectConflicts(dir, nil)
	if err != nil || s.Operation != "merge" {
		t.Fatalf("%+v %v", s, err)
	}
	f, err := s.Load("中文 a")
	if err != nil {
		t.Fatal(err)
	}
	write(f.Path, "edited\n")
	if s.Resolve(f, "obsolete", "") == nil {
		t.Fatal("overwrote external edit")
	}
	if err := s.Resolve(ConflictFile{ConflictEntry: ConflictEntry{Path: "../other"}}, "ignore", ""); err == nil {
		t.Fatal("path escape")
	}
	other, err := InspectConflicts(dir, info)
	if err != nil || other.Operation != "" || other.Branch != info.Branch {
		t.Fatalf("%+v %v", other, err)
	}
	if err := s.Finish(true); err != nil {
		t.Fatal(err)
	}
}

func TestGitActionContext(t *testing.T) {
	dir, run, write := conflictRepo(t)
	run("switch", "-c", "feature")
	write("中文 a", "ready\n")
	run("add", "中文 a")
	write("中文 a", "not-staged\n")
	st, err := InspectConflicts(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	v, err := st.ActionContext("commitMessage", "")
	if err != nil || !strings.Contains(v["stagedPatch"], "+ready") || strings.Contains(v["stagedPatch"], "not-staged") {
		t.Fatalf("%+v %v", v, err)
	}
	run("commit", "-m", "first change")
	if _, err := st.ActionContext("pullRequest", "main"); err == nil {
		t.Fatal("accepted stale HEAD")
	}
	st, err = InspectConflicts(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	v, err = st.ActionContext("pullRequest", "main")
	if err != nil || !strings.Contains(v["commitSummary"], "first change") || !strings.Contains(v["patch"], "+ready") || strings.Contains(v["patch"], "not-staged") {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err = st.ActionContext("pullRequest", "--help"); err == nil {
		t.Fatal("accepted bad ref")
	}
	if _, err = st.ActionContext("commitMessage", ""); err == nil {
		t.Fatal("accepted empty index")
	}
}

func TestConflictNonTextAndDeletion(t *testing.T) {
	dir, run, write := conflictRepo(t)
	run("switch", "-c", "other")
	write("中文 a", "\x00other")
	run("--literal-pathspecs", "rm", "--", "中文 [a]")
	run("commit", "-am", "other")
	run("switch", "main")
	write("中文 a", "\x00mine")
	write("中文 [a]", "edit")
	run("commit", "-am", "mine")
	if _, err := git(dir, "merge", "other"); err == nil {
		t.Fatal("missing conflicts")
	}
	for _, p := range []string{"中文 a", "中文 [a]"} {
		st, err := InspectConflicts(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		f, err := st.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if p == "中文 a" && (f.Reason == "" || st.Resolve(f, "edited", "") == nil) {
			t.Fatal("accepted binary edit")
		}
		if err := st.Resolve(f, "", "theirs"); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dir, "中文 a")); err != nil || string(got) != "\x00other" {
		t.Fatal("binary lost")
	}
	if _, err := os.Stat(filepath.Join(dir, "中文 [a]")); !os.IsNotExist(err) {
		t.Fatal("deletion lost")
	}
	st, err := InspectConflicts(dir, nil)
	if err != nil || len(st.Files) > 0 {
		t.Fatal("unresolved paths")
	}
	write("new", "another edit")
	run("add", "new")
	if st.Finish(false) == nil {
		t.Fatal("committed unrelated staged edit")
	}
}
