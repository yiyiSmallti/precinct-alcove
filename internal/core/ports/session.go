package ports

import (
	"strings"
	"unicode/utf16"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// sessionEnv names the terminal session in the environment of everything a
// terminal of Alcove's starts.
const sessionEnv = termsess.EnvSession

// sessionFromEnvironment finds the terminal session in a Windows environment
// block: NAME=value entries, each ended by a zero, the block by an empty one.
func sessionFromEnvironment(block []uint16) string {
	for len(block) > 0 {
		end := 0
		for end < len(block) && block[end] != 0 {
			end++
		}
		if end == 0 {
			return ""
		}
		name, value, _ := strings.Cut(string(utf16.Decode(block[:end])), "=")
		if strings.EqualFold(name, sessionEnv) {
			return value
		}
		if end == len(block) {
			return ""
		}
		block = block[end+1:]
	}
	return ""
}
