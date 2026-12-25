package screen

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

type stateSink chan string

func (s stateSink) NotifyPeer(id, method string, params any) bool {
	if st, ok := params.(mesh.ScreenStatePush); ok && !st.Running && st.Error == viewerReplaced && st.Permissions.ScreenRecording {
		s <- id
	}
	return true
}

// The viewer that lost the screen is told; one that starts again is not.
func TestReplacedViewerIsTold(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("screens are shared on macOS only")
	}
	for _, c := range []struct {
		next string
		told bool
	}{{"other", true}, {"phone", false}} {
		told := make(stateSink, 1)
		bin := t.TempDir() + "/helper"
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ALCOVE_SCREEN_HELPER", bin)
		m := &Manager{sink: told, viewerID: "phone", streaming: true}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = m.Start(ctx, c.next, 2, mesh.ScreenStartRequest{})
		cancel()
		select {
		case id := <-told:
			if !c.told || id != "phone" {
				t.Fatalf("%s started: told %s", c.next, id)
			}
		case <-time.After(300 * time.Millisecond):
			if c.told {
				t.Fatal("the replaced viewer was not told")
			}
		}
	}
}
