package app

import (
	"os"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

func TestGitRecipeRoundTrip(t *testing.T) {
	a := &App{Layout: paths.Layout{Root: t.TempDir()}}
	old := []byte(`{"other":{"x":2},"branchName":{"future":42}}`)
	if err := os.WriteFile(a.recipePath(), old, 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range GitActions {
		r := GitRecipe{Runtime: "index", Model: "custom", Credential: "test-id", Prompt: action.Label + " {basePrompt} {branch}"}
		if err := a.SaveGitRecipe(action.ID, r); err != nil {
			t.Fatal(err)
		}
		if action == GitActions[0] {
			backup, err := os.ReadFile(a.recipePath() + ".bak")
			if err != nil || string(backup) != string(old) {
				t.Fatal("missing backup")
			}
		}
		got, err := a.GitRecipe(action.ID)
		if err != nil || got != r {
			t.Fatalf("%+v %v", got, err)
		}
		prompt := actionPrompt(action, got, GitInput{Details: "https://name:password@example.invalid/ {branch}"}, map[string]string{"branch": "experiment"})
		if !strings.Contains(prompt, "experiment") || !strings.Contains(prompt, "{branch}") || strings.Contains(prompt, "password") || strings.Contains(prompt, "{basePrompt}") {
			t.Fatal(prompt)
		}
	}
	data, err := os.ReadFile(a.recipePath())
	if err != nil || !strings.Contains(string(data), "future") || !strings.Contains(string(data), "other") {
		t.Fatal("lost unknown settings")
	}
	if err := os.WriteFile(a.recipePath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if a.SaveGitRecipe("branchName", GitRecipe{}) == nil {
		t.Fatal("overwrote invalid settings")
	}
}

func TestGitPRTemplate(t *testing.T) {
	a, err := gitAction("pullRequest")
	if err != nil {
		t.Fatal(err)
	}
	in := GitInput{CurrentTitle: "draft", CurrentBody: "正文 {branch}", LinkedIssue: "42"}
	got := actionPrompt(a, GitRecipe{Prompt: "{currentTitle}\n{currentBody}\n#{linkedIssue}"}, in, map[string]string{"branch": "topic"})
	if !strings.HasSuffix(got, "draft\n正文 {branch}\n#42") {
		t.Fatal(got)
	}
}
