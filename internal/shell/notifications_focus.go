package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// notificationBundleID is the installed app's id (mygo.json), under which
// macOS lists it in the apps a Focus lets through or silences.
const notificationBundleID = "com.precinct.alcove"

// playNotificationSoundInFocus plays the sound of a delivered notification.
// The system mutes its own sound under a Focus or 专注助手; a sound the app
// plays itself has to ask. 试听 and the test notification play regardless.
func playNotificationSoundInFocus(sound, customPath string, volume int) error {
	if systemFocusSilences() {
		return nil
	}
	return playNotificationSound(sound, customPath, volume)
}

// The stores the macOS Focus daemon keeps; there is no public API for them.
// Every one is {"data":[...]}.
type focusAssertions struct {
	Records []struct {
		Details struct {
			Mode string `json:"assertionDetailsModeIdentifier"`
		} `json:"assertionDetails"`
	} `json:"storeAssertionRecords"`
}

type focusMode struct {
	Configuration struct {
		// 0 allows only listed apps, 1 silences listed apps.
		ListType *int `json:"applicationConfigurationType"`
		// 0 (default) and 1 are off; anything else may silence any app.
		Intelligent int `json:"allowIntelligentManagement"`
	} `json:"configuration"`
}

type focusSecureMode struct {
	Configuration struct {
		Allowed map[string]struct {
			Urgency *int `json:"minimumBreakthroughUrgency"`
		} `json:"allowedApplications"`
		Silenced *[]struct {
			BundleID string `json:"bundleID"`
		} `json:"silencedApplications"`
	} `json:"secureConfiguration"`
}

func readFocusStore[T any](path string) []T {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Data []T `json:"data"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	return doc.Data
}

// macFocusSilences reports whether an active Focus may silence bundleID.
// Without a readable list of active ones (macOS may refuse it to apps
// without full disk access) nothing is silenced; with an active one, the
// sound plays only if every active Focus surely lets the app through.
func macFocusSilences(dir, bundleID string) bool {
	var active []string
	for _, e := range readFocusStore[focusAssertions](filepath.Join(dir, "Assertions.json")) {
		for _, r := range e.Records {
			active = append(active, r.Details.Mode)
		}
	}
	if len(active) == 0 {
		return false
	}
	type modes struct {
		Modes map[string]focusMode `json:"modeConfigurations"`
	}
	type secureModes struct {
		Modes map[string]focusSecureMode `json:"secureModeConfigurations"`
	}
	plain := readFocusStore[modes](filepath.Join(dir, "ModeConfigurations.json"))
	secure := readFocusStore[secureModes](filepath.Join(dir, "ModeConfigurationsSecure.json"))
	for _, id := range active {
		var ms []focusMode
		for _, t := range plain {
			if m, ok := t.Modes[id]; ok {
				ms = append(ms, m)
			}
		}
		var ss []focusSecureMode
		for _, t := range secure {
			if m, ok := t.Modes[id]; ok {
				ss = append(ss, m)
			}
		}
		if !focusLetsThrough(ms, ss, bundleID) {
			return true
		}
	}
	return false
}

// focusLetsThrough needs every definition of the Focus to agree.
func focusLetsThrough(ms []focusMode, ss []focusSecureMode, bundleID string) bool {
	if len(ms) == 0 || len(ss) == 0 || ms[0].Configuration.ListType == nil {
		return false
	}
	list := *ms[0].Configuration.ListType
	for _, m := range ms {
		c := m.Configuration
		if c.ListType == nil || *c.ListType != list || list == 1 && c.Intelligent != 0 && c.Intelligent != 1 {
			return false
		}
	}
	for _, s := range ss {
		switch list {
		case 0:
			const allNotifications = 2
			if u := s.Configuration.Allowed[bundleID].Urgency; u == nil || *u != allNotifications {
				return false
			}
		case 1:
			if s.Configuration.Silenced == nil {
				return false
			}
			for _, app := range *s.Configuration.Silenced {
				if app.BundleID == "" || app.BundleID == bundleID {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
