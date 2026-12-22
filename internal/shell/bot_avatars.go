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

// The bots' pictures are little plush creatures, each in its own colour:
// bot.json's avatar names a shape and a colour (Loom picks them, the owner
// can change them); without one, the bot's id picks them, so a bot keeps its
// face across restarts and devices. The shape shows once the owner asks for
// the flat drawing (stoneface.FlatPrefix).

// stoneSize is the side a stone is drawn at; the window scales it down.
const stoneSize = 128

// stonesDark is whether the frame being drawn is dark (useTheme sets it, on
// the UI thread): a stone in the dark sits on a deep tint, not a pale disc.
var stonesDark bool

// poses keeps the stones drawn, by face, dark or not and pose, so that a
// stone that moves (stoneFace) draws by a lookup. Poses come from a few
// steps of each motion, but faces are many: past posesMax it starts over.
var poses struct {
	sync.Mutex
	m map[poseKey]*ui.Bitmap
}

const posesMax = 256

type poseKey struct {
	face stoneface.Face
	dark bool
	pose stoneface.Pose
}

func poseBitmap(f stoneface.Face, dark bool, pose stoneface.Pose) *ui.Bitmap {
	k := poseKey{f, dark, pose}
	poses.Lock()
	defer poses.Unlock()
	if b := poses.m[k]; b != nil {
		return b
	}
	if poses.m == nil || len(poses.m) >= posesMax {
		poses.m = map[poseKey]*ui.Bitmap{}
	}
	b := ui.NewBitmap(stoneface.DrawPose(f, stoneSize, dark, pose))
	poses.m[k] = b
	return b
}

// stoneBitmap is a stone at rest.
func stoneBitmap(f stoneface.Face) *ui.Bitmap { return poseBitmap(f, stonesDark, stoneface.Rest) }

// botFaceOf is the stone a contact's picture is when it has no upload.
func botFaceOf(ct app.Contact) stoneface.Face {
	if f, ok := stoneface.Parse(ct.Avatar); ok {
		return f
	}
	if ct.ID == bots.IndexID {
		return stoneface.Index
	}
	f := stoneface.ForID(ct.ID)
	if id, ok := localAgentID(ct); ok && localAgentColours[id] != "" {
		f.Colour = localAgentColours[id]
	}
	return f
}

// localAgentColours are the colours of the coding agents most often installed
// side by side: their ids alone pick greens too alike to tell apart.
var localAgentColours = map[string]string{
	"claude": "ochre", "codex": "jade", "agy": "lapis", "gemini": "aqua",
	"pi": "rose", "opencode": "obsidian", "copilot": "amethyst", "cursor-agent": "granite",
}

// localAgentID is the catalog agent a bot is the local CLI of (Claude
// Code, Codex), if it is one: its picture is a stone like every bot's, and
// the program's mark is a badge on it.
func localAgentID(ct app.Contact) (string, bool) {
	if ct.Source != bots.SourceLocalAgent {
		return "", false
	}
	if id, ok := strings.CutPrefix(ct.Avatar, app.LocalAgentAvatarPrefix); ok && id != "" {
		return id, true
	}
	return ct.ID, true
}

// botAvatar is a contact's picture: the one the owner uploaded, else its
// stone.
func (s *Shell) botAvatar(ct app.Contact) *ui.Bitmap {
	if b := s.bots.faces[ct.Home+"/"+ct.ID]; b != nil {
		return b
	}
	return stoneBitmap(botFaceOf(ct))
}

// botPicture draws the uploaded image first, then the face: the plush, unless
// the owner chose the flat drawing.
func (s *Shell) botPicture(c *ui.Context, ct app.Contact, size float32) {
	if b := s.bots.faces[ct.Home+"/"+ct.ID]; b != nil {
		avatar(c, b, size)
		return
	}
	if !stoneface.IsFlat(ct.Avatar) {
		s.plushFace(c, ct, s.botMood(ct), size)
		return
	}
	s.bloubFace(c, ct, botFaceOf(ct), s.botMood(ct), size)
}

// indexPicture draws Index's picture size across, as botPicture.
func (s *Shell) indexPicture(c *ui.Context, size float32) { s.botPicture(c, s.indexContact(), size) }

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

// avatarMenu offers built-in faces, uploads and reset for local, non-organisation bots.
func (s *Shell) avatarMenu(c *ui.Context, pal *palette, ct app.Contact) {
	// design-value: 圆形头像: 半径是边长的一半
	b := ui.Row(c).Key("face").Cursor(ui.CursorPointer).Focusable().Label(tx("换头像")).Tooltip(tx("换头像")).Radius(headFace / 2)
	b.Children(func() { s.botFace(c, ct, headFace) })
	if s.App == nil || ct.Home != s.App.Identity.ID || strings.HasPrefix(ct.ID, "org:") {
		return
	}
	b.PopoverMenuButton(func(m *ui.Menu) {
		cur := botFaceOf(ct)
		stone := ct.AvatarFile == ""
		nexo := ct.Avatar == app.PlushNexoAvatar
		plushOn := !stoneface.IsFlat(ct.Avatar)
		if stone {
			m.Submenu(tx("Style"), func(m *ui.Menu) {
				if m.Item(tx("Flat")).Radio(!plushOn).Chosen() && plushOn {
					s.setAvatar(ct, cur.Flat(), "")
				}
				if m.Item(tx("Plush")).Radio(plushOn).Chosen() && !plushOn {
					s.setAvatar(ct, cur.String(), "")
				}
			})
			m.Submenu(tx("Plush character"), func(m *ui.Menu) {
				if m.Item(tx("Nexo")).Radio(nexo).Chosen() {
					s.setAvatar(ct, app.PlushNexoAvatar, "")
				}
			})
		}
		m.Submenu(tx("形状"), func(m *ui.Menu) {
			for _, sh := range bloubShapeChoices {
				if m.Item(tx(sh.label)).Radio(stone && !plushOn && bloubShape(cur) == sh.id).Chosen() {
					s.setAvatar(ct, stoneface.Face{Shape: sh.stone, Colour: cur.Colour}.Flat(), "")
				}
			}
		})
		m.Submenu(tx("颜色"), func(m *ui.Menu) {
			for _, co := range bloubColorChoices {
				if m.Item(tx(co.label)).Radio(stone && !nexo && bloubColor(cur) == bloubColor(stoneface.Face{Colour: co.stone})).Chosen() {
					// The style stays: the plush is dyed, the flat one filled.
					f := stoneface.Face{Shape: cur.Shape, Colour: co.stone}
					if plushOn {
						s.setAvatar(ct, f.String(), "")
					} else {
						s.setAvatar(ct, f.Flat(), "")
					}
				}
			}
		})
		m.Separator()
		if s.PickImages != nil && m.Item(tx("上传图片…")).Chosen() {
			go func() {
				files, err := s.PickImages()
				if err != nil || len(files) == 0 {
					return
				}
				s.post(func() { s.setAvatar(ct, "", files[0]) })
			}()
		}
		if m.Item(tx("恢复默认")).Chosen() {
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
				s.notice = tx("没换成头像：") + err.Error()
			}
			s.loadContacts()
		})
	}()
}
