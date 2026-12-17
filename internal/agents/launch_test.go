package agents

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Agents Alcove could already install stay so.
func TestCatalogKeepsEarlierAgents(t *testing.T) {
	a, ok := Get("iflow")
	if !ok || !strings.Contains(a.InstallCommand(), "@iflow-ai/iflow-cli") {
		t.Fatal(a)
	}
	if k, _ := Get("kimi"); k.Manager != UV || !k.Windows || !strings.Contains(k.InstallCommand(), "kimi-cli") {
		t.Fatal(k)
	}
}

// Extra arguments go after the subcommand and before the message.
func TestExtraArgsAfterSubcommand(t *testing.T) {
	for id, want := range map[string]string{
		"kiro":   "kiro-cli chat --tui --x",
		"gemini": "gemini --x --prompt-interactive 你好",
	} {
		a, _ := Get(id)
		first := ""
		if a.TakesPrompt() {
			first = "你好"
		}
		l := termsess.Launch{Program: id, Executable: a.Executable(), Argv: a.Argv(first), ArgvHead: a.ArgvHead(first), ExtraArgs: []string{"--x"}}
		if got := strings.Join(l.Args(), " "); got != want {
			t.Errorf("%s: %q", id, got)
		}
	}
	for _, a := range Catalog {
		if head := a.ArgvHead(""); head < 1 || head > len(a.Argv("")) {
			t.Error(a.ID, head, a.Argv(""))
		}
	}
}

func TestACPMinimumVersion(t *testing.T) {
	for _, c := range []struct{ id, version, need string }{
		{"gemini", "0.67.9", "0.68.0"}, {"gemini", "0.68.0", ""}, {"gemini", "", ""},
		{"opencode", "1.18.30", "1.18.31"}, {"opencode", "1.19.0", ""}, {"opencode", "2.0.1", "2.0.14"},
		{"cursor", "2026.10.20", "2026.10.21"}, {"cursor", "2026.11.2", ""}, {"cursor", "2.0.12", "2.0.13"}, {"cursor", "2.1.0", ""},
		{"grok", "0.0.1", ""},
		{"omp", "17.0.4", "17.0.5"}, {"omp", "17.0.5", ""}, {"omp", "17.1.0", ""},
	} {
		a, _ := Get(c.id)
		spec, _ := a.ACP()
		if got := spec.Needs(c.version); got != c.need {
			t.Errorf("%s %s: %q", c.id, c.version, got)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	cmd := filepath.Join(t.TempDir(), "gemini")
	if err := os.WriteFile(cmd, []byte("#!/bin/sh\necho gemini $V\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	inv := Invocation{Command: cmd, Env: append(os.Environ(), "V=0.40.1")}
	if has, need := inv.TooOld(t.Context(), "gemini"); has != "0.40.1" || need != "0.68.0" {
		t.Fatal(has, need)
	}
	omp := filepath.Join(t.TempDir(), "omp")
	if err := os.WriteFile(omp, []byte("#!/bin/sh\necho \"omp 17.0.4\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	inv = Invocation{Command: omp, Env: os.Environ()}
	if has, need := inv.TooOld(t.Context(), "omp"); has != "17.0.4" || need != "17.0.5" {
		t.Fatal(has, need)
	}
}

// Arguments and variables taken out of the settings leave the credential
// store too.
func TestClearedSecretsAreGone(t *testing.T) {
	secrets := &credentials.MemorySecrets{}
	s := Settings{Root: t.TempDir(), Secrets: secrets}
	for _, env := range [][]string{{"TOKEN=one"}, {"TOKEN=two"}, nil} {
		if err := s.Save("gemini", LaunchOptions{Env: env}); err != nil {
			t.Fatal(err)
		}
		n := 0
		for slot := 1; slot <= 2; slot++ {
			b, err := secrets.Get(key("gemini", slot))
			if err == nil {
				n++
				if strings.Contains(string(b), "one") && env != nil && env[0] != "TOKEN=one" {
					t.Error("旧密钥还在")
				}
			} else if !errors.Is(err, credentials.ErrNotFound) {
				t.Fatal(err)
			}
		}
		if n != min(len(env), 1) {
			t.Error(env, "凭据存储里有", n, "份")
		}
	}
	if o, err := s.Load("gemini"); err != nil || len(o.Env) != 0 {
		t.Fatal(err, o)
	}
}
