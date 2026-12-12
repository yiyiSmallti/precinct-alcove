package shell

// 插件页说真话 (queue-r5-states 6)：装了几个就写几个；空状态给按钮，不给一句
// 读不懂的话；插件详情页不再把整个市场（连同它自己的更新卡）再嵌一遍。

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

// TestPluginsPageCountsAndEmptyState: 已安装 is what is installed; with nothing
// at all there is one empty state and one way in (the title bar's), not a card
// per group with a button each.
func TestPluginsPageCountsAndEmptyState(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.plugins = nil
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()

	if tt.HasText("已安装 0 个") {
		t.Fatalf("an empty page still counts nothing; texts: %v", tt.Texts())
	}
	if !tt.HasText("还没有装插件") {
		t.Fatalf("no empty state for the installed list; texts: %v", tt.Texts())
	}
	if !tt.HasText("从文件安装…") {
		t.Fatalf("no way to install from a file; texts: %v", tt.Texts())
	}
	if strings.Count(fmt.Sprint(tt.Texts()), "从文件安装") != strings.Count(fmt.Sprint(tt.Texts()), "从文件安装…") {
		t.Fatalf("the empty state offers an install of its own; texts: %v", tt.Texts())
	}
	if !tt.HasText("还没有插件市场") {
		t.Fatalf("the missing market is not said in the user's words; texts: %v", tt.Texts())
	}

	// One plugin installed: one, on the summary and over the list.
	withPlugin(s)
	s.mu.Lock()
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("已安装 1 个") {
		t.Fatalf("the summary does not count the installed plugin; texts: %v", tt.Texts())
	}
	if tt.HasText("还没有装插件") {
		t.Fatalf("an installed plugin still shows the empty state; texts: %v", tt.Texts())
	}
	// A legacy failed install's record is not an installed plugin.
	s.mu.Lock()
	s.plugins = append(s.plugins, host.Installed{Name: "@precinct/old", Version: "0.0.1", Incomplete: true})
	s.openPlugins()
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("已安装 1 个") {
		t.Fatalf("a failed install is counted as installed; texts: %v", tt.Texts())
	}
}
