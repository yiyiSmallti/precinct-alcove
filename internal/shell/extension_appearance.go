package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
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

// loadExtensionChoices reads the saved choices once, off the UI thread and
// before the window's first frame (reload).
func (s *Shell) loadExtensionChoices() {
	s.mu.Lock()
	loaded := s.ext.choices != nil
	s.mu.Unlock()
	if loaded {
		return
	}
	choices := map[string]string{}
	var values map[string]json.RawMessage
	if path := s.extensionPrefs(); path != "" && fsutil.ReadJSON(path, &values) == nil {
		for k, b := range values {
			var key string
			if json.Unmarshal(b, &key) == nil {
				choices[k] = key
			}
		}
	}
	s.post(func() {
		if s.ext.choices == nil {
			s.ext.choices = choices
		}
	})
}

// applyChoice uses key for kind and keeps it; key is "" for the default. The
// font file is read, and the choice written, off the UI thread.
func (s *Shell) applyChoice(r host.Installed, kind, key string, font *pkg.Font) {
	if r.SignedBy < 0 {
		if s.ext.temporary == nil {
			s.ext.temporary = map[string]string{}
		}
		if key == "" {
			delete(s.ext.temporary, kind)
		} else {
			s.ext.temporary[kind] = key
		}
		return
	}
	if s.ext.applying {
		return
	}
	s.ext.applying = true
	load := key != "" && font != nil && font.Path != "" && s.extensionFontUnread(r, *font)
	go func() {
		var err error
		if load {
			err = loadExtensionFont(r, *font)
		}
		if err == nil {
			err = s.saveChoice(kind, key)
		}
		s.post(func() {
			s.ext.applying = false
			if err != nil {
				s.notice = describe(err)
				return
			}
			if load {
				s.fontState(fontFamily(r, *font)).ready = true
			}
			delete(s.ext.temporary, kind)
			if s.ext.choices == nil {
				s.ext.choices = map[string]string{}
			}
			s.ext.choices[kind] = key
		})
	}()
}

func (s *Shell) extensionFontUnread(r host.Installed, f pkg.Font) bool {
	st := s.ext.fonts[fontFamily(r, f)]
	return st == nil || !st.ready
}

func (s *Shell) choice(kind string) string {
	if v, ok := s.ext.temporary[kind]; ok {
		return v
	}
	return s.ext.choices[kind]
}

func (s *Shell) extensionTheme(c *ui.Context) *palette {
	ap, icons := s.extensionAppearance()
	pal := useThemeThemes(c, ap, s.settings.CustomThemes)
	pal.pluginIcons = icons
	s.chatTheme(pal)
	routed := s.routeLinks(c, pal)
	routed.md.Block = s.linkHookFor(routed.md)
	return routed
}

// extensionAppearance is the window's appearance with what was chosen from
// plugins in place of its own, and the file icons chosen.
func (s *Shell) extensionAppearance() (ap app.Appearance, icons map[string]string) {
	ap = s.settings.Appearance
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
				if name := s.extensionFont(r, f); name != "" {
					ap.CodeFont = name
				}
			}
		}
	}
	return ap, icons
}

type extensionFontState struct{ ready bool }

func fontFamily(r host.Installed, f pkg.Font) string {
	if f.Path == "" {
		return f.Family
	}
	return r.Name + "#" + r.SHA256 + "#" + f.Family
}

// extensionFont is the family to draw with, "" while its file is being read
// (a frame must not wait for it) or when it cannot be used.
func (s *Shell) extensionFont(r host.Installed, f pkg.Font) string {
	id := fontFamily(r, f)
	if f.Path == "" {
		return id
	}
	if st := s.ext.fonts[id]; st != nil {
		if st.ready {
			return id
		}
		return ""
	}
	st := s.fontState(id)
	go func() {
		err := loadExtensionFont(r, f)
		s.post(func() {
			st.ready = st.ready || err == nil
			if err != nil {
				s.extensionLog(r.Name + " · 字体没有载入：" + describe(err))
			}
		})
	}()
	return ""
}

func (s *Shell) fontState(id string) *extensionFontState {
	if s.ext.fonts == nil {
		s.ext.fonts = map[string]*extensionFontState{}
	}
	if s.ext.fonts[id] == nil {
		s.ext.fonts[id] = &extensionFontState{}
	}
	return s.ext.fonts[id]
}

// loadExtensionFont reads and registers a package's font file, off the UI
// thread.
func loadExtensionFont(r host.Installed, f pkg.Font) error {
	if r.SignedBy < 0 || r.StoreDir == "" {
		return errors.New("字体文件必须来自已签名插件")
	}
	root, err := os.OpenRoot(r.StoreDir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.Open(filepath.FromSlash(f.Path))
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
	return ui.RegisterFont(data, fontFamily(r, f))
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
		choose := func(kind, title, id string, font *pkg.Font) {
			key := r.Name + "#" + id
			if s.extensionSelected(r, kind, key) {
				key, title = "", fmt.Sprintf(tx("恢复默认 · %s"), title)
			}
			if usableButton(c.Key(kind+r.Name+"#"+id), btnSecondary, title, !s.ext.applying).Clicked() {
				s.applyChoice(r, kind, key, font)
			}
		}
		if r.ShownFor(s.ownerHere()) {
			for _, p := range x.Pages {
				if smallButton(c.Key("page#"+p.ID), btnSecondary, fmt.Sprintf(tx("打开 %s"), p.Title)).Clicked() {
					s.page = webPageID(r.Name, p.ID)
				}
			}
		}
		for _, p := range x.Panels {
			if smallButton(c, btnSecondary, fmt.Sprintf(tx("打开 %s"), p.Title)).Clicked() {
				s.page = panelPage(r.Name, p.ID)
			}
		}
		for _, t := range x.Themes {
			choose("theme", fmt.Sprintf(tx("主题 · %s"), t.Title), t.ID, nil)
		}
		for _, t := range x.Icons {
			choose("icons", fmt.Sprintf(tx("图标 · %s"), t.Title), t.ID, nil)
		}
		for _, l := range x.Languages {
			choose("language", fmt.Sprintf(tx("语言 · %s"), l.DisplayName), l.Locale, nil)
		}
		for _, f := range x.Fonts {
			choose("font", fmt.Sprintf(tx("代码字体 · %s"), f.Family), f.Family, &f)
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
