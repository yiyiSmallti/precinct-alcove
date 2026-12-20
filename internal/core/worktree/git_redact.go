package worktree

import (
	"regexp"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

var (
	gitANSI        = regexp.MustCompile("\x1b" + `\[[0-9;]*m`)
	gitKeyBlock    = regexp.MustCompile(`(?is)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`)
	gitSecretField = regexp.MustCompile(`(?im)([\w.-]*(?:api[ _-]?key|access[ _-]?key|private[ _-]?key|token|secret|passw(?:or)?d|authorization|cookie|credentials?)[\w.-]*["']?[ \t]*[:=][ \t]*).+$`)
	gitSecretValue = regexp.MustCompile(`(?i)(?:\b(?:bearer|basic)[ \t]+[a-z0-9._~+/=-]+|(?:sk-|gh[pousr]_|github_pat_|glpat-|xox[abprs]-|AIza|AKIA|ASIA)[a-z0-9_-]{8,}|eyJ[a-z0-9_-]+\.[a-z0-9_-]+\.[a-z0-9_-]+)`)
)

// RedactGitText handles diff context, additions and removals alike. Keep
// the key name for the reviewer, never the remainder of a credential line.
func RedactGitText(text string) string {
	text = gitANSI.ReplaceAllString(text, "")
	text = gitKeyBlock.ReplaceAllString(text, "[已隐藏私钥]")
	text = gitSecretField.ReplaceAllString(text, "${1}[已隐藏]")
	text = gitSecretValue.ReplaceAllString(text, "[已隐藏]")
	return netproxy.Redact(text)
}

// Drop the whole last line at the byte budget, so a truncated credential
// can't evade detection just because its suffix fell outside the window.
func gitSnippetText(data []byte, truncated bool) string {
	text := strings.ToValidUTF8(string(data), "�")
	if truncated {
		text = text[:strings.LastIndexByte(text, '\n')+1] + "…（已截断）"
	}
	return RedactGitText(text)
}
