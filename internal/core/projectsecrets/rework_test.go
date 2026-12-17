package projectsecrets

import (
	"strings"
	"testing"
)

func TestResolverRedactionShortValuesRespectWordBoundaries(t *testing.T) {
	r := NewResolver(Options{})
	r.Remember("APP_ENV", "test")
	r.Remember("DB_USER", "user")
	got := r.Redact("latest test; login as user, username=user")
	if strings.Contains(got, " l«secret") || !strings.Contains(got, "latest «secret:APP_ENV»") {
		t.Errorf("short value corrupted surrounding word: %q", got)
	}
	if !strings.Contains(got, "username=«secret:DB_USER»") {
		t.Errorf("value after separator not masked: %q", got)
	}
	if strings.Contains(got, "«secret:DB_USER»name") {
		t.Errorf("value inside larger word was masked: %q", got)
	}
	// Long values still match inside paths or tokens.
	r.Remember("LONG_TOKEN", "long-secret-value-1234")
	long := r.Redact("prefixlong-secret-value-1234suffix")
	if strings.Contains(long, "long-secret-value-1234") || !strings.Contains(long, "prefix«secret:LONG_TOKEN»suffix") {
		t.Errorf("long redaction = %q", long)
	}
}

func TestRememberDistinctSkipsShortAndCommonSecretValues(t *testing.T) {
	r := NewResolver(Options{})
	for name, value := range map[string]string{
		"ENV": "test", "PORT": "3000", "FLAG": "true", "MODE": "dev", "TINY": "abc12", "NUM": "123456",
	} {
		r.RememberDistinct(name, value)
	}
	for _, text := range []string{"latest test build on port 3000 with flag true in dev", "true false 3000 123456"} {
		if got := r.Redact(text); got != text {
			t.Errorf("common secret value corrupted text: %q -> %q", text, got)
		}
	}
	r.RememberDistinct("API_TOKEN", "unique-secret-9482")
	if got := r.Redact("token unique-secret-9482"); !strings.Contains(got, "«secret:API_TOKEN»") {
		t.Errorf("distinct secret was not masked: %q", got)
	}
}
