package app

import (
	"strings"
)

// envValue reads one KEY=value of a hook's variable list.
func envValue(env []string, key string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// orgCustomEnv translates the owner hook's gateway route into the
// custom-provider variables Index and managed plugin runtimes read
// (SPEC 3.1): the gateway base with /v1, the renewing credentials file,
// the gatehouse header.
func orgCustomEnv(ownerEnv []string, model string) []string {
	base := envValue(ownerEnv, "PRECINCT_GATEWAY_URL")
	if base != "" && !strings.HasSuffix(base, "/v1") {
		base = strings.TrimSuffix(base, "/") + "/v1"
	}
	out := []string{
		"ALCOVE_CUSTOM_BASE_URL=" + base,
		"ALCOVE_CUSTOM_API=openai-completions",
		"ALCOVE_CUSTOM_MODEL=" + model,
		"ALCOVE_CUSTOM_API_KEY=" + envValue(ownerEnv, "PRECINCT_GATEWAY_TOKEN"),
		"ALCOVE_CUSTOM_HEADERS=" + `{"X-Gatehouse-Source":"alcove"}`,
	}
	if f := envValue(ownerEnv, "PRECINCT_CREDENTIALS_FILE"); f != "" {
		out = append(out,
			"ALCOVE_CUSTOM_API_KEY_FILE="+f,
			"ALCOVE_CUSTOM_API_KEY_REF=PRECINCT_GATEWAY_TOKEN",
		)
	}
	return out
}
