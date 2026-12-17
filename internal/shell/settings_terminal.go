package shell

import "github.com/egoist/mygo/ui"

// terminalPageSettings draws the 终端 page.
func (s *Shell) terminalPageSettings(c *ui.Context, pal *palette) {
	s.terminalSettings(c, pal)
}

// terminalSettingRows indexes what terminalPageSettings draws.
func (s *Shell) terminalSettingRows(add settingIndex) {
}
