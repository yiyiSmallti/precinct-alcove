package shell

import "github.com/egoist/mygo/ui"

// gitSettings draws the 工作区与 Git page.
func (s *Shell) gitSettings(c *ui.Context, pal *palette) {
	s.projectSettings(c, pal)
}

// gitSettingRows indexes what gitSettings draws.
func (s *Shell) gitSettingRows(add settingIndex) {
}
