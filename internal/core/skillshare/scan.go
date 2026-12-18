package skillshare

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

// Finding is one place that looks like a secret. It never carries the value.
type Finding struct {
	Path string
	Line int // 0 when the file as a whole is meant
	Why  string
}

const (
	whyFile     = "文件名像是密钥或凭据"
	whyKey      = "像是密钥或令牌"
	whyPrivate  = "像是私钥"
	whyURL      = "网址里带着账号密码"
	whyAssigned = "像是写死的密码或令牌"
	whyProject  = "含有项目密钥的值"
	whySample   = "像是示例密钥"

	maxFindings = 50
)

var (
	privateKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`)
	keyShape   = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{16,}|xox[abeprs]-[A-Za-z0-9-]{10,}|(?:AKIA|ASIA)[0-9A-Z]{16}|AIza[A-Za-z0-9_-]{35}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})`)
	userinfo   = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/:@"'<>$]+:[^\s/@"'<>$]+@`)
	assigned   = regexp.MustCompile(`(?i)(?:api[_-]?key|access[_-]?key|token|secret|passwd|password|密码|密钥)["']?\s*[:=：]\s*["']?([A-Za-z0-9+/_.=-]{10,})`)
	secretFile = regexp.MustCompile(`(?i)(?:^id_(?:rsa|dsa|ecdsa|ed25519)$|\.(?:pem|key|p8|p12|pfx|jks|keystore|kdbx)$|^(?:credentials|service-account|secrets?)(?:\.(?:json|ya?ml|toml|env|txt))?$|^\.?env$|\.env$)`)
	sample     = regexp.MustCompile(`(?i)your|example|placeholder|changeme|xxxx|\.\.\.|process\.env|os\.environ|getenv`)
)

// Blocking reports a finding that is a secret by its shape, not only by
// where it stands: a share holding one does not go out.
func (f Finding) Blocking() bool {
	return f.Why == whyKey || f.Why == whyPrivate || f.Why == whyProject
}

// literalSecret reports whether an assigned value looks like a real one: not
// a sample, and of letters and digits both, as generated values are.
func literalSecret(v string) bool {
	return !sample.MatchString(v) && strings.ContainsAny(v, "0123456789") &&
		strings.ContainsFunc(v, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' })
}

// Scan looks for what should not leave this computer in a skill's files.
// redact masks the values of secrets Alcove itself keeps; a line it changes
// holds one.
func Scan(sk Skill, redact func(string) string) []Finding {
	var out []Finding
	for _, f := range sk.Files {
		name := sk.Name + "/" + f.Path
		if secretFile.MatchString(path.Base(f.Path)) {
			out = append(out, Finding{Path: name, Why: whyFile})
		}
		if !f.Text() {
			switch {
			case privateKey.Match(f.Data):
				out = append(out, Finding{Path: name, Why: whyPrivate})
			case keyShape.Match(f.Data):
				out = append(out, Finding{Path: name, Why: whyKey})
			}
		} else {
			for i, raw := range bytes.Split(f.Data, []byte("\n")) {
				if len(out) >= maxFindings {
					return out
				}
				line, why := string(raw), ""
				switch m := assigned.FindStringSubmatch(line); {
				case redact != nil && redact(line) != line:
					why = whyProject
				case privateKey.MatchString(line):
					why = whyPrivate
				case keyShape.MatchString(line):
					why = whyKey
					if sample.MatchString(keyShape.FindString(line)) {
						why = whySample
					}
				case userinfo.MatchString(line):
					why = whyURL
				case m != nil && literalSecret(m[1]):
					why = whyAssigned
				}
				if why != "" {
					out = append(out, Finding{Path: name, Line: i + 1, Why: why})
				}
			}
		}
		if len(out) >= maxFindings {
			return out[:maxFindings]
		}
	}
	return out
}
