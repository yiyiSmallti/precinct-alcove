package speech

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain also stands in for whisper-server: it notes each start and each
// request, and answers with what it was asked.
func TestMain(m *testing.M) {
	log := os.Getenv("ALCOVE_FAKE_WHISPER_SERVER")
	if log == "" {
		os.Exit(m.Run())
	}
	note := func(s string) {
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, s)
		f.Close()
	}
	note("start")
	http.HandleFunc("/inference", func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("file")
		head := make([]byte, 4)
		if err == nil {
			f.Read(head)
		}
		note(string(head) + " " + r.FormValue("language"))
		fmt.Fprint(w, " 常驻\n 识别\n")
	})
	i := slices.Index(os.Args, "--port")
	http.ListenAndServe("127.0.0.1:"+os.Args[i+1], nil)
	os.Exit(1)
}

func TestModelStaysLoaded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	t.Cleanup(UnloadModel)
	root, bins := t.TempDir(), t.TempDir()
	log := filepath.Join(t.TempDir(), "log")
	write := func(name, body string) string {
		p := filepath.Join(bins, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	bin := write("whisper-cli", "echo 每次加载\n")
	if WhisperServer(bin) != "" {
		t.Fatal("found a server that is not there")
	}
	self, _ := os.Executable()
	write("whisper-server", fmt.Sprintf("ALCOVE_FAKE_WHISPER_SERVER='%s' exec '%s' \"$@\"\n", log, self))
	model := filepath.Join(ModelsDirFor(root), "m.bin")
	os.MkdirAll(filepath.Dir(model), 0o700)
	os.WriteFile(model, []byte("m"), 0o600)
	say := func(keep time.Duration) string {
		t.Helper()
		got, err := (&LocalTranscriber{ModelPath: model, WhisperBin: bin, SpeechRoot: root, Keep: keep}).
			Transcribe(t.Context(), TranscribeRequest{PCM: voicePCM(SampleRate), Language: "zh"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	lines := func() []string {
		raw, _ := os.ReadFile(log)
		return strings.Fields(strings.ReplaceAll(string(raw), " ", "_"))
	}
	if got := say(0); got != "每次加载" || len(lines()) != 0 {
		t.Fatal("kept without being asked:", got, lines())
	}
	for range 2 {
		if got := say(time.Minute); got != "常驻识别" {
			t.Fatal(got)
		}
	}
	if got := lines(); !slices.Equal(got, []string{"start", "RIFF_zh", "RIFF_zh"}) {
		t.Fatal("loaded again:", got)
	}
	// Unused for its time, it goes; the next recording loads it again.
	say(10 * time.Millisecond)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		resident.mu.Lock()
		gone := resident.run == nil
		resident.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(end) {
			t.Fatal("never unloaded")
		}
	}
	say(-1)
	if got := lines(); got[len(got)-2] != "start" {
		t.Fatal(got)
	}
	UnloadModel()
	// A server that does not start leaves the command.
	write("whisper-server", "exit 1\n")
	if got := say(time.Minute); got != "每次加载" {
		t.Fatal(got)
	}
}
