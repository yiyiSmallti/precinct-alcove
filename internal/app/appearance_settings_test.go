package app

import (
	"reflect"
	"testing"

	coretheme "github.com/yiyiSmallti/precinct-alcove/internal/core/theme"
)

func TestAppearanceSettingsPersist(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	def := coretheme.Builtins()[1]
	th, err := coretheme.Prepare(def, def.Name)
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{
		Appearance: Appearance{
			Mode: "dark", Accent: "#5A3F8E", CodeFont: "SF Mono", Zoom: 1.1,
			LightTheme:       "xuanzhi",
			DarkTheme:        th.ID,
			EditorLightTheme: "shiqing",
			EditorDarkTheme:  th.ID,
			UIFont:           "PingFang SC",
			ChatFont:         "Songti SC",
			EditorFont:       "Fira Code",
			ChatFontSize:     17,
			ChatLineHeight:   1.75,
			Density:          "compact",
			WindowMaterial:   "off",
			ReduceMotion:     true,
		},
		CustomThemes: []coretheme.ThemeDef{th},
	}
	if err := a.SaveSettings(want); err != nil {
		t.Fatal(err)
	}
	got, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Appearance, want.Appearance) {
		t.Fatalf("appearance round trip = %+v, want %+v", got.Appearance, want.Appearance)
	}
	if len(got.CustomThemes) != 1 || !reflect.DeepEqual(got.CustomThemes[0], th) {
		t.Fatalf("custom themes round trip = %+v, want %+v", got.CustomThemes, th)
	}
	if err := coretheme.Validate(got.CustomThemes[0]); err != nil {
		t.Fatalf("persisted theme is invalid: %v", err)
	}
}
