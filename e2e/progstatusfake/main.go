// Command progstatusfake is a login shell for the OSC 7501 e2e (ADR 0017
// 验收 4): run with -c it hands the command to /bin/sh, as a login shell
// does; run as the shell itself it asks the terminal whether it speaks
// OSC 7501, writes the answer to $FAKE_TERM_DIR/answer, then reports
// working, blocked and done, each once the test creates go-<state> there.
package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	for i, a := range os.Args {
		if a == "-c" && i+1 < len(os.Args) {
			syscall.Exec("/bin/sh", []string{"sh", "-c", os.Args[i+1]}, os.Environ())
		}
	}
	dir := os.Getenv("FAKE_TERM_DIR")
	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	raw.Run()
	os.Stdout.WriteString("\x1b]7501;?\x1b\\")
	answer := make(chan []byte, 1)
	go func() {
		var got []byte
		b := make([]byte, 256)
		for !bytes.HasSuffix(got, []byte("\x1b\\")) {
			n, err := os.Stdin.Read(b)
			if err != nil {
				break
			}
			got = append(got, b[:n]...)
		}
		answer <- got
	}()
	select {
	case got := <-answer:
		os.WriteFile(filepath.Join(dir, "answer"), got, 0o644)
	case <-time.After(5 * time.Second):
		os.WriteFile(filepath.Join(dir, "answer"), []byte("none"), 0o644)
	}
	for _, state := range []string{"working", "blocked", "done"} {
		for {
			if _, err := os.Stat(filepath.Join(dir, "go-"+state)); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		extra := ""
		if state == "blocked" {
			extra = ":kind=permission:msg=" + base64.StdEncoding.EncodeToString([]byte("Apply 3 to add?"))
		}
		fmt.Printf("\x1b]7501;state=%s:app=fake%s\x1b\\", state, extra)
	}
	for {
		time.Sleep(time.Hour) // the test hangs it up
	}
}
