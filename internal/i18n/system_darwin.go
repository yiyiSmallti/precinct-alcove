package i18n

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Finder-launched apps often have no LANG. Read the first preferred UI
// language, which can differ from the user's region and date format.
func nativeLanguage() string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return ""
	}
	list := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "("))
	first, _, _ := strings.Cut(list, ",")
	return strings.Trim(first, " \n\r\t\")")
}
