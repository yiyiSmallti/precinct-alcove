// Command fakegh stands in for the GitHub CLI in the coding-task e2e. Every
// call is appended to $FAKE_GH_DIR/calls.log as one JSON line (argv and the
// working directory), so the test can show that nothing but pr create and pr
// view was asked for.
//
//	pr create ...       prints the pull request's URL (from $FAKE_GH_DIR/url,
//	                    default https://github.com/acme/greet/pull/1)
//	pr view <url> ...   prints $FAKE_GH_DIR/view.json, which the test rewrites
//	                    to move the pull request's checks and comments along
//	api .../pulls/N/comments  prints $FAKE_GH_DIR/inline.json (default []),
//	                    the inline review comments
//
// Anything else fails, as an unexpected call should.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	dir := os.Getenv("FAKE_GH_DIR")
	if dir == "" {
		fmt.Fprintln(os.Stderr, "fakegh: FAKE_GH_DIR is unset")
		os.Exit(2)
	}
	cwd, _ := os.Getwd()
	line, _ := json.Marshal(map[string]any{"args": os.Args[1:], "cwd": cwd})
	if f, err := os.OpenFile(filepath.Join(dir, "calls.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Write(append(line, '\n'))
		f.Close()
	}
	args := strings.Join(os.Args[1:], " ")
	switch {
	case strings.HasPrefix(args, "pr create "):
		url := "https://github.com/acme/greet/pull/1"
		if b, err := os.ReadFile(filepath.Join(dir, "url")); err == nil {
			url = strings.TrimSpace(string(b))
		}
		fmt.Println("Creating pull request for the branch")
		fmt.Println(url)
	case strings.HasPrefix(args, "pr view "):
		b, err := os.ReadFile(filepath.Join(dir, "view.json"))
		if err != nil {
			fmt.Fprintln(os.Stderr, "fakegh: no view.json yet")
			os.Exit(1)
		}
		os.Stdout.Write(b)
	case strings.HasPrefix(args, "api ") && strings.HasSuffix(args, "/comments") && strings.Contains(args, "/pulls/"):
		b, err := os.ReadFile(filepath.Join(dir, "inline.json"))
		if err != nil {
			b = []byte("[]")
		}
		os.Stdout.Write(b)
	default:
		fmt.Fprintf(os.Stderr, "fakegh: unexpected call: %s\n", args)
		os.Exit(1)
	}
}
