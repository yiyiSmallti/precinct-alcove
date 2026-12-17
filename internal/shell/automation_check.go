package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// autoEvery is a polling interval in words.
func autoEvery(d time.Duration) string {
	if d >= 2*time.Minute || d == time.Minute {
		return fmt.Sprintf(tx("%d 分钟"), int(d.Round(time.Minute).Minutes()))
	}
	return fmt.Sprintf(tx("%d 秒"), int(d.Seconds()))
}

// autoCheckWords is how an automation learns of its events at the moment.
func autoCheckWords(check app.AutoCheck) string {
	switch {
	case check.Live:
		return fmt.Sprintf(tx("实时接收，另外约每 %s核对一次"), autoEvery(check.Every))
	case check.Every > 0:
		return fmt.Sprintf(tx("约每 %s查一次"), autoEvery(check.Every))
	}
	return ""
}

// autoCheckHint is how often a GitHub or Linear event is looked for.
func autoCheckHint() string {
	return fmt.Sprintf(tx("Alcove 开着时约每 %s查一次，%d 分钟没有变化后约每 %s查一次，出错或接口用量不足时自动放慢。"),
		autoEvery(app.AutoPollFast), 10, autoEvery(app.AutoPollIdle))
}

// autoChecking is the part of the form on how events arrive.
func autoChecking(c *ui.Context, pal *palette, o *app.AutomationOptions) {
	github := strings.HasPrefix(o.Event, "github.")
	if !github && !strings.HasPrefix(o.Event, "linear.") {
		return
	}
	ui.Text(c, autoCheckHint()).FontSize(11.5).TextColor(pal.subtle)
	if !github {
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		toggle(c, &o.Realtime).Label(tx("实时接收"))
		ui.Text(c, tx("实时接收（需要仓库管理权限）")).FontSize(12).TextColor(pal.subtle)
	})
	if o.Realtime {
		ui.Text(c, tx("会用你的 gh 账号在这个仓库添加一个临时 Webhook，有动静几秒内就查。需先在终端运行 gh extension install cli/gh-webhook。GitHub 说明它用于测试，每个仓库同时只能有一个；连不上时仍按上面的间隔查。")).FontSize(11.5).TextColor(pal.subtle).Selectable()
	}
}
