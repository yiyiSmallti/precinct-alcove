//go:build e2e

// Member claims (Charter ADR 0012 design 8, B7): what Cloister signs to say
// which organisation and member a device belongs to. These helpers sign
// claims the way Cloister's access service does (precinct-cloister
// services/access/src/crypto.ts signMemberClaim), so the cross-device steps
// of TestBotsB6 can hand devices claims, forged ones included.
// TestCloisterClaimVector checks Alcove's verifier against a claim the real
// Cloister signed (precinct-cloister e2e/member-claim.ts writes the vector).
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/orgclaim"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// signClaim signs c as Cloister does: mc1.<payload>.<sig>.
func signClaim(priv ed25519.PrivateKey, c orgclaim.Claim) string {
	raw, _ := json.Marshal(c)
	body := base64.RawURLEncoding.EncodeToString(raw)
	return "mc1." + body + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(orgclaim.Domain+body)))
}

// meshPub is dev's mesh public key as claims name it.
func meshPub(dev *app.App) string {
	return base64.StdEncoding.EncodeToString(dev.Mesh.PrivateKey.Public().(ed25519.PublicKey))
}

// claimFor is a claim of org and member user for dev's mesh identity,
// holding from iat for life.
func claimFor(priv ed25519.PrivateKey, dev *app.App, org, user string, iat time.Time, life time.Duration) string {
	return signClaim(priv, orgclaim.Claim{V: 1, Iss: "cloister", OrgID: org, OrgUserID: user, DeviceID: "dev_" + dev.Identity.ID[:8],
		MeshDeviceID: dev.Identity.ID, MeshPublicKey: meshPub(dev), Iat: iat.Unix(), Exp: iat.Add(life).Unix()})
}

// writeClaim puts claim where the cloister plugin keeps it (policy/member).
func writeClaim(t *testing.T, dev *app.App, claim string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"claim": claim})
	if err := dev.Sidecars.Settings.Write(app.MemberNS, raw); err != nil {
		t.Fatal(err)
	}
}

// claimWatch sits in front of a device's remote-request handler and counts,
// once started, the requests from one peer and those carrying an orgClaim.
type claimWatch struct {
	inner           mesh.HostHandler
	from            string
	mu              sync.Mutex
	on              bool
	asks, withClaim int
}

func (w *claimWatch) start() { w.mu.Lock(); w.on = true; w.mu.Unlock() }

func (w *claimWatch) counts() (int, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.asks, w.withClaim
}

func (w *claimWatch) HandleRemoteRequest(ctx context.Context, peer mesh.TrustedPeer, method string, params json.RawMessage) (any, error) {
	if peer.DeviceID == w.from {
		var p struct {
			OrgClaim string `json:"orgClaim"`
		}
		_ = json.Unmarshal(params, &p)
		w.mu.Lock()
		if w.on {
			w.asks++
			if p.OrgClaim != "" {
				w.withClaim++
			}
		}
		w.mu.Unlock()
	}
	return w.inner.HandleRemoteRequest(ctx, peer, method, params)
}

func TestCloisterClaimVector(t *testing.T) {
	path := os.Getenv("ALCOVE_E2E_CLAIM_VECTOR")
	if path == "" {
		path = filepath.Join("testdata", "cloister-member-claim-vector.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Keys    []string       `json:"member_claim_keys"`
		Claim   string         `json:"claim"`
		Payload orgclaim.Claim `json:"payload"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	var keys []ed25519.PublicKey
	for _, k := range v.Keys {
		b, _ := base64.StdEncoding.DecodeString(k)
		keys = append(keys, b)
	}
	r := &report{t: t, title: "成员声明：Alcove 验 Cloister 签的声明（Charter ADR 0012 B7）", file: "cloister-claim-vector.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestCloisterClaimVector$' -count=1 -v`。声明来自 precinct-cloister `npm run e2e:member-claim` 写的 e2e/report/member-claim-vector.json，复制在 e2e/testdata/ 下（或用 ALCOVE_E2E_CLAIM_VECTOR 指别处的）。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	at := time.Unix(v.Payload.Iat, 0)
	c, err := orgclaim.Verify(v.Claim, keys, at)
	if err == nil && c != v.Payload {
		err = fmt.Errorf("verified %+v, Cloister says %+v", c, v.Payload)
	}
	r.step("Cloister 的 e2e（member-claim.ts）签的真声明，用它策略快照里的公钥验过，内容和 Cloister 写的一致", err, fmt.Sprintf("%s / %s / %s", c.OrgID, c.OrgUserID, c.MeshDeviceID))
	_, lateErr := orgclaim.Verify(v.Claim, keys, time.Unix(v.Payload.Exp, 0).Add(orgclaim.Skew+time.Second))
	_, earlyErr := orgclaim.Verify(v.Claim, keys, at.Add(-orgclaim.Skew-time.Second))
	_, otherKeyErr := orgclaim.Verify(v.Claim, []ed25519.PublicKey{make(ed25519.PublicKey, ed25519.PublicKeySize)}, at)
	err = nil
	switch {
	case !errors.Is(lateErr, orgclaim.ErrExpired) || !errors.Is(earlyErr, orgclaim.ErrExpired):
		err = fmt.Errorf("outside its life: %v / %v", lateErr, earlyErr)
	case !errors.Is(otherKeyErr, orgclaim.ErrSignature):
		err = fmt.Errorf("another key: %v", otherKeyErr)
	}
	r.step("同一份声明过期两分钟以后、签发前两分钟以前都不认，换一把公钥也不认", err, fmt.Sprintf("%v · %v", lateErr, otherKeyErr))
}
