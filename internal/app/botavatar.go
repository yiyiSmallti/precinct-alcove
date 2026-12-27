package app

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // avatars the owner uploads
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// PlushNexoAvatar is the bot.json identifier for the bundled Plush character.
const PlushNexoAvatar = "bloub:plush/nexo"

// AvatarSize is the side of an uploaded avatar as it is kept.
const AvatarSize = 256

// maxAvatarUpload bounds the file the owner picks.
const maxAvatarUpload = 16 << 20

// avatarFile is where an uploaded avatar of a bot whose home is here is.
func (a *App) avatarFile(id string) string {
	return filepath.Join(a.Bots.Dir, id, "avatar.png")
}

// SetBotAvatar sets a local bot's built-in face or uploaded image.
// Leaving both inputs empty restores its default.
func (a *App) SetBotAvatar(id, face, file string) error {
	if strings.HasPrefix(id, orgKey) {
		return errors.New("组织下发的 bot 用组织给的头像")
	}
	b, err := a.Bots.Get(id)
	if err != nil {
		return err
	}
	if face != "" {
		if agentID, ok := strings.CutPrefix(face, LocalAgentAvatarPrefix); ok {
			if _, found := agents.Get(agentID); !found {
				return fmt.Errorf("没有叫 %q 的头像", face)
			}
		} else if face != PlushNexoAvatar {
			f, ok := stoneface.Parse(face)
			if !ok {
				return fmt.Errorf("没有叫 %q 的头像", face)
			}
			if stoneface.IsFlat(face) {
				face = f.Flat()
			} else {
				face = f.String()
			}
		}
	} else if file == "" && b.Source == bots.SourceLocalAgent {
		face = LocalAgentAvatarPrefix + b.ID
	}
	var pic []byte
	if file != "" {
		if pic, err = squareAvatar(file); err != nil {
			return err
		}
	}
	d := b.Def
	d.Avatar = face
	if _, err := a.Bots.Put(d, ""); err != nil {
		return err
	}
	p := a.avatarFile(id)
	if pic != nil {
		err = fsutil.WriteFile(p, pic, 0o600)
	} else if rerr := os.Remove(p); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		err = rerr
	}
	if err != nil {
		return err
	}
	a.registryChanged()
	a.botsChanged()
	return nil
}

// squareAvatar reads an image, crops its middle square and scales it to
// AvatarSize, as PNG.
func squareAvatar(file string) ([]byte, error) {
	fi, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	if fi.Size() > maxAvatarUpload {
		return nil, fmt.Errorf("图片太大了（%d MB），头像最多 %d MB", fi.Size()>>20, maxAvatarUpload>>20)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("读不了这张图片：头像要 PNG、JPEG、GIF 或 WebP")
	}
	r := src.Bounds()
	side := min(r.Dx(), r.Dy())
	if side == 0 {
		return nil, errors.New("图片是空的")
	}
	crop := image.Rect(r.Min.X+(r.Dx()-side)/2, r.Min.Y+(r.Dy()-side)/2, 0, 0)
	crop.Max = crop.Min.Add(image.Pt(side, side))
	dst := image.NewRGBA(image.Rect(0, 0, AvatarSize, AvatarSize))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Over, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// contactThumbnails only reads the 256px PNGs produced by SetBotAvatar.
// Bound the extra snapshot traffic even for a large address book. Subsequent
// snapshots skip pictures already on the phone and fill in the rest.
func (a *App) contactThumbnails(list []mesh.BotSummary, known map[string]string) {
	const budget = 768 << 10
	left := budget
	root, err := os.OpenRoot(a.Bots.Dir)
	if err != nil {
		return
	}
	defer root.Close()
	for i := range list {
		b := &list[i]
		if b.Home != a.Identity.ID || b.Source == bots.SourceOrg || bots.ValidID(b.ID) != nil {
			continue
		}
		raw := readContactPNG(root, b.ID)
		if len(raw) == 0 {
			continue
		}
		tag := fmt.Sprintf("%x", sha256.Sum256(raw))
		if known[b.ID] == tag {
			b.AvatarTag = tag
			continue
		}
		if left < 40<<10 {
			continue
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			continue
		}
		thumb := image.NewRGBA(image.Rect(0, 0, 96, 96))
		draw.CatmullRom.Scale(thumb, thumb.Bounds(), img, img.Bounds(), draw.Src, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, thumb); err == nil && buf.Len() <= left {
			b.AvatarTag, b.AvatarPNG = tag, buf.Bytes()
			left -= buf.Len()
		}
	}
}

func readContactPNG(root *os.Root, id string) []byte {
	const maxSize = 320 << 10
	name := filepath.Join(id, "avatar.png")
	fi, err := root.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxSize {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(raw) > maxSize {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != AvatarSize || cfg.Height != AvatarSize {
		return nil
	}
	return raw
}
