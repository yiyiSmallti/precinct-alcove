package diag

import (
	"strings"
	"testing"
)

func TestRedactPublic(t *testing.T) {
	in := strings.Join([]string{
		"panic: open /Users/xiaolin/My Work/客户 合同.txt: no such file or directory",
		"goroutine 1 [running]:",
		"main.run(0x14000102030)",
		"\t/Users/xiaolin/project/alcove/cmd/alcove/main.go:42 +0x1c",
		"github.com/yiyiSmallti/precinct-alcove/internal/shell.(*Shell).View(0x1)",
		`task "帮我写一封辞职信" failed, 「辞职信」 saved`,
		"key sk-live-ABCDEFGH12345678 and value hunter2-value",
		"fetch https://git.corp.example/secret/repo.git: 403",
		"mail lin@corp.example from 192.168.3.14 and fe80::1c2d:3e4f",
		"session 4f1c9a7e0b7d4f3c9a7e0b7d4f3c9a7e",
		`C:\Users\xiaolin\Desktop\plan.xlsx locked`,
		"device 小林的Mac mini ready at 12:34:56",
		"in /Volumes/Big Disk/novel/ch1.md now",
		"0.1.171 starting",
	}, "\n")
	out, n := RedactPublic(in, PublicOptions{
		Secrets: [][]byte{[]byte("hunter2-value")}, Home: "/Users/xiaolin",
		Projects: []string{"/Volumes/Big Disk/novel"}, Names: []string{"小林的Mac mini", "xiaolin"},
	})
	for _, leak := range []string{"xiaolin", "My Work", "合同", "辞职信", "sk-live", "hunter2", "corp.example", "192.168", "fe80", "4f1c9a7e", "plan.xlsx", "小林", "novel", "ch1.md", "Big Disk"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaked:\n%s", leak, out)
		}
	}
	for _, keep := range []string{"no such file or directory", "goroutine 1 [running]:", "main.go:42 +0x1c", "main.run(0x14000102030)",
		"github.com/yiyiSmallti/precinct-alcove/internal/shell.(*Shell).View(0x1)", "12:34:56", "0.1.171 starting"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q lost:\n%s", keep, out)
		}
	}
	if n < 12 {
		t.Errorf("counted %d", n)
	}
	if again, m := RedactPublic(out, PublicOptions{}); m != 0 || again != out {
		t.Errorf("a second pass changed %d things:\n%s", m, again)
	}
}
