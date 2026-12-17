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
