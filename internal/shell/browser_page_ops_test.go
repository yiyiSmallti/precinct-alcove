package shell

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type evalPage func(string) (any, error)

func (f evalPage) EvalContext(_ context.Context, code string) (any, error) { return f(code) }

// A 250-pixel page in a 100-pixel viewport at 2x: the last picture overlaps
// the one before it, as the page cannot scroll past its end.
func TestCaptureFullPage(t *testing.T) {
	stops := []float64{0, 100, 150}
	shades := []color.Color{color.Gray{Y: 10}, color.Gray{Y: 20}, color.Gray{Y: 30}}
	step, restored := -1, false
	page := evalPage(func(code string) (any, error) {
		switch {
		case strings.HasPrefix(code, "({X:"):
			return map[string]any{"X": 0.0, "Y": 40.0, "Width": 50.0, "Height": 100.0, "Full": 250.0}, nil
		case strings.Contains(code, "delete window[key]"):
			restored = strings.Contains(code, "top:40")
			return nil, nil
		}
		step++
		return stops[step], nil
	})
	shot := func() ([]byte, error) {
		img := image.NewRGBA(image.Rect(0, 0, 100, 200))
		draw.Draw(img, img.Bounds(), image.NewUniform(shades[step]), image.Point{}, draw.Src)
		var b bytes.Buffer
		err := png.Encode(&b, img)
		return b.Bytes(), err
	}
	v, err := captureFullPage(t.Context(), page, shot, "")
	if err != nil || !restored {
		t.Fatalf("%v restored %v", err, restored)
	}
	out := v.(map[string]any)
	data, _ := base64.StdEncoding.DecodeString(out["image"].(string))
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != 50 || img.Bounds().Dy() != 250 || out["truncated"] != false {
		t.Fatalf("%v %v", err, img.Bounds())
	}
	for y, want := range map[int]uint32{50: 10, 120: 20, 200: 30, 249: 30} {
		if r, _, _, _ := img.At(25, y).RGBA(); r>>8 != want {
			t.Errorf("row %d: %d", y, r>>8)
		}
	}
	step, restored = -1, false
	if _, err := captureFullPage(t.Context(), page, func() ([]byte, error) { return nil, errors.New("gone") }, ""); err == nil || !restored {
		t.Fatalf("failure left the page scrolled: %v", err)
	}
}

func TestBrowserDownloadStaysInFolder(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "have.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../x", ".", "have.txt", filepath.Join(outside, "x")} {
		if _, err := downloadDest(dir, bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	part := filepath.Join(outside, "part")
	if err := os.WriteFile(part, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := downloadDest(dir, filepath.Join(dir, "sub", "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := keepDownload(dir, path, part); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "sub", "a.txt")); string(b) != "data" {
		t.Fatalf("%q", b)
	}
	if err := keepDownload(dir, "have.txt", part); err == nil {
		t.Fatal("replaced a file")
	}
	if os.Symlink(outside, filepath.Join(dir, "link")) == nil {
		if err := keepDownload(dir, filepath.Join("link", "x"), part); err == nil {
			t.Fatal("left the folder through a link")
		}
	}
}

func TestBrowserToolLines(t *testing.T) {
	for _, tool := range browserctl.Tools() {
		if name := tool["name"].(string); toolVerb(name) == name {
			t.Errorf("%s has no verb", name)
		}
	}
	if v := toolVerb("mcp__alcove-browser__browser_fill"); v != "输入" {
		t.Error(v)
	}
	if v := toolVerb("mcp__other__browser_fill"); v != "mcp__other__browser_fill" {
		t.Error(v)
	}
	for _, tc := range []struct{ tool, args, want string }{
		{"browser_fill", `{"element":"@e3","value":"hunter2"}`, "@e3"},
		{"browser_inserttext", `{"text":"hunter2"}`, ""},
		{"browser_type", `{"input":"hunter2"}`, ""},
		{"browser_type", `{"ref":"e1","text":"hi"}`, "“hi” → e1"}, // a plugin's
		{"browser_goto", `{"url":"https://a.test/"}`, "https://a.test/"},
	} {
		if got := entrySummary(events.Entry{ToolName: tc.tool, Args: tc.args}); got != tc.want {
			t.Errorf("%s: %q", tc.tool, got)
		}
	}
}
