package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
)

// What a terminal agent's hooks said last reads in the words of every
// surface: an error is 出错, an ended turn 本轮结束; running and waiting are
// told by the session itself.
func TestHookStatusWords(t *testing.T) {
	for state, want := range map[string]struct {
		m    mark
		word string
	}{
		progstatus.Error: {markFail, wordFailed},
		progstatus.Done:  {markDone, "本轮结束"},
	} {
		if m, word, ok := hookStatus(state); !ok || m != want.m || word != want.word {
			t.Error(state, m, word, ok)
		}
	}
	for _, state := range []string{progstatus.Working, progstatus.Blocked, progstatus.Idle, ""} {
		if _, _, ok := hookStatus(state); ok {
			t.Error(state)
		}
	}
	if autoStatusHooks {
		t.Error("测试里会改用户自己的 CLI 配置")
	}
}
