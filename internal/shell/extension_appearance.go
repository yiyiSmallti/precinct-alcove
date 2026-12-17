package shell

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

func (s *Shell) extensionPrefs() string {
	if s.App == nil || s.App.Layout.Root == "" {
		return ""
	}
	return filepath.Join(s.App.Layout.Root, "plugin-appearance.json")
}

func (s *Shell) saveChoice(kind, key string) error {
	path := s.extensionPrefs()
	if path == "" {
		return errors.New("没有本机数据目录")
	}
	values := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(b, &values); err != nil {
			return err
		}
		if values == nil {
			return errors.New("插件外观配置无效")
		}
		if err = fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	values[kind], _ = json.Marshal(key)
	return fsutil.WriteJSON(path, values, 0600)
}

func (s *Shell) choice(kind string) string {
	if v, ok := s.ext.temporary[kind]; ok {
		return v
	}
	return s.ext.choices[kind]
}

func (s *Shell) extensionTheme(c *ui.Context) *palette {
	if s.ext.choices == nil {
		s.ext.choices = map[string]string{}
		var values map[string]json.RawMessage
		if path := s.extensionPrefs(); path != "" && fsutil.ReadJSON(path, &values) == nil {
			for k, b := range values {
				var key string
				if json.Unmarshal(b, &key) == nil {
					s.ext.choices[k] = key
				}
			}
		}
	}
	ap := s.settings.Appearance
	var icons map[string]string
	for _, r := range s.extensions() {
		prefix := r.Name + "#"
		for _, t := range r.Contributes.Themes {
			if s.extensionSelected(r, "theme", prefix+t.ID) {
				ap.Mode, ap.Accent = t.Mode, t.Accent
			}
		}
		for _, t := range r.Contributes.Icons {
			if s.extensionSelected(r, "icons", prefix+t.ID) {
				icons = t.Icons
			}
		}
		for _, f := range r.Contributes.Fonts {
			if s.extensionSelected(r, "font", prefix+f.Family) {
				if name, err := s.extensionFont(r, f); err == nil {
					ap.CodeFont = name
				}
			}
		}
	}
	pal := useTheme(c, ap)
	pal.pluginIcons = icons
	return pal
}

func (s *Shell) extensionFont(r host.Installed, f pkg.Font) (string, error) {
	if f.Path == "" {
		return f.Family, nil
	}
	if r.SignedBy < 0 || r.StoreDir == "" {
		return "", errors.New("字体文件必须来自已签名插件")
	}
	id := r.Name + "#" + r.SHA256 + "#" + f.Family
	if result, ok := s.ext.registered[id]; ok {
		if result != "" {
			return "", errors.New(result)
		}
		return id, nil
	}
	if s.ext.registered == nil {
		s.ext.registered = map[string]string{}
	}
	err := loadExtensionFont(r.StoreDir, f.Path, id)
	if err != nil {
		s.ext.registered[id] = err.Error()
		return "", err
	}
	s.ext.registered[id] = ""
	return id, nil
}

func loadExtensionFont(dir, path, name string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.Open(filepath.FromSlash(path))
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 8<<20+1))
	if err != nil {
		return err
	}
	if len(data) > 8<<20 {
		return errors.New("字体文件超过 8 MiB")
	}
	return ui.RegisterFont(data, name)
}

func (s *Shell) extensionText(key, fallback string) string {
	selected := s.choice("language")
	if selected != "" {
		for _, r := range s.extensions() {
			for _, l := range r.Contributes.Languages {
				if s.extensionSelected(r, "language", r.Name+"#"+l.Locale) && l.Strings[key] != "" {
					return l.Strings[key]
				}
			}
		}
	}
	return fallback
}

func (s *Shell) extensionOptions(c *ui.Context, pal *palette, r host.Installed) {
	x := r.Contributes
	if x == nil || !s.localExtensions() {
		return
	}
	if text := describeContributions(x); text != "" {
		ui.Text(c, text).FontSize(12).Selectable().TextColor(c.Theme().TextMuted)
	}
	ui.Row(c).Gap(8).Wrap().Children(func() {
		choose := func(kind, title, id string, check func() error) {
			key := r.Name + "#" + id
			active := s.extensionSelected(r, kind, key)
			if active {
				title = "恢复默认 · " + title
			}
			if !smallButton(c.Key(kind+key), btnSecondary, title).Clicked() {
				return
			}
			if active {
				key = ""
			} else if check != nil {
				if err := check(); err != nil {
					s.notice = describe(err)
					return
				}
			}
			if r.SignedBy < 0 {
				if s.ext.temporary == nil {
					s.ext.temporary = map[string]string{}
				}
				if active {
					delete(s.ext.temporary, kind)
				} else {
					s.ext.temporary[kind] = key
				}
				return
			}
			if err := s.saveChoice(kind, key); err != nil {
				s.notice = describe(err)
				return
			}
			delete(s.ext.temporary, kind)
			s.ext.choices[kind] = key
		}
		for _, p := range x.Panels {
			if smallButton(c, btnSecondary, "打开 "+p.Title).Clicked() {
				s.page = panelPage(r.Name, p.ID)
			}
		}
		for _, t := range x.Themes {
			choose("theme", "主题 · "+t.Title, t.ID, nil)
		}
		for _, t := range x.Icons {
			choose("icons", "图标 · "+t.Title, t.ID, nil)
		}
		for _, l := range x.Languages {
			choose("language", "语言 · "+l.DisplayName, l.Locale, nil)
		}
		for _, f := range x.Fonts {
			choose("font", "代码字体 · "+f.Family, f.Family, func() error { _, err := s.extensionFont(r, f); return err })
		}
	})
}

var extensionIconNames = map[string]*ui.SVG{"code": icFileCode, "text": icFileText, "media": icFileMedia, "data": icFileData, "style": icFileStyle, "config": icFileConfig, "web": icFileWeb, "archive": icFileArchive, "pdf": icFilePDF}

func (p *palette) fileIcon(path string) *ui.SVG {
	if len(p.pluginIcons) > 0 {
		name := strings.ToLower(filepath.Base(path))
		best := ""
		for ext := range p.pluginIcons {
			if len(ext) > len(best) && strings.HasSuffix(name, ext) {
				best = ext
			}
		}
		if icon := extensionIconNames[p.pluginIcons[best]]; icon != nil {
			return icon
		}
	}
	return fileIcon(path)
}

// A dev directory never inherits the saved selection of an uninstalled
// signed package of the same name.
func (s *Shell) extensionSelected(r host.Installed, kind, key string) bool {
	if r.SignedBy < 0 {
		return s.ext.temporary[kind] == key
	}
	return s.choice(kind) == key
}
