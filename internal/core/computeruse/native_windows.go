package computeruse

import (
	"context"
	_ "embed"
	"encoding/base64"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

//go:embed desktop.cs
var desktopSource []byte

// Neither the request nor the source goes in a command line, environment,
// or workspace file. Only the embedded type is compiled, never MCP input.
const bootstrap = `
$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
$utf=[Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding=$utf
$source=$utf.GetString([Convert]::FromBase64String([Console]::ReadLine()))
$request=$utf.GetString([Convert]::FromBase64String([Console]::ReadLine()))
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes,WindowsBase,System.Drawing,System.Web.Extensions
$refs=@('System.dll','System.Core.dll','System.Drawing.dll','System.Web.Extensions.dll',
 [System.Windows.Automation.AutomationElement].Assembly.Location,
 [System.Windows.Automation.AutomationIdentifier].Assembly.Location,
 [System.Windows.Rect].Assembly.Location)
Add-Type -TypeDefinition $source -ReferencedAssemblies $refs
[Console]::Write([AlcoveDesktop]::Run($request))
`

func command(ctx context.Context, raw []byte) (*exec.Cmd, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", bootstrap)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString(desktopSource) + "\n" + base64.StdEncoding.EncodeToString(raw) + "\n")
	return cmd, nil
}

func runNative(ctx context.Context, q Request, raw []byte) (Result, error) {
	cmd, err := command(ctx, raw)
	if err != nil {
		return Result{}, err
	}
	r, err := readResult(ctx, cmd)
	if err != nil || q.Tool != "drag" {
		return r, err
	}
	return finishDrag(ctx, q.Target, r)
}
