[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][ValidateSet('fresh', 'upgrade')][string]$Scenario,
    [Parameter(Mandatory = $true)][string]$Installers,
    [Parameter(Mandatory = $true)][string]$Report
)

$ErrorActionPreference = 'Stop'
New-Item -Type Directory -Path $Report -Force | Out-Null
Start-Transcript -Path (Join-Path $Report 'acceptance.txt') | Out-Null
$app = $null
$expected = @('github-cli', 'gitlab-cli', 'feishu-cli', 'wecom-cli', 'tmeet-cli', 'dingtalk-cli')
$expectedCopy = @{
    'github-cli' = '管理 GitHub 仓库、议题和拉取请求，查看工作流运行记录。'
    'gitlab-cli' = '查看 GitLab 合并请求和流水线，支持 GitLab.com 和自建实例。'
    'feishu-cli' = '读取飞书文档，查询消息、日程和任务。'
    'wecom-cli' = '查询企业微信通讯录、日程和待办，读取企业文档。'
    'tmeet-cli' = '预约腾讯会议，查看参会记录、录制、转写和会议纪要。'
    'dingtalk-cli' = '查询钉钉消息、日程和审批，读取文档与待办。'
}
$official = 'https://yiyismallti.github.io/alcove-releases/plugins/index.json'
$data = Join-Path $env:LOCALAPPDATA 'Alcove'
$program = Join-Path $env:LOCALAPPDATA 'Programs\Alcove'
$exe = Join-Path $program 'Alcove.exe'
$uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\com.precinct.alcove'

Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes,System.Drawing
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class MarketWin {
    [DllImport("user32.dll")] public static extern bool ShowWindowAsync(IntPtr handle, int command);
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr handle);
    [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
    [DllImport("user32.dll")] public static extern void mouse_event(uint flags, uint x, uint y, int data, UIntPtr extra);
}
'@

function Wait-For([string]$Purpose, [int]$Seconds, [scriptblock]$Probe) {
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        $result = & $Probe
        if ($result) { return $result }
        Start-Sleep -Milliseconds 600
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Timed out waiting for $Purpose"
}

function Invoke-Installer([string]$Version) {
    $file = Join-Path $Installers "alcove-setup-$Version-amd64.exe"
    $pin = ((Get-Content "$file.sha256" -Raw).Trim() -split '\s+')[0]
    $hash = (Get-FileHash $file -Algorithm SHA256).Hash
    if ($hash -ne $pin) { throw "Installer hash mismatch for $Version" }
    $setup = Start-Process -FilePath $file -ArgumentList '/S' -PassThru
    if (-not $setup.WaitForExit(240000)) {
        $setup.Kill()
        throw "Installer timed out for $Version"
    }
    if ($setup.ExitCode -ne 0) { throw "Installer $Version exited with $($setup.ExitCode)" }
    $entry = Get-ItemProperty $uninstallKey
    if ($entry.DisplayVersion -ne $Version -or $entry.InstallLocation.TrimEnd('\') -ne $program) {
        throw "Wrong installed metadata: $($entry.DisplayVersion), $($entry.InstallLocation)"
    }
    if (-not (Test-Path $exe)) { throw "Installed executable is missing for $Version" }
    $binaryVersion = [Diagnostics.FileVersionInfo]::GetVersionInfo($exe).ProductVersion
    if ($binaryVersion -notmatch ('^' + [regex]::Escape($Version) + '(\.0)?$')) {
        throw "Wrong executable version: $binaryVersion"
    }
    Write-Host "Installed $Version with NSIS. SHA-256 $hash"
}

function Get-Root($Process) {
    $Process.Refresh()
    if ($Process.HasExited) { throw "Alcove exited early with $($Process.ExitCode)" }
    $window = [IntPtr]$Process.MainWindowHandle
    if ($window -eq [IntPtr]::Zero) { return $null }
    return [System.Windows.Automation.AutomationElement]::FromHandle($window)
}

function Get-Elements($Root) {
    try {
        return $Root.FindAll(
            [System.Windows.Automation.TreeScope]::Descendants,
            [System.Windows.Automation.Condition]::TrueCondition
        )
    } catch [System.Windows.Automation.ElementNotAvailableException] {
        return @()
    }
}

function Get-Names($Root) {
    foreach ($element in (Get-Elements $Root)) {
        try {
            if ($element.Current.Name) { $element.Current.Name }
        } catch [System.Windows.Automation.ElementNotAvailableException] {}
    }
}

function Click-Button($Element) {
    $pattern = $null
    if ($Element.TryGetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern, [ref]$pattern)) {
        ([System.Windows.Automation.InvokePattern]$pattern).Invoke()
        return
    }
    $rect = $Element.Current.BoundingRectangle
    if ($rect.IsEmpty) { throw "Market navigation button has no clickable bounds" }
    [void][MarketWin]::SetCursorPos([int]($rect.Left + $rect.Width / 2), [int]($rect.Top + $rect.Height / 2))
    [MarketWin]::mouse_event(2, 0, 0, 0, [UIntPtr]::Zero)
    [MarketWin]::mouse_event(4, 0, 0, 0, [UIntPtr]::Zero)
}

function Open-Market($Process) {
    $root = Wait-For 'the native Alcove window' 90 { Get-Root $Process }
    [void][MarketWin]::ShowWindowAsync([IntPtr]$Process.MainWindowHandle, 3)
    [void][MarketWin]::SetForegroundWindow([IntPtr]$Process.MainWindowHandle)
    $nav = Wait-For 'the plugin market navigation button' 210 {
        foreach ($element in (Get-Elements $root)) {
            try {
                $c = $element.Current
                if ($c.Name -like '插件市场*' -and $c.ControlType -eq [System.Windows.Automation.ControlType]::Button) {
                    return $element
                }
            } catch [System.Windows.Automation.ElementNotAvailableException] {}
        }
        return $null
    }
    Click-Button $nav
    return $root
}

function Save-Picture($Root, [string]$Name) {
    # Evidence only. A display that prevents screenshots can still expose
    # the native accessibility tree, which is checked independently.
    try {
        $r = $Root.Current.BoundingRectangle
        $image = New-Object Drawing.Bitmap ([int]$r.Width), ([int]$r.Height)
        $graphics = [Drawing.Graphics]::FromImage($image)
        try {
            $graphics.CopyFromScreen([int]$r.Left, [int]$r.Top, 0, 0, $image.Size)
            $image.Save((Join-Path $Report "$Name.png"), [Drawing.Imaging.ImageFormat]::Png)
        } finally {
            $graphics.Dispose()
            $image.Dispose()
        }
    } catch {
        Write-Warning "Screenshot unavailable: $_"
    }
}

function Assert-NoSavedIndex {
    $hash = [Security.Cryptography.SHA256]::Create()
    try {
        $bytes = $hash.ComputeHash([Text.Encoding]::UTF8.GetBytes('@precinct/dovetail'))
        $ns = [BitConverter]::ToString($bytes).Replace('-', '').ToLowerInvariant()
        $setting = Join-Path $data "plugins\settings\$ns.json"
        if (Test-Path $setting) {
            $index = (Get-Content -Raw $setting | ConvertFrom-Json).value.index
            if (-not [string]::IsNullOrWhiteSpace($index)) { throw 'An index was explicitly persisted' }
        }
    } finally {
        $hash.Dispose()
    }
}

function Assert-OfficialMarket($Root, [string]$Picture) {
    $foundCopy = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $items = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $deadline = [DateTime]::UtcNow.AddSeconds(100)
    $count = 0
    do {
        $names = @(Get-Names $Root)
        $names | Set-Content -Encoding UTF8 (Join-Path $Report 'market-elements.txt')
        foreach ($name in $expected) {
            if ($names -contains $name -or ($names -match [regex]::Escape("@precinct/$name"))) {
                [void]$items.Add($name)
            }
            if ($names -match [regex]::Escape($expectedCopy[$name])) {
                [void]$foundCopy.Add($name)
            }
        }
        if ($items.Count -eq $expected.Count -and $foundCopy.Count -eq $expected.Count -and
                ($names -match '最新 0\.1\.1')) {
            Save-Picture $Root $Picture
            Write-Host "Official market entries: $([string]::Join(', ', [string[]]@($items)))"
            return
        }
        # If the toolkit exposes only visible rows, inspect successive
        # viewports after the catalog has started rendering.
        if ($items.Count -gt 0 -and $count -lt 5) {
            if ($count -eq 0) { Save-Picture $Root "$Picture-top" }
            $r = $Root.Current.BoundingRectangle
            [void][MarketWin]::SetCursorPos([int]($r.Left + $r.Width * 0.72), [int]($r.Top + $r.Height * 0.74))
            [MarketWin]::mouse_event(0x0800, 0, 0, -350, [UIntPtr]::Zero)
            $count++
        }
        Start-Sleep -Seconds 1
    } while ([DateTime]::UtcNow -lt $deadline)
    $missing = $expected | Where-Object { -not $items.Contains($_) }
    $missingCopy = $expected | Where-Object { -not $foundCopy.Contains($_) }
    throw "Market data is incomplete. Missing entries: $($missing -join ', '). Missing Chinese descriptions: $($missingCopy -join ', ')."
}

try {
    if (-not [Environment]::Is64BitOperatingSystem -or $env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {
        throw 'An x64 Windows worker is required'
    }
    Write-Host "Windows $([Environment]::OSVersion.Version), $env:PROCESSOR_ARCHITECTURE, process session $((Get-Process -Id $PID).SessionId)"
    if ((Test-Path $data) -or (Test-Path $exe)) { throw 'The worker already contains Alcove state' }

    $priorIdentity = $null
    if ($Scenario -eq 'upgrade') {
        Invoke-Installer '0.1.3'
        $app = Start-Process -FilePath $exe -PassThru
        $oldWindow = Open-Market $app
        Assert-OfficialMarket $oldWindow 'market-before-upgrade'
        Assert-NoSavedIndex
        $priorIdentity = (Get-FileHash (Join-Path $data 'identity.json') -Algorithm SHA256).Hash
        Stop-Process -Id $app.Id
        $app.WaitForExit()
        $app = $null
    }
    Invoke-Installer '0.1.4'
    $app = Start-Process -FilePath $exe -PassThru
    $window = Open-Market $app
    Assert-OfficialMarket $window "market-$Scenario"
    Assert-NoSavedIndex
    if ($priorIdentity -and (Get-FileHash (Join-Path $data 'identity.json') -Algorithm SHA256).Hash -ne $priorIdentity) {
        throw 'The upgrade did not retain the installed app identity'
    }
    [pscustomobject]@{
        scenario = $Scenario
        version = '0.1.4'
        architecture = $env:PROCESSOR_ARCHITECTURE
        officialIndex = $official
        entries = $expected
        pluginVersion = '0.1.1'
        descriptions = $expectedCopy
        indexManuallySet = $false
        result = 'PASS'
    } | ConvertTo-Json | Set-Content -Encoding UTF8 (Join-Path $Report 'result.json')
    Write-Host "PASS Windows x64 $Scenario, all six entries without entering an index"
} catch {
    if ($app -and -not $app.HasExited) {
        try {
            $root = Get-Root $app
            if ($root) {
                Get-Names $root | Set-Content -Encoding UTF8 (Join-Path $Report 'failure-elements.txt')
                Save-Picture $root "market-$Scenario-failure"
            }
        } catch {}
    }
    $log = Join-Path $data 'logs\alcove.log'
    if (Test-Path $log) { Get-Content $log -Tail 80 | Set-Content (Join-Path $Report 'alcove-tail.txt') }
    throw
} finally {
    if ($app -and -not $app.HasExited) { Stop-Process -Id $app.Id -ErrorAction SilentlyContinue }
    Stop-Transcript | Out-Null
}
