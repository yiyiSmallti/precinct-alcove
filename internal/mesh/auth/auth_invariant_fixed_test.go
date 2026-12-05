package auth

// 已修复的反例测试（原 *_invariant_cex_test.go，带 invariants_cex 标签；修复后转为普通测试）。
// 断言的是不变量本身，见 invariants/alcove-mesh-app.md。

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// CEX-A1：AccountKeyFor 用 '|' 拼接且不转义，不是单射：
// (oidc, "https://idp|x", "u") 与 (oidc, "https://idp", "x|u") 得到同一个 AccountKey。
// 期望：不同 (provider, issuer, subject) 三元组 ⇒ 不同 AccountKey。
func TestCex_AccountKeyNotInjective(t *testing.T) {
	a := AccountKeyFor("oidc", "https://idp|x", "u")
	b := AccountKeyFor("oidc", "https://idp", "x|u")
	if a == b {
		t.Fatalf("collision: two different accounts share AccountKey %s", a)
	}
}

// CEX-A2：claimPayload 同样用 '|' 拼接，签名可在“不同声明”之间搬运：
// 对 (issuer="https://idp|x", subject="u") 的签名，原样贴到 (issuer="https://idp", subject="x|u") 上也能验证通过。
func TestCex_ClaimSignatureTransplant(t *testing.T) {
	_, k, _ := ed25519.GenerateKey(nil)
	orig := SignClaim("oidc", "https://idp|x", "u", "", "dev", k)
	forged := orig
	forged.Issuer, forged.Subject = "https://idp", "x|u"
	if err := VerifyClaim(forged, "dev", k.Public().(ed25519.PublicKey)); err == nil {
		t.Fatalf("signature over %q/%q verifies for different claim %q/%q", orig.Issuer, orig.Subject, forged.Issuer, forged.Subject)
	}
}

// CEX-A3：企业微信的 Subject 命名空间（corpID）优先取调用方提供的 ClientID，而不是 IdP 返回的 corpid。
// VerifyClaimOwnership 把声明里自带的 ProofClientID 传进来，于是 A 公司的用户 zhangsan
// 可以声称自己是 "victim-corp/zhangsan"。（VerifyClaimOwnership 目前无调用方，属潜伏缺陷。）
// 期望：Subject 的 corp 前缀来自 IdP 的应答。
func TestCex_WeComCorpFromCaller(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/auth/getuserinfo":
			_, _ = w.Write([]byte(`{"errcode":0,"userid":"zhangsan","corpid":"attacker-corp"}`))
		default:
			_, _ = w.Write([]byte(`{"errcode":0}`))
		}
	}))
	defer srv.Close()
	v, err := VerifyWithToken(context.Background(), LoginRequest{Provider: ProviderWeCom, Issuer: srv.URL, ClientID: "victim-corp", AccessToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Subject != "attacker-corp/zhangsan" {
		t.Fatalf("IdP said corp=attacker-corp but Subject=%q (corp taken from caller)", v.Subject)
	}
}

// CEX-A4：OAuth 回环回调对 state 不符的请求也会终止登录：本机任意网页/进程向
// 127.0.0.1:<port>/callback 发一个错误 state 的请求，正在进行的登录立即失败。
// 期望：state 不符的请求被忽略（只有持正确 state 的回调能影响流程）。
func TestCex_LoopbackCallbackAbortedByForeignRequest(t *testing.T) {
	redirect, wait, cleanup, err := startLoopbackCallback("the-real-state")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	resp, err := http.Get(redirect + "?state=bogus&code=x")
	if err == nil {
		resp.Body.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, werr := wait(ctx)
	if werr != nil && werr != context.DeadlineExceeded {
		t.Fatalf("login aborted by request with wrong state: %v", werr)
	}
}
