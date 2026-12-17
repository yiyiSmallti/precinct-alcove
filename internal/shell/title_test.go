package shell

// 新任务的标题认得出在做什么：开头那些指路的话（路径、链接、命令）不作数，
// 手改过的标题不被覆盖。(queue-friction-fixes 2)

import (
	"strings"
	"testing"
)

// TestTitleFromNamesTheWork: the words that only point at a file, a page or a
// command are no title, and the first sentence that says what to do is.
func TestTitleFromNamesTheWork(t *testing.T) {
	for _, c := range []struct {
		name string
		text string
		want string
		no   string
	}{
		{
			name: "路径",
			text: "按 /Volumes/OpenClawSSD/Projects/precinct/precinct-alcove-uiux/.uiux/queue-grid-snap.md 做：把 dogfood 里 7 个用着不顺的问题修完",
			want: "把 dogfood",
			no:   "/Volumes",
		},
		{
			name: "链接",
			text: "看下 https://github.com/yiyiSmallti/precinct-alcove/pull/244 为什么一直红",
			want: "为什么一直红",
			no:   "https://",
		},
		{
			name: "家目录",
			text: "~/Library/Logs/Alcove 里报错了，看看",
			want: "里报错了",
			no:   "~/Library",
		},
		{
			name: "命令",
			text: "跑 ./internal/shell/ 下的测试，红了再说",
			want: "跑",
			no:   "./internal",
		},
		{
			name: "只有路径",
			text: "/Volumes/OpenClawSSD/Projects/precinct/precinct-alcove",
			want: "precinct-alcove",
		},
		{
			name: "平常的一句",
			text: "把报表汇总成季度报告",
			want: "把报表汇总成季度报告",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := titleFrom(c.text)
			if c.no != "" && strings.Contains(got, c.no) {
				t.Fatalf("title %q holds %q", got, c.no)
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("title %q does not say %q", got, c.want)
			}
		})
	}
}

// TestRenamedTitleStands: a title the user wrote is not replaced by one made
// of the first message.
func TestRenamedTitleStands(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	s.renameTask(v, a, "我自己的名字")
	a.session.Restore(a.session.Snapshot())
	s.mu.Unlock()
	tt.Frame()
	if got := a.meta.Title; got != "我自己的名字" {
		t.Fatalf("the rename did not take: %q", got)
	}
	r := &ev{sid: a.meta.ID}
	r.user(s, "按 /Volumes/OpenClawSSD/x.md 做：把报表汇总一下")
	tt.Frame()
	s.mu.Lock()
	got := a.meta.Title
	s.mu.Unlock()
	if got != "我自己的名字" {
		t.Fatalf("the first message replaced the user's title with %q", got)
	}
}
