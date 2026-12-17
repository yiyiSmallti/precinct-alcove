package app

import (
	"slices"
	"testing"
)

func TestShouldShowOnboarding(t *testing.T) {
	with := func(o OnboardingSettings) Settings { return Settings{Onboarding: o} }
	for _, tc := range []struct {
		name                   string
		st                     Settings
		projects, creds, tasks int
		want                   bool
	}{
		{"fresh", Settings{}, 0, 0, 0, true},
		{"used before the wizard existed", Settings{}, 1, 0, 0, false},
		{"has a key", Settings{}, 0, 1, 0, false},
		{"has tasks", Settings{}, 0, 0, 3, false},
		{"left halfway", with(OnboardingSettings{Started: true, LastStep: 2}), 1, 1, 0, true},
		{"skipped", with(OnboardingSettings{Started: true, Skipped: true}), 0, 0, 0, false},
		{"done", with(OnboardingSettings{Completed: true}), 0, 0, 0, false},
	} {
		if got := ShouldShowOnboarding(tc.st, tc.projects, tc.creds, tc.tasks); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

func TestSetupGuideFollowsState(t *testing.T) {
	p := EvaluateSetupGuide(SetupGuideInput{})
	if p.DoneCount != 0 || p.AllDone || p.NextStepID != StepChooseExecutor || p.TotalCount != len(p.Steps) {
		t.Fatalf("fresh: %+v", p)
	}
	st := Settings{DefaultRuntime: "index", NotificationsEnabled: BoolPtr(false)}
	st.Onboarding = st.Onboarding.Review(StepCustomizeAppearance).Review(StepCustomizeAppearance)
	if len(st.Onboarding.Reviewed) != 1 {
		t.Fatalf("reviewed twice: %v", st.Onboarding.Reviewed)
	}
	p = EvaluateSetupGuide(SetupGuideInput{Settings: st, CredentialCount: 1})
	if p.DoneCount != 4 || p.NextStepID != StepAddProject {
		t.Fatalf("halfway: %+v", p)
	}
	p = EvaluateSetupGuide(SetupGuideInput{Settings: st, CredentialCount: 1, ProjectCount: 1, TaskCount: 2})
	if !p.AllDone || p.Percent != 100 {
		t.Fatalf("all: %+v", p)
	}
}

func TestContextualTips(t *testing.T) {
	var st TipsSettings
	var ids []string
	for _, tip := range ContextualTips() {
		if len(tip.Steps) == 0 || slices.Contains(ids, tip.ID) {
			t.Fatalf("tip %+v", tip)
		}
		ids = append(ids, tip.ID)
		if got := MatchContextualTip(tip.Scope, st); got == nil || got.ID != tip.ID {
			t.Fatalf("%s is not shown on %s", tip.ID, tip.Scope)
		}
		next := st.WithDismissed(tip.ID)
		if MatchContextualTip(tip.Scope, next) != nil || st.IsDismissed(tip.ID) {
			t.Fatalf("%s: dismissing", tip.ID)
		}
		if MatchContextualTip(tip.Scope, TipsSettings{Disabled: true}) != nil {
			t.Fatalf("%s shows while tips are off", tip.ID)
		}
	}
	if MatchContextualTip("nowhere", st) != nil {
		t.Fatal("a tip for no page")
	}
}
