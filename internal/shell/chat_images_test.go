package shell

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func chatTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 480, 240))
	for y := range 240 {
		for x := range 480 {
			img.SetRGBA(x, y, color.RGBA{R: byte(x / 2), G: byte(y), B: 180, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestBotChatInlineImages(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	var input string
	path, err := s.stageImage(chatTestPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(t.TempDir(), "说明.pdf")
	if err := fsutil.WriteFile(doc, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	composerAttach[&input] = []string{path, doc}
	const text = "请看看这张截图和附件。"
	full, err := s.withAttachments(&input, text)
	if err != nil {
		t.Fatal(err)
	}
	_, files := splitAttachments(full)
	if len(files) != 2 {
		t.Fatal("missing bot attachment paths")
	}
	m := bots.Message{ID: "picture", From: "me", Kind: "message", TS: time.Now(), Text: full}
	if _, err := s.App.Chats.Upsert(s.App.Identity.ID, "maker", m); err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 1)
	s.OpenPath = func(path string) error { opened <- path; return nil }
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 0 && !s.bots.loading })
	openBotPage(s, "maker")
	until(t, tt, s, func() bool { return len(s.bots.convs[s.page].Messages) == 1 && !s.bots.loading })
	tt.Frame()
	tt.Frame()
	shot(t, tt, "bot-inline-images")
	name := filepath.Base(files[0])
	r, ok := tt.Find(name)
	if !ok || r.H < 80 || r.W < r.H*1.9 || !tt.HasText(text) || !tt.HasText("说明.pdf") || strings.Contains(strings.Join(tt.Texts(), ""), attachHead) {
		t.Fatalf("expected picture, caption and document, got image bounds %+v", r)
	}
	if lines := botLines(bots.Conversation{Messages: []bots.Message{m}}); lines[0].text != text {
		t.Fatal("search exposes attachment paths")
	}
	if err := tt.Click(name); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-opened:
		if p != files[0] {
			t.Fatal("wrong image opened")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image did not open")
	}
}

func TestIndexInboxInlineImages(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	withPlugin(s, "inbox")
	const id = "saved-image"
	const name = "粘贴-123.png"
	// Daily keeps numbered copies for multi-file inputs. The draft image
	// has already been removed when this history is read back.
	path := filepath.Join(s.App.Layout.Root, "bot", "attachments", id, "1-"+name)
	if err := fsutil.WriteFile(path, chatTestPNG(t), 0600); err != nil {
		t.Fatal(err)
	}
	files := []sidecar.InboxFile{{Path: filepath.Join(s.App.Layout.Root, "draft-images", name), Name: name}, {Name: "缺失.png", Path: filepath.Join(t.TempDir(), "缺失.png")}}
	data, err := json.Marshal([]savedEntry{{Out: &savedOut{ID: id, Text: "看看这张图", Files: files, Delivered: true}}})
	if err != nil {
		t.Fatal(err)
	}
	s.App.SaveInbox(dailySource, 1, 1, data)
	s.mu.Lock()
	s.plugins[0].Assistant = true
	s.openInboxLocked(dailySource) // Explicitly view the restored history.
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	shot(t, tt, "index-inline-images")
	if r, ok := tt.Find(name); !ok || r.H < 80 || !tt.HasText("缺失.png") {
		t.Fatalf("missing picture or file fallback: %+v", r)
	}
	if _, err := os.Stat(files[0].Path); !os.IsNotExist(err) {
		t.Fatal("unexpected draft file")
	}
}
