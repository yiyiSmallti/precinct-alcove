package shell

import (
	"os"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
)

// The bots' pictures are little stones with eyes, drawn here: bot.json's
// avatar names a shape and a colour (Loom picks them, the owner can change
// them); without one, the bot's id picks them, so a bot keeps its face
// across restarts and devices.

// stoneSize is the side a stone is drawn at; the window scales it down.
const stoneSize = 128

var stones sync.Map // stoneKey → *ui.Bitmap

// stonesDark is whether the frame being drawn is dark (useTheme sets it, on
// the UI thread): a stone in the dark sits on a deep tint, not a pale disc.
var stonesDark bool

type stoneKey struct {
	face stoneface.Face
	dark bool
}

func stoneBitmap(f stoneface.Face) *ui.Bitmap {
	k := stoneKey{f, stonesDark}
	if b, ok := stones.Load(k); ok {
		return b.(*ui.Bitmap)
	}
	draw := stoneface.Draw
	if k.dark {
		draw = stoneface.DrawDark
	}
	b, _ := stones.LoadOrStore(k, ui.NewBitmap(draw(f, stoneSize)))
	return b.(*ui.Bitmap)
}

// botFaceOf is the stone a contact's picture is when it has no upload.
func botFaceOf(ct app.Contact) stoneface.Face {
	if f, ok := stoneface.Parse(ct.Avatar); ok {
		return f
	}
	if ct.ID == bots.IndexID {
		return stoneface.Index
	}
	return stoneface.ForID(ct.ID)
}

// localAgentAvatarID returns the catalog agent ID when ct should show its
// local agent logo (no custom stone face chosen).
func localAgentAvatarID(ct app.Contact) (string, bool) {
	if id, ok := strings.CutPrefix(ct.Avatar, app.LocalAgentAvatarPrefix); ok && id != "" {
		return id, true
	}
	if ct.Source == bots.SourceLocalAgent && ct.Avatar == "" {
		return ct.ID, true
	}
	return "", false
}

// botAvatar is a contact's picture: the one the owner uploaded, else its
// agent logo (for local-agent bots), else its stone.
func (s *Shell) botAvatar(ct app.Contact) *ui.Bitmap {
	if b := s.bots.faces[ct.Home+"/"+ct.ID]; b != nil {
		return b
	}
	if id, ok := localAgentAvatarID(ct); ok {
		if logo := agentLogos[id]; logo != nil {
			return logo
		}
	}
	return stoneBitmap(botFaceOf(ct))
}

// uploadedFaces decodes the pictures owners uploaded, by home/id.
func uploadedFaces(list []app.Contact) map[string]*ui.Bitmap {
	out := map[string]*ui.Bitmap{}
	for _, ct := range list {
		if ct.AvatarFile == "" {
			continue
		}
		raw, err := os.ReadFile(ct.AvatarFile)
		if err != nil {
			continue
		}
		if b, err := ui.DecodeBitmap(raw); err == nil {
			out[ct.Home+"/"+ct.ID] = b
		}
	}
	return out
}

// avatarMenu is the menu of a bot's picture: its stone's shape and
// colour, an image of the owner's, or the default again. Only a bot whose
// home is here, and not the organisation's, takes one.
func (s *Shell) avatarMenu(c *ui.Context, pal *palette, ct app.Contact) {
	// design-value: 圆形头像: 半径是边长的一半
	b := ui.Row(c).Key("face").Cursor(ui.CursorPointer).Focusable().Label("换头像").Tooltip("换头像").Radius(11)
	b.Children(func() { s.botFace(c, ct, 22) })
	if s.App == nil || ct.Home != s.App.Identity.ID || strings.HasPrefix(ct.ID, "org:") {
		return
	}
	b.PopoverMenuButton(func(m *ui.Menu) {
		cur := botFaceOf(ct)
		_, isAgentLogo := localAgentAvatarID(ct)
		stone := ct.AvatarFile == "" && !isAgentLogo
		m.Submenu("形状", func(m *ui.Menu) {
			for _, sh := range stoneface.Shapes {
				if m.Item(sh.Name).Radio(stone && cur.Shape == sh.ID).Chosen() {
					s.setAvatar(ct, stoneface.Face{Shape: sh.ID, Colour: cur.Colour}.String(), "")
				}
			}
		})
		m.Submenu("颜色", func(m *ui.Menu) {
			for _, co := range stoneface.Colours {
				if m.Item(co.Name).Radio(stone && cur.Colour == co.ID).Chosen() {
					s.setAvatar(ct, stoneface.Face{Shape: cur.Shape, Colour: co.ID}.String(), "")
				}
			}
		})
		m.Separator()
		if s.PickImages != nil && m.Item("上传图片…").Chosen() {
			go func() {
				files, err := s.PickImages()
				if err != nil || len(files) == 0 {
					return
				}
				s.post(func() { s.setAvatar(ct, "", files[0]) })
			}()
		}
		if m.Item("恢复默认").Chosen() {
			def := ""
			if ct.Source == bots.SourceLocalAgent {
				def = app.LocalAgentAvatarPrefix + ct.ID
			}
			s.setAvatar(ct, def, "")
		}
	})
}

// setAvatar changes a bot's picture off the UI thread.
func (s *Shell) setAvatar(ct app.Contact, face, file string) {
	go func() {
		err := s.App.SetBotAvatar(ct.ID, face, file)
		s.post(func() {
			if err != nil {
				s.notice = "没换成头像：" + err.Error()
			}
			s.loadContacts()
		})
	}()
}
