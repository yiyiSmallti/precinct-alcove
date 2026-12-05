package diag

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"testing"
)

// INV-DIAG-1（属性测试）：登记的秘密（去空白后 ≥4 字节且两端无空白）无论原样出现，
// 还是以 JSON 转义形式（含引号、反斜杠、<>&、控制字符时）出现在任何位置、出现几次，
// redact 之后都不再出现。
func TestInvRegisteredSecretsNeverSurvive(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	alpha := []byte("abcXYZ0129-_./+=\"\\<>&\t é")
	for i := 0; i < 20000; i++ {
		var secrets [][]byte
		for n := 1 + r.Intn(3); n > 0; n-- {
			s := make([]byte, 4+r.Intn(12))
			for j := range s {
				s[j] = alpha[r.Intn(len(alpha))]
			}
			s = bytes.TrimSpace(s)
			if len(s) < 4 {
				continue
			}
			secrets = append(secrets, s)
		}
		var text bytes.Buffer
		for n := r.Intn(6); n >= 0; n-- {
			text.WriteString([]string{"log line ", "{\"k\":\"", "\n", "\"}", " x=", ""}[r.Intn(6)])
			if len(secrets) > 0 {
				s := secrets[r.Intn(len(secrets))]
				if r.Intn(2) == 0 {
					text.Write(s)
				} else {
					e, _ := json.Marshal(string(s))
					text.Write(e[1 : len(e)-1])
				}
			}
		}
		out := newRedactor(secrets, "").redact(append([]byte(nil), text.Bytes()...))
		for _, s := range secrets {
			e, _ := json.Marshal(string(s))
			if bytes.Contains(out, s) || bytes.Contains(out, e[1:len(e)-1]) {
				t.Fatalf("secret %q survived in %q → %q", s, text.Bytes(), out)
			}
		}
	}
}
