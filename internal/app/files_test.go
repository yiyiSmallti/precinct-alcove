package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
)

func TestFilesSettingsRoundTrip(t *testing.T) {
	want := FilesSettings{ShowHidden: true, DefaultEditor: "mine", Editors: []fileops.ExternalEditor{{ID: "mine", Label: "我的", Command: "my-ed {file}"}}}
	b, err := json.Marshal(Settings{Files: want})
	if err != nil {
		t.Fatal(err)
	}
	var got Settings
	if err := json.Unmarshal(b, &got); err != nil || !reflect.DeepEqual(got.Files, want) {
		t.Errorf("%+v, %v", got.Files, err)
	}
	if b, _ = json.Marshal(Settings{}); strings.Contains(string(b), `"files"`) {
		t.Error("settings without any of it write it")
	}
}
