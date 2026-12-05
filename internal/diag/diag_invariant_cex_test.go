//go:build invariants_cex

package diag

// 反例测试：go test -tags invariants_cex -run TestCex -v ./internal/diag/

import (
	"bytes"
	"testing"
)

// CEX-DIAG-1：newRedactor（diag.go:170-180）用 TrimSpace 后的长度判断秘密是否够长，
// 却登记未修剪的原值。凭据库里的模型密钥由 credentials.Store.add 原样保存（不修剪，
// credentials.go:200），粘贴时带上的换行/空格就成了秘密的一部分；日志里出现的是不带
// 换行的密钥（HTTP 头、环境变量都会去掉它），于是整把密钥原样进入诊断包。
// 选一个不匹配任何内置模式（sk-/ghp_/AKIA… 与 KEY= 形式）的密钥来演示。
// 不变量：凭据库中的每个秘密都不出现在诊断包里。
func TestCexSecretWithTrailingNewlineLeaks(t *testing.T) {
	stored := []byte("AIzaSyD-inv3nt0ry-k3y-0123456789\n")
	log := []byte(`2026-12-05T10:00:00Z request to https://generativelanguage.googleapis.com/v1beta/models?key=AIzaSyD-inv3nt0ry-k3y-0123456789 failed: 429`)
	out := newRedactor([][]byte{stored}, "").redact(log)
	if bytes.Contains(out, bytes.TrimSpace(stored)) {
		t.Fatalf("stored secret %q; exported log still has it:\n%s", stored, out)
	}
}
