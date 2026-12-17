package artifacts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

type testHTTPDoer func(*http.Request) (*http.Response, error)

func (f testHTTPDoer) Do(r *http.Request) (*http.Response, error) { return f(r) }

func testResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
		Request:    r,
	}
}

func newArtifactStore(t *testing.T) (*Store, *credentials.MemorySecrets, *time.Time) {
	t.Helper()
	secrets := &credentials.MemorySecrets{}
	store := NewStore(t.TempDir(), secrets)
	now := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	store.Now = func() time.Time { return now }
	return store, secrets, &now
}

func addArtifact(t *testing.T, store *Store, ws, key, title, kind, lang, content string) Artifact {
	t.Helper()
	a, _, err := store.Add(AddInput{
		WorkspaceID: ws, TaskID: "chat-1", SourceKey: key, Title: title,
		Kind: kind, Language: lang, OriginalFileName: "file-" + key + ".html", Content: []byte(content),
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestStoreVersionsDedupAndReadOldKinds(t *testing.T) {
	store, _, now := newArtifactStore(t)
	a, changed, err := store.Add(AddInput{WorkspaceID: "ws1", TaskID: "t1", SourceKey: "k1", Title: "报告", Kind: KindHTML, Content: []byte("<p>v1</p>")})
	if err != nil || !changed || len(a.Versions) != 1 || a.Versions[0].Number != 1 {
		t.Fatalf("first add = %+v changed=%v err=%v", a, changed, err)
	}
	// Same content and title is deduplicated and changes nothing.
	again, changed, err := store.Add(AddInput{WorkspaceID: "ws1", TaskID: "t1", SourceKey: "k1", Title: "报告", Kind: KindHTML, Content: []byte("<p>v1</p>")})
	if err != nil || changed || len(again.Versions) != 1 {
		t.Fatalf("same content: changed=%v versions=%d err=%v", changed, len(again.Versions), err)
	}
	// Same content with a new title updates metadata without a new version.
	*now = now.Add(time.Minute)
	again, changed, err = store.Add(AddInput{WorkspaceID: "ws1", TaskID: "t1", SourceKey: "k1", Title: "新标题", Kind: KindHTML, Content: []byte("<p>v1</p>")})
	if err != nil || !changed || len(again.Versions) != 1 {
		t.Fatalf("same content: changed=%v versions=%d err=%v", changed, len(again.Versions), err)
	}
	if again.Title != "新标题" {
		t.Errorf("title not updated: %q", again.Title)
	}
	// Changed content appends a version, even if the kind changes.
	*now = now.Add(time.Minute)
	a2, changed, err := store.Add(AddInput{WorkspaceID: "ws1", TaskID: "t1", SourceKey: "k1", Title: "报告", Kind: KindMarkdown, Content: []byte("# v2")})
	if err != nil || !changed || len(a2.Versions) != 2 || a2.Versions[1].Number != 2 {
		t.Fatalf("second add = %+v changed=%v err=%v", a2, changed, err)
	}
	v1, err := store.VersionContent(a2, 1)
	if err != nil || string(v1) != "<p>v1</p>" {
		t.Errorf("v1 content = %q, err = %v", v1, err)
	}
	v2, err := store.VersionContent(a2, 2)
	if err != nil || string(v2) != "# v2" {
		t.Errorf("v2 content = %q, err = %v", v2, err)
	}
	// Another workspace with the same source key is a separate artifact.
	other := addArtifact(t, store, "ws2", "k1", "另一份", KindHTML, "", "<p>v1</p>")
	if other.ID == a.ID || len(other.Versions) != 1 {
		t.Errorf("other workspace artifact = %+v", other)
	}
	// An empty source key hashes the content.
	hashed, _, err := store.Add(AddInput{WorkspaceID: "ws1", Title: "h", Kind: KindHTML, Content: []byte("same")})
	if err != nil || !strings.HasPrefix(hashed.SourceKey, "sha256:") {
		t.Errorf("hashed source key = %q err=%v", hashed.SourceKey, err)
	}
	_, changed, _ = store.Add(AddInput{WorkspaceID: "ws1", Title: "h", Kind: KindHTML, Content: []byte("same")})
	if changed {
		t.Error("content-hash source key should dedupe identical content")
	}
	// Reject empty and oversized content and unknown kinds.
	if _, _, err := store.Add(AddInput{WorkspaceID: "ws1", Kind: KindHTML}); err == nil {
		t.Error("empty content should fail")
	}
	if _, _, err := store.Add(AddInput{WorkspaceID: "ws1", Kind: KindHTML, Content: bytes.Repeat([]byte("a"), MaxContentBytes+1)}); err == nil {
		t.Error("oversized content should fail")
	}
	if _, _, err := store.Add(AddInput{WorkspaceID: "ws1", Kind: "pdf", Content: []byte("x")}); err == nil {
		t.Error("unknown kind should fail")
	}
}

func TestStoreListDeleteAndPreviewFile(t *testing.T) {
	store, _, now := newArtifactStore(t)
	a1 := addArtifact(t, store, "ws1", "k1", "一", KindHTML, "", "<p>one</p>")
	*now = now.Add(time.Minute)
	a2 := addArtifact(t, store, "ws1", "k2", "二", KindMarkdown, "", "# two")
	list, err := store.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v err=%v", list, err)
	}
	if list[0].ID != a2.ID || list[1].ID != a1.ID {
		t.Errorf("List should be newest first: %s, %s", list[0].ID, list[1].ID)
	}
	path, err := store.EnsurePreviewFile(a2.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "<h1>two</h1>") {
		t.Errorf("preview file %q = %s, err=%v", path, raw, err)
	}
	if err := store.Delete(a2.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get(a2.ID); ok {
		t.Error("artifact still present after Delete")
	}
	if _, err := os.Stat(filepath.Join(store.Dir, "files", a2.ID)); !os.IsNotExist(err) {
		t.Errorf("artifact files still exist: %v", err)
	}
	if err := store.Delete(a2.ID); err == nil {
		t.Error("deleting a missing artifact should fail")
	}
}

func TestPreviewHTMLRendersKinds(t *testing.T) {
	store, _, _ := newArtifactStore(t)

	htmlDoc := "<!doctype html><html><body><p>as-is</p></body></html>"
	a := addArtifact(t, store, "ws1", "html-full", "页面", KindHTML, "", htmlDoc)
	got, err := store.PreviewHTML(a, 1)
	if err != nil || string(got) != htmlDoc {
		t.Errorf("full HTML should be returned unchanged: %q err=%v", got, err)
	}

	frag := addArtifact(t, store, "ws1", "html-frag", "片段", KindHTML, "", "<p>hello</p>")
	got, err = store.PreviewHTML(frag, 1)
	if err != nil || !strings.Contains(string(got), "<!doctype html>") || !strings.Contains(string(got), `<main class="page"><p>hello</p></main>`) {
		t.Errorf("HTML fragment = %s err=%v", got, err)
	}

	md := addArtifact(t, store, "ws1", "md", "文档", KindMarkdown, "", "# 标题\n\n**加粗** 和 [链接](https://example.com)\n\n[坏的](javascript:alert(1))\n\n```go\nfmt.Println(\"<x>\")\n```\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n\n<script>alert(1)</script>")
	got, err = store.PreviewHTML(md, 1)
	if err != nil {
		t.Fatal(err)
	}
	html := string(got)
	for _, want := range []string{"<h1>标题</h1>", "<strong>加粗</strong>", `<a href="https://example.com"`, "<table>", "&lt;script&gt;alert(1)&lt;/script&gt;", "<pre><code"} {
		if !strings.Contains(html, want) {
			t.Errorf("markdown preview missing %q: %s", want, html)
		}
	}
	if strings.Contains(html, `href="javascript`) {
		t.Error("unsafe link was rendered")
	}
	if strings.Contains(html, "<script>alert(1)</script>") {
		t.Error("raw HTML in markdown was not escaped")
	}

	chart := addArtifact(t, store, "ws1", "chart", "销量", KindChart, LangChart, `{"type":"bar","title":"销量 <月>","labels":["一月","二月"],"values":[3,5]}`)
	got, err = store.PreviewHTML(chart, 1)
	if err != nil || !strings.Contains(string(got), "<svg") || !strings.Contains(string(got), "销量 &lt;月&gt;") || !strings.Contains(string(got), "柱状图") {
		t.Errorf("chart preview = %s err=%v", got, err)
	}
	line := addArtifact(t, store, "ws1", "line", "趋势", KindChart, LangChart, `{"type":"line","labels":["a","b"],"values":[1,2]}`)
	got, _ = store.PreviewHTML(line, 1)
	if !strings.Contains(string(got), "<svg") || !strings.Contains(string(got), "<polyline") {
		t.Errorf("line preview = %s", got)
	}
	pie := addArtifact(t, store, "ws1", "pie", "占比", KindChart, LangChart, `{"type":"pie","labels":["甲","乙"],"values":[1,3]}`)
	got, _ = store.PreviewHTML(pie, 1)
	if !strings.Contains(string(got), "<svg") || !strings.Contains(string(got), "<path") {
		t.Errorf("pie preview = %s", got)
	}
	badChart := addArtifact(t, store, "ws1", "bad-chart", "坏图表", KindChart, LangChart, `<script>bad()</script>`)
	got, _ = store.PreviewHTML(badChart, 1)
	if !strings.Contains(string(got), "无法渲染图表数据") || strings.Contains(string(got), "<script>bad()") {
		t.Errorf("invalid chart fallback = %s", got)
	}

	mermaid := addArtifact(t, store, "ws1", "mermaid", "流程", KindChart, LangMermaid, "graph TD\nA[开始] --> B[结束]")
	got, _ = store.PreviewHTML(mermaid, 1)
	if !strings.Contains(string(got), "<svg") || !strings.Contains(string(got), "开始") {
		t.Errorf("mermaid flowchart preview = %s", got)
	}
	mermaidPie := addArtifact(t, store, "ws1", "mermaid-pie", "占比", KindChart, LangMermaid, "pie title 占比\n\"甲\" : 2\n\"乙\" : 3")
	got, _ = store.PreviewHTML(mermaidPie, 1)
	if !strings.Contains(string(got), "<svg") || !strings.Contains(string(got), "<path") {
		t.Errorf("mermaid pie preview = %s", got)
	}
	badMermaid := addArtifact(t, store, "ws1", "mermaid-bad", "坏流程", KindChart, LangMermaid, "not mermaid")
	got, _ = store.PreviewHTML(badMermaid, 1)
	if !strings.Contains(string(got), "无法渲染流程图") {
		t.Errorf("invalid mermaid fallback = %s", got)
	}
}

func TestExportFile(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	a, _, err := store.Add(AddInput{WorkspaceID: "ws1", SourceKey: "k", Title: "报告", Kind: KindMarkdown, OriginalFileName: "季度/报告:final.html", Content: []byte("# hi")})
	if err != nil {
		t.Fatal(err)
	}
	name, data, err := store.ExportFile(a.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if name != "报告final.html" {
		t.Errorf("export name = %q", name)
	}
	if !strings.Contains(string(data), "<h1>hi</h1>") {
		t.Errorf("export data = %s", data)
	}
	if _, _, err := store.ExportFile("missing", 1); err == nil {
		t.Error("exporting a missing artifact should fail")
	}
}

func TestPublishConfigValidationPreservesUnknownFields(t *testing.T) {
	store, secrets, _ := newArtifactStore(t)
	cfg, err := store.PublishConfig()
	if err != nil || cfg.Target != TargetNone || cfg.HasS3Secret || cfg.HasGistToken {
		t.Fatalf("default config = %+v err=%v", cfg, err)
	}
	if cfg.Gist.APIBaseURL != defaultGistAPI {
		t.Errorf("default gist API = %q", cfg.Gist.APIBaseURL)
	}
	// Seed unknown fields at every level.
	seed := `{"version":1,"target":"none","futureTop":"keep","s3":{"endpoint":"https://old.example","bucket":"old","futureS3":true},"gist":{"apiBaseUrl":"https://api.github.com","futureGist":7}}`
	if err := os.MkdirAll(store.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir, "publish.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetS3,
		S3:     S3Config{Endpoint: "https://s3.example.com/", Bucket: "my-bucket", AccessKeyID: "AKIA123"},
	}, "s3-secret-value", ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(store.Dir, "publish.json"))
	s := string(raw)
	if strings.Contains(s, "s3-secret-value") {
		t.Fatal("S3 secret leaked into publish.json")
	}
	for _, want := range []string{"futureTop", "futureS3", "futureGist", `"target": "s3"`, `"bucket": "my-bucket"`, `"endpoint": "https://s3.example.com"`} {
		if !strings.Contains(s, want) {
			t.Errorf("publish.json missing %q:\n%s", want, s)
		}
	}
	if _, err := os.Stat(filepath.Join(store.Dir, "publish.json.bak")); err != nil {
		t.Errorf("publish.json backup missing: %v", err)
	}
	got, err := store.PublishConfig()
	if err != nil || got.Target != TargetS3 || !got.HasS3Secret || got.S3.Region != "us-east-1" {
		t.Errorf("saved config = %+v err=%v", got, err)
	}
	if stored, err := secrets.Get(s3SecretKey); err != nil || string(stored) != "s3-secret-value" {
		t.Errorf("stored s3 secret = %q err=%v", stored, err)
	}
	// Empty secret keeps the saved one.
	if err := store.SavePublishConfig(PublishConfig{Target: TargetS3, S3: S3Config{Endpoint: "https://s3.example.com", Bucket: "my-bucket", AccessKeyID: "AKIA123"}}, "", ""); err != nil {
		t.Errorf("saving without a new secret should keep the old one: %v", err)
	}
	// Gist needs a token when none is stored.
	if err := store.SavePublishConfig(PublishConfig{Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"}}, "", ""); err == nil {
		t.Error("gist config without a token should fail")
	}
	if err := store.SavePublishConfig(PublishConfig{Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://gist.example.test"}}, "", "gist-token-value"); err != nil {
		t.Fatal(err)
	}
	got, _ = store.PublishConfig()
	if got.Target != TargetGist || !got.HasGistToken || !got.HasS3Secret {
		t.Errorf("gist config = %+v", got)
	}
	// Clearing turns publishing off and removes both credentials, keeping unknown fields.
	if err := store.ClearPublishConfig(); err != nil {
		t.Fatal(err)
	}
	got, _ = store.PublishConfig()
	if got.Target != TargetNone || got.HasS3Secret || got.HasGistToken {
		t.Errorf("cleared config = %+v", got)
	}
	if _, err := secrets.Get(s3SecretKey); err == nil {
		t.Error("s3 secret still stored after clear")
	}
	if _, err := secrets.Get(gistTokenKey); err == nil {
		t.Error("gist token still stored after clear")
	}
	raw, _ = os.ReadFile(filepath.Join(store.Dir, "publish.json"))
	if !strings.Contains(string(raw), "futureTop") || !strings.Contains(string(raw), "futureGist") {
		t.Errorf("clear dropped unknown fields: %s", raw)
	}

	bad := []PublishConfig{
		{Target: TargetS3, S3: S3Config{Endpoint: "ftp://x", Bucket: "b", AccessKeyID: "a"}},
		{Target: TargetS3, S3: S3Config{Endpoint: "https://x", Bucket: "a/b", AccessKeyID: "a"}},
		{Target: TargetS3, S3: S3Config{Endpoint: "https://x", Bucket: "b"}},
		{Target: TargetGist, Gist: GistConfig{APIBaseURL: "https://x", FileName: "a/b"}},
		{Target: "dropbox"},
	}
	for _, c := range bad {
		if err := store.SavePublishConfig(c, "secret", "token"); err == nil {
			t.Errorf("invalid config %+v should fail", c)
		}
	}
}

func sha256HexTest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func hmacTest(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

func expectedS3Authorization(method, host, path, contentType string, body []byte, accessKey, secretKey, region string, at time.Time) (auth, amzDate, payloadHash string) {
	amzDate = at.UTC().Format("20060102T150405Z")
	date := at.UTC().Format("20060102")
	payloadHash = sha256HexTest(body)
	headers := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if contentType != "" {
		headers["content-type"] = contentType
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var h strings.Builder
	for _, n := range names {
		h.WriteString(n + ":" + headers[n] + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{method, path, "", h.String(), signed, payloadHash}, "\n")
	scope := date + "/" + region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256HexTest([]byte(canonical))
	key := hmacTest([]byte("AWS4"+secretKey), []byte(date))
	key = hmacTest(key, []byte(region))
	key = hmacTest(key, []byte("s3"))
	key = hmacTest(key, []byte("aws4_request"))
	sig := hex.EncodeToString(hmacTest(key, []byte(toSign)))
	auth = "AWS4-HMAC-SHA256 Credential=" + accessKey + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig
	return auth, amzDate, payloadHash
}

func TestPublishS3SignsUploadsAndRetracts(t *testing.T) {
	store, _, now := newArtifactStore(t)
	fixed := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	*now = fixed
	var mu sync.Mutex
	var reqs []struct {
		method, path, auth string
		body               []byte
	}
	deleteStatus := http.StatusNoContent
	putStatus := http.StatusOK
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs = append(reqs, struct {
			method, path, auth string
			body               []byte
		}{r.Method, r.URL.Path, r.Header.Get("Authorization"), body})
		status := http.StatusOK
		switch r.Method {
		case http.MethodPut:
			if putStatus >= 300 {
				status = putStatus
			}
		case http.MethodDelete:
			status = deleteStatus
		}
		mu.Unlock()
		if status >= 300 {
			return testResponse(r, status, `{"message":"denied"}`), nil
		}
		return testResponse(r, status, ""), nil
	})
	cfg := PublishConfig{Target: TargetS3, S3: S3Config{
		Endpoint: "https://s3.example.test", Bucket: "bucket-1", Region: "us-east-1", AccessKeyID: "AKIAEXAMPLE", PublicBaseURL: "https://cdn.example.test",
	}}
	if err := store.SavePublishConfig(cfg, "secret-key-123", ""); err != nil {
		t.Fatal(err)
	}
	a := addArtifact(t, store, "ws1", "s3", "报告", KindHTML, "", "<h1>hello</h1>")
	pub, err := store.Publish(context.Background(), a.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Target != TargetS3 || pub.Version != 1 || pub.RemoteID == "" || !strings.HasPrefix(pub.URL, "https://cdn.example.test/") {
		t.Errorf("publication = %+v", pub)
	}
	mu.Lock()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	put := reqs[0]
	mu.Unlock()
	if put.method != http.MethodPut || !strings.Contains(put.path, "/bucket-1/"+strings.TrimPrefix(pub.RemoteID, "/")) {
		t.Errorf("PUT = %s %s", put.method, put.path)
	}
	if !strings.Contains(string(put.body), "<h1>hello</h1>") {
		t.Errorf("PUT body = %s", put.body)
	}
	wantAuth, _, _ := expectedS3Authorization(http.MethodPut, "s3.example.test", "/bucket-1/"+pub.RemoteID, "text/html; charset=utf-8", put.body, "AKIAEXAMPLE", "secret-key-123", "us-east-1", fixed)
	if put.auth != wantAuth {
		t.Errorf("Authorization = %q\nwant          %q", put.auth, wantAuth)
	}
	gotA, _, _ := store.Get(a.ID)
	if _, ok := gotA.PublicationFor(TargetS3); !ok {
		t.Error("publication was not recorded on the artifact")
	}

	if err := store.Retract(context.Background(), a.ID, TargetS3); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(reqs) != 2 {
		t.Fatalf("requests after retract = %d, want 2", len(reqs))
	}
	del := reqs[1]
	mu.Unlock()
	if del.method != http.MethodDelete || del.path != put.path {
		t.Errorf("DELETE = %s %s, want DELETE %s", del.method, del.path, put.path)
	}
	delAuth, _, _ := expectedS3Authorization(http.MethodDelete, "s3.example.test", del.path, "", nil, "AKIAEXAMPLE", "secret-key-123", "us-east-1", fixed)
	if del.auth != delAuth {
		t.Errorf("DELETE Authorization = %q, want %q", del.auth, delAuth)
	}
	gotA, _, _ = store.Get(a.ID)
	if _, ok := gotA.PublicationFor(TargetS3); ok {
		t.Error("publication still recorded after retract")
	}
	if err := store.Retract(context.Background(), a.ID, TargetS3); err == nil {
		t.Error("retracting again should fail")
	}
	// A remote 404 means the copy is already gone.
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatalf("republish: %v", err)
	}
	deleteStatus = http.StatusNotFound
	if err := store.Retract(context.Background(), a.ID, TargetS3); err != nil {
		t.Errorf("404 retract should succeed: %v", err)
	}
	// A failed PUT leaves no publication.
	putStatus = http.StatusInternalServerError
	if _, err := store.Publish(context.Background(), a.ID, 1); err == nil {
		t.Error("failed PUT should return an error")
	}
	gotA, _, _ = store.Get(a.ID)
	if _, ok := gotA.PublicationFor(TargetS3); ok {
		t.Error("failed PUT recorded a publication")
	}
}

func TestPublishGistCreatesUpdatesAndRetracts(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	var mu sync.Mutex
	var methods []string
	var posted []map[string]any
	patchStatus := http.StatusOK
	store.HTTPClient = testHTTPDoer(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer gist-token-123" {
			return testResponse(r, http.StatusUnauthorized, ""), nil
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		methods = append(methods, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/gists":
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			mu.Lock()
			posted = append(posted, payload)
			mu.Unlock()
			return testResponse(r, http.StatusOK, `{"id":"gist-1","html_url":"https://gist.example.test/gist-1"}`), nil
		case r.Method == http.MethodPatch && r.URL.Path == "/gists/gist-1":
			if patchStatus != http.StatusOK {
				return testResponse(r, patchStatus, ""), nil
			}
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			mu.Lock()
			posted = append(posted, payload)
			mu.Unlock()
			return testResponse(r, http.StatusOK, `{"id":"gist-1","html_url":"https://gist.example.test/gist-1"}`), nil
		case r.Method == http.MethodDelete && r.URL.Path == "/gists/gist-1":
			return testResponse(r, http.StatusNoContent, ""), nil
		default:
			return testResponse(r, http.StatusNotFound, ""), nil
		}
	})
	if err := store.SavePublishConfig(PublishConfig{
		Target: TargetGist,
		Gist:   GistConfig{APIBaseURL: "https://gist.example.test", Public: true, FileName: "report.html"},
	}, "", "gist-token-123"); err != nil {
		t.Fatal(err)
	}
	a := addArtifact(t, store, "ws1", "gist", "报告", KindHTML, "", "<p>v1</p>")
	pub, err := store.Publish(context.Background(), a.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Target != TargetGist || pub.RemoteID != "gist-1" || pub.RemoteName != "report.html" || pub.URL != "https://gist.example.test/gist-1" {
		t.Errorf("publication = %+v", pub)
	}
	// A second publish of a new version updates the same gist.
	if _, _, err := store.Add(AddInput{WorkspaceID: "ws1", TaskID: "chat-1", SourceKey: "gist", Title: "报告", Kind: KindHTML, Content: []byte("<p>v2</p>")}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(context.Background(), a.ID, 2); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(methods) != 2 || methods[0] != "POST /gists" || methods[1] != "PATCH /gists/gist-1" {
		t.Fatalf("methods = %v", methods)
	}
	first := posted[0]
	mu.Unlock()
	if first["public"] != true || first["description"] != "报告" {
		t.Errorf("create payload = %+v", first)
	}
	if files, ok := first["files"].(map[string]any); !ok || files["report.html"] == nil {
		t.Errorf("create files = %+v", first["files"])
	}
	// Retract deletes the gist.
	if err := store.Retract(context.Background(), a.ID, TargetGist); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(methods) != 3 || methods[2] != "DELETE /gists/gist-1" {
		t.Fatalf("methods after retract = %v", methods)
	}
	mu.Unlock()
	gotA, _, _ := store.Get(a.ID)
	if _, ok := gotA.PublicationFor(TargetGist); ok {
		t.Error("gist publication still recorded")
	}
	// A missing remote gist on update falls back to creating a new one.
	if _, err := store.Publish(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	patchStatus = http.StatusNotFound
	if _, err := store.Publish(context.Background(), a.ID, 2); err != nil {
		t.Fatalf("PATCH 404 should fall back to POST: %v", err)
	}
	mu.Lock()
	last := methods[len(methods)-1]
	mu.Unlock()
	if last != "POST /gists" {
		t.Errorf("fallback method = %q", last)
	}
}

func TestPublishRequiresConfiguredTargetAndVersion(t *testing.T) {
	store, _, _ := newArtifactStore(t)
	a := addArtifact(t, store, "ws1", "k", "报告", KindHTML, "", "<p>x</p>")
	if _, err := store.Publish(context.Background(), a.ID, 1); err == nil || !strings.Contains(err.Error(), "发布目标") {
		t.Errorf("publish without target error = %v", err)
	}
	if _, err := store.Publish(context.Background(), a.ID, 9); err == nil {
		t.Error("publishing a missing version should fail")
	}
	if _, err := store.Publish(context.Background(), "missing", 1); err == nil {
		t.Error("publishing a missing artifact should fail")
	}
}
