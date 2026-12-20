package cli

import (
	"context"
	"strings"
	"testing"
)

// task note reads one line and its stage; the session comes from the
// terminal it runs in.
func TestTaskNoteParse(t *testing.T) {
	e, _ := testEnv(t)
	e.Getenv = func(k string) string {
		return map[string]string{EnvSession: "term-1", EnvCommand: "/x/alcove"}[k]
	}
	c, rest := find([]string{"task", "note", "接口改完了，在补测试", "--stage", "测试"})
	if c == nil {
		t.Fatal("no task note")
	}
	call, err := parse(e, c, rest)
	if err != nil {
		t.Fatal(err)
	}
	if call.Command != "task note" || len(call.Args) != 1 || call.Args[0] != "接口改完了，在补测试" || call.Flags["stage"] != "测试" ||
		call.Caller.Session != "term-1" || !call.Caller.Agent {
		t.Fatalf("%+v", call)
	}
	for _, args := range [][]string{{"task", "note"}, {"task", "note", "两个", "词"}, {"task", "note", "好", "--stage"}} {
		e, o := testEnv(t)
		if code := Main(context.Background(), e, append(args, "--json")); code != 2 {
			t.Errorf("%v: exit %d %s", args, code, o.out.String())
		}
	}
	e, o := testEnv(t)
	if code := Main(context.Background(), e, []string{"task", "note", "--help"}); code != 0 || !strings.Contains(o.out.String(), "--stage") || !strings.Contains(o.out.String(), "200 字") {
		t.Fatalf("%d %s", code, o.out.String())
	}
	e, o = testEnv(t)
	if code := Main(context.Background(), e, []string{"orchestration", "worker-deny", "--help"}); code != 0 || !strings.Contains(o.out.String(), "--reason") {
		t.Fatalf("%d %s", code, o.out.String())
	}
}
