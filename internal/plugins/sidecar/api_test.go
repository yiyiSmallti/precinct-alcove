package sidecar

import (
	"reflect"
	"testing"
)

func TestEnvForOwnerWins(t *testing.T) {
	r := LaunchResult{
		Env: []string{"A=owner", "K=owner", "B=other", "K=other"},
		EnvBy: map[string][]string{
			"owner": {"A=owner", "K=owner"},
			"other": {"B=other", "K=other"},
		},
	}
	got := r.EnvFor("owner")
	want := []string{"B=other", "A=owner", "K=owner"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvFor(owner) = %v, want %v", got, want)
	}
	if got := r.EnvFor(""); !reflect.DeepEqual(got, r.Env) {
		t.Fatalf("EnvFor(\"\") = %v", got)
	}
}

func TestLinkPlugin(t *testing.T) {
	for url, want := range map[string]string{
		"alcove://plugin/@precinct/cloister/join?server=https://a.example.com/x": "@precinct/cloister",
		"alcove://plugin/@precinct/cloister?x=1":                                 "@precinct/cloister",
		"alcove://plugin/daily/open":                                             "daily",
		"alcove://other/x":                                                       "",
		"https://example.com":                                                    "",
	} {
		if got := LinkPlugin(url); got != want {
			t.Errorf("LinkPlugin(%q) = %q, want %q", url, got, want)
		}
	}
}
