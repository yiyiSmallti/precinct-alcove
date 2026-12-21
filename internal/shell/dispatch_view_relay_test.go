package shell

import "testing"

func TestBriefRelayedReadsBothMarkers(t *testing.T) {
	for _, marker := range []string{"原话：", "主人说："} {
		text := "计划已确认，开工。\n" + marker + "\n> 入口放在右上角\n> 别挡住搜索框\n最后一段按这个格式"
		if got := briefRelayed(text); got != "入口放在右上角\n别挡住搜索框" {
			t.Fatalf("%s: %q", marker, got)
		}
	}
	if got := briefRelayed("没有转述"); got != "" {
		t.Fatal(got)
	}
}
