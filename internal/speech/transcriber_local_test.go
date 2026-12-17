package speech

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The local recognizer is run with a stand-in command that writes down what
// it was given.
func TestLocalTranscriberRunsWhisper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	root := t.TempDir()
	bin := filepath.Join(t.TempDir(), "whisper-cli")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > args\npwd > dir\nfor a; do [ \"$p\" = -f ] && head -c 4 \"$a\" > riff; p=$a; done\nprintf ' 你好\\n 世界\\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(ModelsDirFor(root), "m.bin")
	os.MkdirAll(filepath.Dir(model), 0o700)
	os.WriteFile(model, []byte("m"), 0o600)
	tr := &LocalTranscriber{ModelPath: model, WhisperBin: bin, SpeechRoot: root}
	got, err := tr.Transcribe(t.Context(), TranscribeRequest{PCM: voicePCM(SampleRate), Language: "auto", Terms: []Term{{Term: "Alcove"}}})
	if err != nil || got != "你好世界" {
		t.Fatalf("got %q, %v", got, err)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "args"))
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	// whisper-cli takes speech for English unless told otherwise.
	if i := slices.Index(args, "-l"); i < 0 || args[i+1] != "auto" {
		t.Errorf("no -l auto in %q", args)
	}
	if !slices.Contains(args, "-ng") {
		t.Errorf("the GPU was not turned off: %q", args)
	}
	if i := slices.Index(args, "-m"); i < 0 || filepath.IsAbs(args[i+1]) {
		t.Errorf("the model's path is not relative: %q", args)
	}
	if !strings.Contains(string(raw), "Alcove") {
		t.Errorf("no vocabulary in %q", args)
	}
	if riff, _ := os.ReadFile(filepath.Join(root, "riff")); string(riff) != "RIFF" {
		t.Errorf("the recording was %q", riff)
	}
	if left, _ := os.ReadDir(filepath.Join(root, "tmp")); len(left) != 0 {
		t.Errorf("the recording was left behind: %v", left)
	}
}

func TestMissingEngineAndModel(t *testing.T) {
	if _, err := FindWhisperBinary(filepath.Join(t.TempDir(), "nope"), ""); err == nil {
		t.Error("a path with nothing at it")
	}
	tr := &LocalTranscriber{ModelPath: filepath.Join(t.TempDir(), "m.bin"), SpeechRoot: t.TempDir()}
	if _, err := tr.Transcribe(t.Context(), TranscribeRequest{PCM: voicePCM(SampleRate)}); err == nil {
		t.Error("a model that is not there")
	}
}
