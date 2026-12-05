//go:build invariants_cex && (386 || arm || mips || mipsle)

package crypto

// 反例（仅 32 位平台）：GOARCH=386 go test -tags invariants_cex ./internal/mesh/crypto/ -run TestCex_FrameLength32 -v
// readRawFrame 的长度检查 `int(n) > maxLen` 在 int 为 32 位时把 n ≥ 2^31 变成负数，
// 检查被绕过，随后 make([]byte, n) 申请 2–4 GiB → 进程 panic/OOM。
// 未认证的对端在握手第一帧就能触发（证明见 invariants/proofs/alcove-mesh-app/frame_len.py）。

import (
	"bytes"
	"testing"
)

func TestCex_FrameLength32(t *testing.T) {
	hdr := []byte{0x80, 0x00, 0x00, 0x00}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("length check bypassed on 32-bit int, allocation panicked: %v", r)
		}
	}()
	_, err := readRawFrame(bytes.NewReader(hdr), maxHandshakeFrame)
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("exceeds limit")) {
		t.Fatalf("oversized length 0x80000000 not rejected by limit check: err=%v", err)
	}
}
