package app

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestMobileContactThumbnails(t *testing.T) {
	a, _, dir := mobileTestApp(t)
	defer a.Close()
	const id = "maker"
	upload := func(red uint8) {
		src := image.NewRGBA(image.Rect(0, 0, 48, 32))
		src.Set(24, 16, color.RGBA{R: red, A: 255})
		var buf bytes.Buffer
		if err := png.Encode(&buf, src); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "sample.png")
		if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.SetBotAvatar(id, "", path); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func(params string) mesh.BotSummary {
		out, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: mesh.RoleReadOnly}, mesh.MethodSnapshot, json.RawMessage(params))
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range out.(*mesh.Snapshot).Bots {
			if b.ID == id {
				return b
			}
		}
		t.Fatal("no contact")
		return mesh.BotSummary{}
	}

	upload(240)
	// A contact at another home (or an organisation with the same
	// short name) must never inherit this computer's personal photo.
	foreign := []mesh.BotSummary{
		{ID: id, Home: "other-device"},
		{ID: id, Home: a.Identity.ID, Source: bots.SourceOrg},
		{ID: "org:" + id, Home: a.Identity.ID},
		{ID: "code/../" + id, Home: a.Identity.ID},
	}
	a.contactThumbnails(foreign, map[string]string{})
	for _, b := range foreign {
		if b.AvatarTag != "" || b.AvatarPNG != nil {
			t.Fatalf("photo attached to unrelated contact %q at %q", b.ID, b.Home)
		}
	}
	if b := snapshot("{}"); b.AvatarTag != "" || len(b.AvatarPNG) != 0 {
		t.Fatal("legacy snapshot grew")
	}
	req, err := json.Marshal(mesh.SnapshotRequest{AvatarTags: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	first := snapshot(string(req))
	img, err := png.Decode(bytes.NewReader(first.AvatarPNG))
	if err != nil || first.AvatarTag == "" || img.Bounds().Dx() != 96 || img.Bounds().Dy() != 96 {
		t.Fatalf("invalid thumbnail, tag=%q err=%v", first.AvatarTag, err)
	}
	known := "{\"avatarTags\":{\"maker\":\"" + first.AvatarTag + "\"}}"
	if b := snapshot(known); b.AvatarTag != first.AvatarTag || len(b.AvatarPNG) > 0 {
		t.Fatal("re-sent photo")
	}
	upload(60)
	if b := snapshot(known); b.AvatarTag == first.AvatarTag || len(b.AvatarPNG) == 0 {
		t.Fatal("missed replacement")
	}
	if err := a.SetBotAvatar(id, "flat:block/rose", ""); err != nil {
		t.Fatal(err)
	}
	if b := snapshot(known); b.AvatarTag != "" || b.AvatarPNG != nil || b.Avatar != "flat:block/rose" {
		t.Fatal("stale photo")
	}
	// A valid image, but not the avatar produced by SetBotAvatar.
	raw, err := os.ReadFile(filepath.Join(dir, "sample.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.avatarFile(id), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if b := snapshot(known); b.AvatarTag != "" || b.AvatarPNG != nil {
		t.Fatal("forwarded unexpected image dimensions")
	}
	if err := os.WriteFile(a.avatarFile(id), []byte("not a PNG"), 0600); err != nil {
		t.Fatal(err)
	}
	if b := snapshot(known); b.AvatarTag != "" || b.AvatarPNG != nil {
		t.Fatal("forwarded malformed file")
	}
}
