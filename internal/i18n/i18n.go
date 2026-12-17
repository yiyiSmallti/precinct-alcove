// Package i18n localizes Alcove's UI. The Simplified Chinese source is the key
// and the final fallback. Never pass prompts or user content as keys.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

//go:embed locales/*.json
var resources embed.FS

const System = "system"

type locale struct {
	preference, language string
	words                map[string]string
}

var current atomic.Pointer[locale]

func init() { Set("zh") }

func Language() string   { return current.Load().language }
func Preference() string { return current.Load().preference }

// Resolve accepts BCP 47 and platform locale names. Only offer complete
// catalogs. Reserved locales use the source until translations are ready.
func Resolve(tag string) string {
	base, _, _ := strings.Cut(strings.TrimSpace(tag), "@")
	base, _, _ = strings.Cut(base, ".")
	lang, _, _ := strings.Cut(strings.ReplaceAll(base, "_", "-"), "-")
	if strings.EqualFold(lang, "en") {
		return "en"
	}
	return "zh"
}

func systemLanguage() string {
	if tag := nativeLanguage(); tag != "" {
		return Resolve(tag)
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(key); v != "" {
			return Resolve(v)
		}
	}
	return "zh"
}

// Set publishes an immutable snapshot for the window and notification workers.
func Set(pref string) {
	lang := Resolve(pref)
	if pref == "" || pref == System {
		pref = System
		lang = systemLanguage()
	}
	l := &locale{preference: pref, language: lang}
	if lang != "zh" {
		data, err := resources.ReadFile("locales/" + lang + ".json")
		if err != nil || json.Unmarshal(data, &l.words) != nil {
			l.language = "zh"
			l.words = nil
		}
	}
	current.Store(l)
}

func T(source string) string {
	if v := current.Load().words[source]; v != "" {
		return v
	}
	return source
}

// As translates a source that has more than one meaning: sense, an English
// word, tells them apart in a catalog as "source##sense".
func As(source, sense string) string {
	if v := current.Load().words[source+"##"+sense]; v != "" {
		return v
	}
	return T(source)
}

// N formats an integer count followed by any additional fmt arguments.
// Chinese uses one invariant form. English distinguishes one from other.
func N(source string, count int, args ...any) string {
	l := current.Load()
	format := source
	if l.language == "en" {
		suffix := "_other"
		if count == 1 || count == -1 {
			suffix = "_one"
		}
		if v := l.words[source+suffix]; v != "" {
			format = v
		}
	}
	return fmt.Sprintf(format, append([]any{count}, args...)...)
}
