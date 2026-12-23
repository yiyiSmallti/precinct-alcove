package app

import (
	"net/http"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func TestNextPromptZCode(t *testing.T) {
	a := chatApp(t)
	cr, err := a.Creds.AddZCode("GLM", credentials.ZCodeAuth{Key: "test-short-lived", Expires: time.Now().Add(time.Hour).UnixMilli(), Session: &credentials.ZCodeSession{LoginToken: "test-login", OrgID: "org", ProjectID: "project", APIKeyID: "id"}})
	if err != nil {
		t.Fatal(err)
	}
	st := Settings{DefaultCredential: cr.ID}
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if QuickService(st, []credentials.Credential{*cr}) != "GLM" {
		t.Fatal("ZCode quick service unavailable")
	}
	a.SetSpeechHTTPClient(fakeIssueHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "open.bigmodel.cn" || r.URL.Path != "/api/coding/paas/v4/chat/completions" || r.Header.Get("Authorization") != "Bearer test-short-lived" {
			t.Error("wrong endpoint or credential")
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"请检查一下进度"}}]}`))
	}))
	if got, err := a.NextPrompt(t.Context(), "开始构建", "正在构建"); err != nil || got != "请检查一下进度" {
		t.Fatalf("got %q, %v", got, err)
	}
}
