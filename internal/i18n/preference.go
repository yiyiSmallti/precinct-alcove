package i18n

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// UI preferences belong to this desktop, even while viewing a remote host.
func Load(root string) error {
	var pref struct {
		Language string `json:"language"`
	}
	err := fsutil.ReadJSON(filepath.Join(root, "ui-language.json"), &pref)
	switch pref.Language {
	case "en", "zh", System:
		Set(pref.Language)
	default:
		// Following the system waits until the English catalog covers every
		// page. Until then only a reader who picked a language leaves Chinese.
		Set("zh")
	}
	return err
}

func Save(root, pref string) error {
	if pref != System && pref != "en" && pref != "zh" {
		return errors.New("unsupported UI language")
	}
	path := filepath.Join(root, "ui-language.json")
	fields := map[string]json.RawMessage{}
	old, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(old, &fields); err != nil {
			return err
		}
		if fields == nil {
			return errors.New("invalid UI preferences")
		}
		if err = fsutil.WriteFile(path+".bak", old, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	fields["language"], _ = json.Marshal(pref)
	if err = fsutil.WriteJSON(path, fields, 0600); err != nil {
		return err
	}
	Set(pref)
	return nil
}
