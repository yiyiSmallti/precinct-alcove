package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// DesktopNotification describes a native desktop notification request.
type DesktopNotification struct {
	ID       string
	Title    string
	Subtitle string
	Body     string
	Group    string
	Silent   bool
	OnClick  func()
}

const windowsToastScript = `
$title = [System.Security.SecurityElement]::Escape($env:ALCOVE_NOTIFY_TITLE)
$body = [System.Security.SecurityElement]::Escape($env:ALCOVE_NOTIFY_BODY)
$silent = $env:ALCOVE_NOTIFY_SILENT -eq '1'
try {
  [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
  [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
  $audio = if ($silent) { '<audio silent="true"/>' } else { '' }
  $xml = "<toast><visual><binding template='ToastText02'><text id='1'>$title</text><text id='2'>$body</text></binding></visual>$audio</toast>"
  $doc = New-Object Windows.Data.Xml.Dom.XmlDocument
  $doc.LoadXml($xml)
  $toast = [Windows.UI.Notifications.ToastNotification]::new($doc)
  $appId = '{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe'
  [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($appId).Show($toast)
} catch {
  Add-Type -AssemblyName System.Windows.Forms
  Add-Type -AssemblyName System.Drawing
  $n = New-Object System.Windows.Forms.NotifyIcon
  $n.Icon = [System.Drawing.SystemIcons]::Information
  $n.BalloonTipTitle = $env:ALCOVE_NOTIFY_TITLE
  $n.BalloonTipText = $env:ALCOVE_NOTIFY_BODY
  $n.Visible = $true
  $n.ShowBalloonTip(5000)
  Start-Sleep -Milliseconds 300
  $n.Dispose()
}
`

func normalizeDesktopNotification(req DesktopNotification) (title, subtitle, body string) {
	title = strings.TrimSpace(req.Title)
	subtitle = strings.TrimSpace(req.Subtitle)
	body = strings.TrimSpace(req.Body)
	if title == "" {
		title = "Alcove"
	}
	if body == "" && subtitle != "" {
		body, subtitle = subtitle, ""
	}
	return title, subtitle, body
}

func windowsToastCommand(ctx context.Context, title, subtitle, body string, silent bool) *exec.Cmd {
	fullBody := body
	if subtitle != "" {
		if fullBody != "" {
			fullBody = subtitle + "\n" + fullBody
		} else {
			fullBody = subtitle
		}
	}
	silentVal := "0"
	if silent {
		silentVal = "1"
	}
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-Command", windowsToastScript,
	)
	cmd.Env = append(os.Environ(),
		"ALCOVE_NOTIFY_TITLE="+title,
		"ALCOVE_NOTIFY_BODY="+fullBody,
		"ALCOVE_NOTIFY_SILENT="+silentVal,
	)
	hideWindow(cmd)
	return cmd
}

func darwinOsascriptCommand(ctx context.Context, title, subtitle, body string, silent bool) *exec.Cmd {
	soundClause := ""
	if !silent {
		soundClause = ` sound name "default"`
	}
	if subtitle != "" {
		script := fmt.Sprintf(`on run argv
 display notification (item 1 of argv) with title (item 2 of argv) subtitle (item 3 of argv)%s
end run`, soundClause)
		return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, "--", body, title, subtitle)
	}
	script := fmt.Sprintf(`on run argv
 display notification (item 1 of argv) with title (item 2 of argv)%s
end run`, soundClause)
	return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, "--", body, title)
}

func desktopAlertWithOptions(req DesktopNotification) error {
	title, subtitle, body := normalizeDesktopNotification(req)
	if body == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		return darwinOsascriptCommand(ctx, title, subtitle, body, req.Silent).Run()
	case "windows":
		return windowsToastCommand(ctx, title, subtitle, body, req.Silent).Run()
	case "linux":
		fullBody := body
		if subtitle != "" {
			fullBody = subtitle + "\n" + body
		}
		return exec.CommandContext(ctx, "notify-send", "--", title, fullBody).Run()
	default:
		return nil
	}
}
