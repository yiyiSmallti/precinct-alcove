package app

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // avatars the owner uploads
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
)

// A bot's picture: a stone Alcove draws, of a shape and colour bot.json's
// avatar names ("stone:<shape>/<colour>", see stoneface), or an image the
// owner uploads, kept as avatar.png in the bot's folder (where an exported
// package carries it too). The upload wins over the stone; with neither,
// the window picks a stone by id.

// AvatarSize is the side of an uploaded avatar as it is kept.
const AvatarSize = 256

// maxAvatarUpload bounds the file the owner picks.
const maxAvatarUpload = 16 << 20

// avatarFile is where an uploaded avatar of a bot whose home is here is.
func (a *App) avatarFile(id string) string {
	return filepath.Join(a.Bots.Dir, id, "avatar.png")
}

// SetBotAvatar sets the picture of a bot whose home is here: a stone face
// ("stone:<shape>/<colour>"), or the image at file (cropped to a square,
// kept at AvatarSize), or with both empty the default again.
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
		} else {
			f, ok := stoneface.Parse(face)
			if !ok {
				return fmt.Errorf("没有叫 %q 的头像", face)
			}
			face = f.String()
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
