package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/skillshare"
)

// shareCloud is a bucket and GitHub's Gists, in memory: writes need the
// saved credentials, reads need none.
type shareCloud struct {
	mu      sync.Mutex
	objects map[string]string // path in the bucket host
	gists   map[string]string // the file, by Gist
	pages   map[string]string // the page, by Gist
	private bool
	drop    bool // answers to uploads get lost
	calls   []string
}

func (c *shareCloud) Do(r *http.Request) (*http.Response, error) { return c.RoundTrip(r) }

func (c *shareCloud) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, r.Method+" "+r.URL.String())
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	say := func(code int, text string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text)), Request: r}, nil
	}
	auth := r.Header.Get("Authorization")
	if r.URL.Host == "s3.example.com" {
		switch r.Method {
		case http.MethodPut:
			if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=KEY/") {
				return say(403, "")
			}
			c.objects[r.URL.Path] = string(body)
			if c.drop {
				return nil, errors.New("connection reset")
			}
			return say(200, "")
		case http.MethodDelete:
			delete(c.objects, r.URL.Path)
			return say(204, "")
		}
		if auth != "" || c.private {
			return say(403, "")
		}
		if v, ok := c.objects[r.URL.Path]; ok {
			return say(200, v)
		}
		return say(404, "")
	}
	id := strings.TrimPrefix(r.URL.Path, "/gists")
	id = strings.TrimPrefix(id, "/")
	if r.Method != http.MethodGet && auth != "Bearer gist-token" {
		return say(401, "")
	}
	var in struct {
		Files map[string]struct {
			Content string `json:"content"`
		} `json:"files"`
	}
	_ = json.Unmarshal(body, &in)
	switch r.Method {
	case http.MethodPost:
		id = "0123456789abcdef0123456789abcdef"
	case http.MethodDelete:
		delete(c.gists, id)
		return say(204, "")
	}
	if len(in.Files) > 0 {
		c.gists[id] = in.Files[skillshare.FileName].Content
		if page, ok := in.Files[sharePageGist]; ok {
			c.pages[id] = page.Content
		}
	}
	content, ok := c.gists[id]
	if !ok {
		return say(404, "")
	}
	out, _ := json.Marshal(map[string]any{"id": id, "html_url": "https://gist.github.com/me/" + id, "owner": map[string]any{"id": 7, "login": "me"},
		"files": map[string]any{skillshare.FileName: map[string]any{"content": content}}})
	return say(200, string(out))
}

func shareApp(t *testing.T, target string) (*App, *shareCloud, artifacts.PublishConfig) {
	t.Helper()
	a := distributionApp(t)
	c := &shareCloud{objects: map[string]string{}, gists: map[string]string{}, pages: map[string]string{}}
	a.Artifacts.HTTPClient, a.SkillLinks = c, c
	cfg := artifacts.PublishConfig{Target: target, S3: artifacts.S3Config{Endpoint: "https://s3.example.com", Bucket: "box", AccessKeyID: "KEY", Prefix: "pub"}}
	if err := a.SaveArtifactPublishConfig(cfg, "s3-secret", "gist-token"); err != nil {
		t.Fatal(err)
	}
	cfg, err := a.ArtifactPublishConfig()
	if err != nil {
		t.Fatal(err)
	}
	return a, c, cfg
}

func shareSkillDirs(t *testing.T) []string {
	t.Helper()
	root := t.TempDir()
	one, two := filepath.Join(root, "one"), filepath.Join(root, "two")
	putDistributionFile(t, filepath.Join(one, "SKILL.md"), "---\nname: one\ndescription: 第一个\n---\nhi")
	putDistributionFile(t, filepath.Join(one, "a", "x.bin"), "\x00\xff")
	putDistributionFile(t, filepath.Join(one, "a-b.txt"), "t")
	putDistributionFile(t, filepath.Join(one, ".env"), "TOKEN=hidden")
	putDistributionFile(t, filepath.Join(one, "run.sh"), "#!/bin/sh\necho hi\n")
	if err := os.Chmod(filepath.Join(one, "run.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	putDistributionFile(t, filepath.Join(two, "SKILL.md"), "---\nname: two\n---\nyo")
	return []string{one, two}
}

func TestSkillShareRoundTrip(t *testing.T) {
	for _, target := range []string{artifacts.TargetS3, artifacts.TargetGist} {
		t.Run(target, func(t *testing.T) {
			a, cloud, cfg := shareApp(t, target)
			ctx := context.Background()
			dirs := shareSkillDirs(t)
			plan, err := a.PlanSkillShare("", dirs)
			if err != nil || len(plan.Bundles) != 2 || len(plan.Findings) != 0 {
				t.Fatalf("%+v %v", plan, err)
			}
			if len(cloud.calls) != 0 {
				t.Fatal("reviewing went online", cloud.calls)
			}
			share, unread, err := a.PublishSkillShare(ctx, plan, "两个技能", cfg, "")
			if err != nil || unread {
				t.Fatal(unread, err)
			}
			for _, v := range cloud.objects {
				if strings.Contains(v, "hidden") {
					t.Fatal("a hidden file was uploaded")
				}
			}
			link := share.Publication.URL
			got, err := a.OpenSkillShare(ctx, link)
			if err != nil || got.Name != "两个技能" || len(got.Bundles) != 2 {
				t.Fatalf("%+v %v", got, err)
			}
			targets, err := a.SkillInstallTargets("")
			if err != nil || targets[0].Name != "Alcove 个人" {
				t.Fatal(targets, err)
			}
			to := targets[0]
			for _, b := range got.Bundles {
				if _, err := a.InstallSharedSkill(b, to); err != nil {
					t.Fatal(err)
				}
			}
			src, err := ReadSkillBundle(dirs[0])
			if err != nil {
				t.Fatal(err)
			}
			inst, err := ReadSkillBundle(filepath.Join(to.Skills, "one"))
			if err != nil || inst.Origin.Digest != src.Origin.Digest {
				t.Fatal("the installed skill differs", inst, err)
			}

			// Updated where it is: the link stays, the installed copy learns of it.
			rows, err := a.ScanAgentSkills()
			if err != nil || len(rows) != 2 || !rows[0].Origin.Share {
				t.Fatalf("%+v %v", rows, err)
			}
			if found, err := a.CheckAgentSkillUpdates(ctx, rows); err != nil || len(found) != 0 {
				t.Fatal(found, err)
			}
			putDistributionFile(t, filepath.Join(dirs[0], "SKILL.md"), "---\nname: one\n---\nnew")
			if plan, err = a.PlanSkillShare("", dirs); err != nil {
				t.Fatal(err)
			}
			again, _, err := a.PublishSkillShare(ctx, plan, "两个技能", cfg, share.ID)
			if err != nil || again.Publication.URL != link || again.ID != share.ID || again.Digest == share.Digest {
				t.Fatalf("%+v %v", again, err)
			}
			if list, err := a.SkillShares(); err != nil || len(list) != 1 || list[0].Digest != again.Digest {
				t.Fatal(list, err)
			}
			found, err := a.CheckAgentSkillUpdates(ctx, rows)
			if err != nil || len(found) != 1 {
				t.Fatal(found, err)
			}
			for dir, b := range found {
				if backup, err := a.InstallSharedSkill(b, to); err != nil || !fileExists(filepath.Join(backup, "SKILL.md")) {
					t.Fatal(backup, err)
				}
				if raw, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); !strings.Contains(string(raw), "new") {
					t.Fatalf("%s", raw)
				}
				// The same again changes nothing; an edited copy is kept.
				if backup, err := a.InstallSharedSkill(b, to); err != nil || backup != "" {
					t.Fatal(backup, err)
				}
				putDistributionFile(t, filepath.Join(dir, "SKILL.md"), "---\nname: one\n---\nmine")
				if _, err := a.InstallSharedSkill(b, to); err == nil {
					t.Fatal("an edited skill was replaced")
				}
			}

			if err := a.RetractSkillShare(ctx, share.ID); err != nil {
				t.Fatal(err)
			}
			if list, _ := a.SkillShares(); len(list) != 0 || len(cloud.objects)+len(cloud.gists) != 0 {
				t.Fatal("not retracted", list)
			}
			if _, err := a.OpenSkillShare(ctx, link); err == nil {
				t.Fatal("a retracted link opened")
			}
			if raw, err := os.ReadFile(a.skillSharesPath()); err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "gist-token") {
				t.Fatalf("%s %v", raw, err)
			}
		})
	}
}

func TestSkillShareKeepsOtherSkills(t *testing.T) {
	a, _, cfg := shareApp(t, artifacts.TargetS3)
	ctx := context.Background()
	plan, err := a.PlanSkillShare("", shareSkillDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	share, _, err := a.PublishSkillShare(ctx, plan, "", cfg, "")
	if err != nil || share.Name != "one" {
		t.Fatal(share, err)
	}
	got, err := a.OpenSkillShare(ctx, share.Publication.URL)
	if err != nil {
		t.Fatal(err)
	}
	to := AgentTarget{Name: "x", Skills: filepath.Join(t.TempDir(), "skills")}
	mine := filepath.Join(to.Skills, "one", "SKILL.md")
	putDistributionFile(t, mine, "mine")
	if _, err := a.InstallSharedSkill(got.Bundles[0], to); !errors.Is(err, ErrSkillTaken) {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(mine); string(raw) != "mine" {
		t.Fatal("replaced a skill from elsewhere")
	}
}

func TestSkillShareGoesOnlyWhereShown(t *testing.T) {
	a, cloud, cfg := shareApp(t, artifacts.TargetS3)
	ctx := context.Background()
	plan, err := a.PlanSkillShare("", shareSkillDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	other := cfg
	other.S3.Bucket = "other"
	if err := a.SaveArtifactPublishConfig(other, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.PublishSkillShare(ctx, plan, "x", cfg, ""); err == nil || len(cloud.calls) != 0 {
		t.Fatal("published to a target that was not shown", err, cloud.calls)
	}
	if err := a.SaveArtifactPublishConfig(cfg, "", ""); err != nil {
		t.Fatal(err)
	}
	off := func(v bool) {
		t.Helper()
		st, err := a.Settings()
		if err != nil {
			t.Fatal(err)
		}
		st.More.PublishOff = v
		if err := a.SaveSettings(st); err != nil {
			t.Fatal(err)
		}
	}
	off(true)
	if _, _, err := a.PublishSkillShare(ctx, plan, "x", cfg, ""); err == nil || len(cloud.calls) != 0 {
		t.Fatal("published while publishing is off", err, cloud.calls)
	}
	off(false)
	cloud.private = true
	share, unread, err := a.PublishSkillShare(ctx, plan, "x", cfg, "")
	if err != nil || !unread {
		t.Fatal("a link nobody can read went unsaid", err)
	}
	// The key saved for another bucket is not offered to this one.
	if err := a.SaveArtifactPublishConfig(other, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.RetractSkillShare(ctx, share.ID); err == nil || len(cloud.objects) != 2 {
		t.Fatal(err)
	}
	if list, _ := a.SkillShares(); len(list) != 1 {
		t.Fatal("the record of a live share is gone")
	}
	if err := a.ForgetSkillShare(share.ID); err != nil {
		t.Fatal(err)
	}
	// Plain http would give a link nobody can open.
	cfg.S3.Endpoint = "http://s3.example.com"
	if err := a.SaveArtifactPublishConfig(cfg, "", ""); err != nil {
		t.Fatal(err)
	}
	cfg, _ = a.ArtifactPublishConfig()
	if _, _, err := a.PublishSkillShare(ctx, plan, "x", cfg, ""); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatal(err)
	}
}

func TestSkillShareCleansUpLostUpload(t *testing.T) {
	a, cloud, cfg := shareApp(t, artifacts.TargetS3)
	cloud.drop = true
	plan, err := a.PlanSkillShare("", shareSkillDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.PublishSkillShare(context.Background(), plan, "x", cfg, ""); err == nil || len(cloud.objects) != 0 {
		t.Fatal(err, cloud.objects)
	}
	if list, _ := a.SkillShares(); len(list) != 0 {
		t.Fatal(list)
	}
}

// The link opens a page for people: what is in it, what the check found and
// how to get it into Alcove. Alcove itself reads the document next to it.
func TestSkillSharePage(t *testing.T) {
	ctx := context.Background()
	a, cloud, cfg := shareApp(t, artifacts.TargetS3)
	plan, err := a.PlanSkillShare("", shareSkillDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	share, _, err := a.PublishSkillShare(ctx, plan, "两个<技能>", cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	link := share.Publication.URL
	if !strings.HasSuffix(link, "/"+sharePageHTML) || len(cloud.objects) != 2 {
		t.Fatal(link, cloud.objects)
	}
	u, _ := url.Parse(link)
	page := cloud.objects[u.Path]
	for _, want := range []string{`type="` + skillshare.MediaType + `" href="` + skillshare.FileName + `"`, "两个&lt;技能&gt;", "run.sh", "a/x.bin", "第一个", "没有发现密钥", "1 个脚本", "alcove://skills/open?link="} {
		if !strings.Contains(page, want) {
			t.Fatalf("no %s in %s", want, page)
		}
	}
	for _, l := range []string{link, skillshare.DeepLink(link)} {
		if got, err := a.OpenSkillShare(ctx, l); err != nil || len(got.Bundles) != 2 || got.Link != link {
			t.Fatal(l, got, err)
		}
	}

	// A share from before pages keeps its link when updated.
	old := share.Publication
	delete(cloud.objects, u.Path)
	old.PageName, old.URL = "", strings.TrimSuffix(link, sharePageHTML)+skillshare.FileName
	if err := a.editSkillShares(func(list []SkillShare) []SkillShare { list[0].Publication = old; return list }); err != nil {
		t.Fatal(err)
	}
	again, _, err := a.PublishSkillShare(ctx, plan, "x", cfg, share.ID)
	if err != nil || again.Publication.URL != old.URL || len(cloud.objects) != 1 {
		t.Fatal(again.Publication, err, cloud.objects)
	}

	a, cloud, cfg = shareApp(t, artifacts.TargetGist)
	if share, _, err = a.PublishSkillShare(ctx, plan, "两个", cfg, ""); err != nil {
		t.Fatal(err)
	}
	readme := cloud.pages[share.Publication.RemoteID]
	for _, want := range []string{"# 两个", "run.sh", "从分享链接安装", "没有发现密钥"} {
		if !strings.Contains(readme, want) {
			t.Fatalf("no %s in %s", want, readme)
		}
	}
	if sharePageGist >= skillshare.FileName || strings.ToLower(sharePageGist) >= skillshare.FileName {
		t.Fatal("the page is not the Gist's first file")
	}
}

// A key or token stops the share: it is not something to look over.
func TestSkillShareStopsAtSecrets(t *testing.T) {
	a, cloud, cfg := shareApp(t, artifacts.TargetS3)
	dirs := shareSkillDirs(t)
	putDistributionFile(t, filepath.Join(dirs[1], "notes.md"), "token ghp_"+strings.Repeat("a1", 15))
	plan, err := a.PlanSkillShare("", dirs)
	if err != nil || !plan.Blocked() {
		t.Fatal(plan.Findings, err)
	}
	if _, _, err := a.PublishSkillShare(context.Background(), plan, "x", cfg, ""); !errors.Is(err, errSkillShareSecret) || len(cloud.calls) != 0 {
		t.Fatal(err, cloud.calls)
	}
}
