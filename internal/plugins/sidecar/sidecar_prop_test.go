package sidecar

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// namespace draws plugin setting namespaces: package names with scope and
// sub-keys, some of them long.
func namespace() *rapid.Generator[string] {
	seg := rapid.SampledFrom([]string{"@precinct", "cloister", "daily", "policy", "a", "x.y", "长名字", "sub"})
	return rapid.Custom(func(t *rapid.T) string {
		parts := rapid.SliceOfN(seg, 1, 4).Draw(t, "parts")
		ns := strings.Join(parts, "/")
		if rapid.Bool().Draw(t, "long") {
			ns += "/" + strings.Repeat("k", rapid.IntRange(100, 400).Draw(t, "n"))
		}
		return ns
	})
}

// TestProp_SettingsPerNamespace: every namespace, however long, is stored in
// its own file and reads back what was written. Covers 0ef51d6 (the file
// name was the hex of the namespace, past 255 bytes for a long one, so the
// write failed).
func TestProp_SettingsPerNamespace(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(root, "s")
		if err != nil {
			t.Fatal(err)
		}
		s := &Settings{Dir: dir}
		nss := rapid.SliceOfNDistinct(namespace(), 1, 5, rapid.ID[string]).Draw(t, "nss")
		for i, ns := range nss {
			if err := s.Write(ns, json.RawMessage(strconv.Itoa(i))); err != nil {
				t.Fatalf("write %q (%d bytes): %v", ns, len(ns), err)
			}
		}
		for i, ns := range nss {
			got, err := s.Read(ns)
			if err != nil || string(got) != strconv.Itoa(i) {
				t.Fatalf("read %q = %s, %v", ns, got, err)
			}
		}
	})
}

// TestProp_CheckEnvRejectsReserved: a plugin (launch hook, runtime.ensure,
// session env) may set any ordinary variable, but never one whose name is
// reserved in any capitalisation (Windows names ignore case), nor a name or
// value carrying NUL or a name carrying '='. Covers d33d73b (only the exact
// upper-case spelling was refused) and 7ad5647 (NUL went through).
func TestProp_CheckEnvRejectsReserved(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.SampledFrom([]string{"ALCOVE_BRIDGE_TOKEN", "alcove_bridge_endpoint", "Alcove_X", "DSH_HOME", "dsh_home", "Dsh_Home_2", "PRECINCT_GATEWAY_URL", "MY_VAR", "path", "A"}).Draw(t, "name")
		value := rapid.SampledFrom([]string{"v", "", "x\x00y", "http://h:1"}).Draw(t, "value")
		if rapid.IntRange(0, 5).Draw(t, "badName") == 0 {
			name += rapid.SampledFrom([]string{"=", "\x00"}).Draw(t, "bad")
		}
		env := map[string]string{"OK_VAR": "1", name: value}
		got, err := checkEnv(env)
		u := strings.ToUpper(name)
		reserved := strings.HasPrefix(u, "ALCOVE_") || strings.HasPrefix(u, "DSH_HOME")
		invalid := strings.ContainsAny(name, "=\x00") || strings.Contains(value, "\x00")
		if reserved || invalid {
			if err == nil {
				t.Fatalf("checkEnv accepted %q=%q: %q", name, value, got)
			}
			return
		}
		if err != nil {
			t.Fatalf("checkEnv refused %q=%q: %v", name, value, err)
		}
	})
}

// TestProp_PolicyNamespace: a plugin reads and writes its own namespaces,
// never another plugin's, and writes the policy namespace (or below it) only
// with policy_write, whatever its own name is, a package named "policy"
// included. Covers d33d73b (own-namespace was checked first, so a plugin
// named "policy" wrote policy without the capability).
func TestProp_PolicyNamespace(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.SampledFrom([]string{"policy", "policy-x", "@acme/policy", "daily", "cloister"}).Draw(t, "name")
		capable := rapid.Bool().Draw(t, "policy_write")
		p := &plugin{name: name, caps: map[string]bool{"policy_write": capable}}
		ns := rapid.SampledFrom([]string{"policy", "policy/rules", "policy-x", "policy-x/a", "daily", "daily/a", "@acme/policy", "@acme/policy/k", "cloister", "other"}).Draw(t, "ns")
		write := rapid.Bool().Draw(t, "write")
		var want bool
		if ns == PolicyNS || strings.HasPrefix(ns, PolicyNS+"/") {
			want = !write || capable
		} else {
			want = ns == name || strings.HasPrefix(ns, name+"/")
		}
		if got := p.mayUse(ns, write) == nil; got != want {
			t.Fatalf("plugin %q (policy_write %v) mayUse(%q, write %v) = %v, want %v", name, capable, ns, write, got, want)
		}
	})
}

// TestProp_CrashOnlyForCurrentGeneration: a crash report for a sidecar
// generation that was stopped or restarted meanwhile (here: while crashed()
// cleans up) never sets Backoff or Crashed over the newer state, and a crash
// of the current generation always does. Covers 7ad5647.
func TestProp_CrashOnlyForCurrentGeneration(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := &Manager{MaxCrashes: rapid.IntRange(1, 3).Draw(t, "max"), Backoff: 1 << 40}
		p := &plugin{m: m, name: "p", generation: rapid.IntRange(0, 5).Draw(t, "gen"), state: Running}
		gen := p.generation
		priorCrashes := rapid.IntRange(0, 3).Draw(t, "prior")
		for i := 0; i < priorCrashes; i++ {
			p.crashes = append(p.crashes, time.Now())
		}
		interfere := rapid.SampledFrom([]string{"none", "stop", "restart"}).Draw(t, "interfere")
		var after State
		m.Services.UnregisterRuntime = func(string, string) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			switch interfere {
			case "stop":
				p.stopping, p.state = true, Stopped
				p.generation++
			case "restart":
				p.state = Starting
				p.generation++
			}
			after = p.state
			return nil
		}
		p.crashed(gen, errors.New("exit status 1"))
		p.mu.Lock()
		got := p.state
		p.mu.Unlock()
		if interfere != "none" {
			if got != after {
				t.Fatalf("crash of stale generation %d after %s set %s over %s", gen, interfere, got, after)
			}
			return
		}
		want := Backoff
		if priorCrashes+1 >= m.MaxCrashes {
			want = Crashed
		}
		if got != want {
			t.Fatalf("crash %d/%d of current generation: state %s, want %s", priorCrashes+1, m.MaxCrashes, got, want)
		}
	})
}
