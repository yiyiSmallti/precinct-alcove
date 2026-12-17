package runtime

import (
	"strings"
	"testing"
)

func TestProcessStderrRedactsProjectSecrets(t *testing.T) {
	p := &Process{
		Spec:   LaunchSpec{Redact: func(s string) string { return strings.ReplaceAll(s, "sk-runtime-secret", "«secret:API_TOKEN»") }},
		stderr: &tailBuffer{max: 1 << 20},
	}
	_, _ = p.stderr.Write([]byte("launch failed with sk-runtime-secret\n"))
	got := p.Stderr(10)
	if strings.Contains(got, "sk-runtime-secret") || !strings.Contains(got, "«secret:API_TOKEN»") {
		t.Fatalf("Stderr = %q", got)
	}
}
