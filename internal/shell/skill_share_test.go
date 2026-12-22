package shell

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
)

type shareBucket map[string]string

func (b shareBucket) Do(r *http.Request) (*http.Response, error) { return b.RoundTrip(r) }

func (b shareBucket) RoundTrip(r *http.Request) (*http.Response, error) {
	code, text := 200, ""
	switch r.Method {
	case http.MethodPut:
		raw, _ := io.ReadAll(r.Body)
		b[r.URL.Path] = string(raw)
	case http.MethodDelete:
		delete(b, r.URL.Path)
	default:
		var ok bool
		if text, ok = b[r.URL.Path]; !ok {
			code = 404
		}
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text)), Request: r}, nil
}

// A skill goes out to a link and comes back in through it, each only after
// what it holds was shown and confirmed.
func TestSkillSharePage(t *testing.T) {
	home := distributionHome(t)
	src := filepath.Join(home, ".codex", "skills", "local")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"SKILL.md": "---\nname: local\n---\nreview", "run.sh": "TOKEN=abcd1234efgh5678\n"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, tt := newShell(t)
	bucket := shareBucket{}
	s.App.Artifacts.HTTPClient, s.App.SkillLinks = bucket, bucket
	if err := s.App.SaveArtifactPublishConfig(artifacts.PublishConfig{Target: artifacts.TargetS3, S3: artifacts.S3Config{Endpoint: "https://s3.example.com", Bucket: "box", AccessKeyID: "KEY"}}, "secret", ""); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = pageSkills
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.skills.loaded })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	ready := func() bool { return s.skills.share != nil && !s.skills.share.busy && s.artifacts.cfgLoaded }
	click("更多操作")
	click("分享技能")
	until(t, tt, s, func() bool { return ready() && len(s.skills.share.rows) > 0 })
	click("选择 local · Codex")
	click("下一步（1）")
	until(t, tt, s, func() bool { return ready() && s.skills.share.plan != nil })
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"SKILL.md", "run.sh", "脚本", "local/run.sh 第 1 行", "s3.example.com/box"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("no %s in %s", want, texts)
		}
	}
	// What looks like a secret holds the upload until it was looked at.
	_ = tt.Click("确认分享")
	tt.Frame()
	if len(bucket) != 0 || s.skills.share.busy {
		t.Fatal("uploaded before the warning was answered")
	}
	click("选择 我看过了，里面没有密钥")
	click("确认分享")
	until(t, tt, s, func() bool { return ready() && s.skills.share.tab == shareTabLive })
	if len(bucket) != 2 || len(s.skills.share.shares) != 1 || s.skills.share.problem != "" {
		t.Fatal(bucket, tt.Texts())
	}
	link := s.skills.share.shares[0].Publication.URL

	click("从链接安装")
	s.mu.Lock()
	s.skills.share.link = link
	s.mu.Unlock()
	tt.Frame()
	click("查看内容")
	until(t, tt, s, func() bool { return ready() && s.skills.share.received != nil })
	if texts := strings.Join(tt.Texts(), "\n"); !strings.Contains(texts, "1 个脚本") || !strings.Contains(texts, "来自 s3.example.com") {
		t.Fatal(texts)
	}
	click("run.sh")
	if !tt.HasText("TOKEN=abcd1234efgh5678") {
		t.Fatal("the file does not open", tt.Texts())
	}
	click("选择 Claude")
	dst := filepath.Join(home, ".claude", "skills", "local", "SKILL.md")
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("installed before confirmation")
	}
	click("确认安装")
	until(t, tt, s, func() bool { return ready() && s.skills.share.received == nil })
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err, tt.Texts())
	}

	click("已分享")
	click("撤回 local")
	if len(bucket) != 2 {
		t.Fatal("retracted before confirmation")
	}
	click("确认撤回")
	until(t, tt, s, func() bool { return ready() && len(s.skills.share.shares) == 0 })
	if len(bucket) != 0 {
		t.Fatal("still online")
	}
}

// A key stops the share until it is taken out; a link opened from a browser
// shows what it holds and installs nothing by itself.
func TestSkillShareSecretAndDeepLink(t *testing.T) {
	home := distributionHome(t)
	src := filepath.Join(home, ".codex", "skills", "local")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("SKILL.md", "---\nname: local\n---\nreview")
	put("notes.md", "GH=ghp_"+strings.Repeat("a1", 15)+"\n")
	s, tt := newShell(t)
	bucket := shareBucket{}
	s.App.Artifacts.HTTPClient, s.App.SkillLinks = bucket, bucket
	if err := s.App.SaveArtifactPublishConfig(artifacts.PublishConfig{Target: artifacts.TargetS3, S3: artifacts.S3Config{Endpoint: "https://s3.example.com", Bucket: "box", AccessKeyID: "KEY"}}, "secret", ""); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = pageSkills
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.skills.loaded })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	ready := func() bool { return s.skills.share != nil && !s.skills.share.busy && s.artifacts.cfgLoaded }
	click("更多操作")
	click("分享技能")
	until(t, tt, s, func() bool { return ready() && len(s.skills.share.rows) > 0 })
	click("选择 local · Codex")
	click("下一步（1）")
	until(t, tt, s, func() bool { return ready() && s.skills.share.plan != nil })
	if !tt.HasText("local/notes.md 第 1 行 · 像是密钥或令牌") || tt.HasText("我看过了，里面没有密钥") {
		t.Fatal(tt.Texts())
	}
	_ = tt.Click("确认分享")
	tt.Frame()
	if len(bucket) != 0 || s.skills.share.busy {
		t.Fatal("a key went out")
	}
	put("notes.md", "GH=$GITHUB_TOKEN\n")
	click("重新检查")
	until(t, tt, s, func() bool { return ready() && s.skills.share.plan != nil && len(s.skills.share.plan.Findings) == 0 })
	click("确认分享")
	until(t, tt, s, func() bool { return ready() && s.skills.share.tab == shareTabLive })
	link := s.skills.share.shares[0].Publication.URL
	if !strings.HasSuffix(link, "/index.html") {
		t.Fatal(link)
	}
	s.mu.Lock()
	s.skills.share, s.page = nil, PageWaiting
	s.mu.Unlock()

	s.OpenSkillLink(link, nil)
	until(t, tt, s, func() bool { return ready() && s.skills.share.received != nil })
	if s.page != pageSkills || !tt.HasText("确认安装") {
		t.Fatal(s.page, tt.Texts())
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "local")); !os.IsNotExist(err) {
		t.Fatal("installed before confirmation")
	}
}
