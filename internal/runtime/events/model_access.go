package events

import (
	"regexp"
	"strings"
)

// ModelAccess distinguishes local model selection from a service refusing
// access. Both can be reported as 403, even with a working key.
type ModelAccess uint8

const (
	AccessUnknown ModelAccess = iota
	ModelNotSelected
	AccessDenied
	KeyRejected
)

var (
	untickedModel = regexp.MustCompile(`(?i)\bmodel ([a-z0-9._:/+-]+) is not one of the models ticked for\b`)
	accessStatus  = regexp.MustCompile(`\b(401|403)\b`)
)

// ClassifyModelAccess is shared by turn notices (including plugin sessions)
// and cards, which may also be reading an older notice's original error.
func ClassifyModelAccess(raw string) (ModelAccess, string) {
	if match := untickedModel.FindStringSubmatch(raw); match != nil {
		return ModelNotSelected, match[1]
	}
	low := strings.ToLower(raw)
	if strings.Contains(low, "invalid api key") || strings.Contains(low, "invalid_api_key") || strings.Contains(low, "incorrect api key") {
		return KeyRejected, ""
	}
	switch accessStatus.FindString(raw) {
	case "403":
		return AccessDenied, ""
	case "401":
		return KeyRejected, ""
	}
	switch {
	case strings.Contains(low, "permission_denied"), strings.Contains(low, "permission_error"), strings.Contains(low, "does not have access to model"):
		return AccessDenied, ""
	case strings.Contains(low, "unauthorized"), strings.Contains(low, "authentication"):
		return KeyRejected, ""
	}
	return AccessUnknown, ""
}
