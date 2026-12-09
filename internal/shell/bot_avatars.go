package shell

import (
	"embed"
	"hash/fnv"
	"os"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The bots' pictures, drawn as Index's is: Mason's and Loom's, and a set
// a bot made by the owner goes by. bot.json's avatar names one of the set
// (Loom picks it); without one, the bot's id picks one, so a bot keeps its
// face across restarts and devices.

//go:embed bot-avatars/*.png
var botAvatarFiles embed.FS

// avatarSet is the set a made bot's avatar names, in the order ids pick.
var avatarSet = []string{"sky", "sage", "ink", "amber", "rose", "night"}

var botAvatars = func() map[string]*ui.Bitmap {
	out := map[string]*ui.Bitmap{}
	for _, name := range append([]string{"mason", "loom"}, avatarSet...) {
		data, err := botAvatarFiles.ReadFile("bot-avatars/" + name + ".png")
		if err != nil {
			panic(err)
		}
		b, err := ui.DecodeBitmap(data)
		if err != nil {
			panic(err)
		}
		out[name] = b
	}
	return out
}()

// botAvatar is a contact's picture: the one the owner uploaded, the one
// of the set bot.json names, Mason's for the coding bot (its organisation
// instance too) and Loom's for the bot maker, else one of the set by its
// id.
func (s *Shell) botAvatar(ct app.Contact) *ui.Bitmap {
	if b := s.bots.faces[ct.Home+"/"+ct.ID]; b != nil {
		return b
	}
	if b := botAvatars[strings.TrimPrefix(ct.Avatar, "builtin:")]; b != nil {
		return b
	}
	switch strings.TrimPrefix(ct.ID, "org:") {
	case "code":
		return botAvatars["mason"]
	case "maker":
		return botAvatars["loom"]
	}
	h := fnv.New32a()
	h.Write([]byte(ct.ID))
	return botAvatars[avatarSet[h.Sum32()%uint32(len(avatarSet))]]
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

// avatarMenu is the menu of a bot's picture: one of the set, an image of
// the owner's, or the default again. Only a bot whose home is here, and
// not the organisation's, takes one.
func (s *Shell) avatarMenu(c *ui.Context, pal *palette, ct app.Contact) {
	b := ui.Row(c).Key("face").Cursor(ui.CursorPointer).Focusable().Label("换头像").Tooltip("换头像").Radius(11)
	b.Children(func() { avatar(c, s.botAvatar(ct), 22) })
	if s.App == nil || ct.Home != s.App.Identity.ID || strings.HasPrefix(ct.ID, "org:") {
		return
	}
	b.PopoverMenuButton(func(m *ui.Menu) {
		cur := strings.TrimPrefix(ct.Avatar, "builtin:")
		for _, name := range app.BuiltinAvatars {
			if m.Item(avatarNames[name]).Radio(ct.AvatarFile == "" && cur == name).Chosen() {
				s.setAvatar(ct, name, "")
			}
		}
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
			s.setAvatar(ct, "", "")
		}
	})
}

// avatarNames are the set's pictures as the menu names them.
var avatarNames = map[string]string{
	"mason": "Mason 的", "loom": "Loom 的", "sky": "晴空", "sage": "鼠尾草",
	"ink": "墨", "amber": "琥珀", "rose": "蔷薇", "night": "夜",
}

// setAvatar changes a bot's picture off the UI thread.
func (s *Shell) setAvatar(ct app.Contact, builtin, file string) {
	go func() {
		err := s.App.SetBotAvatar(ct.ID, builtin, file)
		s.post(func() {
			if err != nil {
				s.notice = "没换成头像：" + err.Error()
			}
			s.loadContacts()
		})
	}()
}
