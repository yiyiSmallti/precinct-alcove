package app

import (
	"context"
	"encoding/json"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestChatOptionsSurviveReopen(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := ChatOptions{SteerFollowUps: true, ModEnterSends: true, MarkNew: true, Width: ChatFull, CodeSize: 16, IdleStopMinutes: IdleNever, ShellEnv: ShellEnvSome, ShellEnvNames: []string{"GITHUB_TOKEN"}}
	if err := a.SaveSettings(Settings{Chat: want, Interface: InterfaceOptions{CloseQuits: true}, More: MoreOptions{ComputerOff: true, PublishOff: true}}); err != nil {
		t.Fatal(err)
	}
	// Another device sets the idle limit here and nothing else of these.
	raw, _ := json.Marshal(Settings{Chat: ChatOptions{IdleStopMinutes: 30, ShellEnv: ShellEnvAll, ModelTitles: true}, More: MoreOptions{PairAddress: "203.0.113.5:1"}, Orchestration: Orchestration{Approve: true}})
	if _, err := a.HandleRemoteRequest(t.Context(), mesh.TrustedPeer{DeviceID: "p", Role: mesh.RoleFull}, mesh.MethodSettingsSave, raw); err != nil {
		t.Fatal(err)
	}
	a.Close()
	if a, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	want.IdleStopMinutes = 30
	if got, err := a.Settings(); err != nil || !reflect.DeepEqual(got.Chat, want) || !got.Interface.CloseQuits ||
		!got.More.ComputerOff || !got.More.PublishOff || got.More.PairAddress != "" || got.Orchestration.Approve {
		t.Fatalf("got %+v, want %+v (%v)", got, want, err)
	}
}

func TestChatLaunch(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	t.Setenv("CHAT_HAVE", "mine")
	a.loginEnv.read = func(context.Context) ([]string, error) {
		return []string{"GITHUB_TOKEN=t", "FOO=多\n行", "CHAT_HAVE=shell", "OPENAI_API_KEY=k", "HTTPS_PROXY=http://p", "PATH=/x", "ALCOVE_READ_ONLY=0"}, nil
	}
	launch := func(o ChatOptions, kind, mode, owner string) alrt.LaunchSpec {
		t.Helper()
		if err := a.SaveSettings(Settings{Chat: o}); err != nil {
			t.Fatal(err)
		}
		spec := alrt.LaunchSpec{Kind: kind, Mode: mode, Owner: owner, Env: []string{"OWN=1"}}
		a.chatLaunch(t.Context(), &spec)
		return spec
	}
	for _, x := range []struct {
		o                 ChatOptions
		mode, kind, owner string
		idle              time.Duration
		env               []string
	}{
		{ChatOptions{}, "", alrt.KindIndex, "", 0, []string{"OWN=1"}},
		{ChatOptions{IdleStopMinutes: 60, ShellEnv: ShellEnvAll}, "", alrt.KindIndex, "", time.Hour, []string{"GITHUB_TOKEN=t", "FOO=多\n行", "OWN=1"}},
		{ChatOptions{IdleStopMinutes: IdleNever, ShellEnv: ShellEnvAll}, "native", "codex", "", -1, []string{"GITHUB_TOKEN=t", "FOO=多\n行", "OPENAI_API_KEY=k", "OWN=1"}},
		{ChatOptions{ShellEnv: ShellEnvSome, ShellEnvNames: []string{"GITHUB_TOKEN"}}, "", alrt.KindIndex, "", 0, []string{"GITHUB_TOKEN=t", "OWN=1"}},
		{ChatOptions{ShellEnv: ShellEnvAll}, "", alrt.KindIndex, "org", 0, []string{"OWN=1"}},
	} {
		if got := launch(x.o, x.kind, x.mode, x.owner); got.IdleTimeout != x.idle || runtime.GOOS != "windows" && !slices.Equal(got.Env, x.env) {
			t.Errorf("%+v %s: idle %v env %q", x.o, x.kind, got.IdleTimeout, got.Env)
		}
	}
}

func TestEnvNames(t *testing.T) {
	names, bad := EnvNames("GITHUB_TOKEN, FOO GITHUB_TOKEN 1X A=b")
	if !slices.Equal(names, []string{"GITHUB_TOKEN", "FOO"}) || !slices.Equal(bad, []string{"1X", "A=b"}) {
		t.Fatalf("%q %q", names, bad)
	}
}
