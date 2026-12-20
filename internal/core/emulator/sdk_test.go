package emulator

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestChosenAndroidSDK(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	t.Cleanup(func() { SetAndroidSDK("") })
	make := func(dir, name string) string {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	onPath, root := t.TempDir(), t.TempDir()
	other, mine := make(onPath, "adb"), make(root, "platform-tools/adb")
	t.Setenv("PATH", onPath)
	if got := tool("adb"); got != other {
		t.Fatal(got)
	}
	if ValidAndroidSDK(onPath) || !ValidAndroidSDK(root) {
		t.Fatal("the wrong folder passes for an SDK")
	}
	SetAndroidSDK(root)
	if got := tool("adb"); got != mine {
		t.Fatal(got)
	}
	for _, x := range Tools(Android) {
		if x.Name == "adb" && x.Path != mine {
			t.Fatal(x)
		}
	}
}
