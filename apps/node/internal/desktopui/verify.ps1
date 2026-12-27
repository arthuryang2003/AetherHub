param(
    [Parameter(Mandatory = $true)]
    [string] $Go,
    [switch] $SkipUIAutomation
)

$ErrorActionPreference = 'Stop'
$tool = (Get-Item -LiteralPath $Go).FullName
$root = $PSScriptRoot
$artifacts = Join-Path $root '.aether'
$evidence = Join-Path $artifacts 'evidence'
$tempDir = Join-Path $artifacts 'tmp'
New-Item -ItemType Directory -Force -Path $evidence, $tempDir | Out-Null
$log = Join-Path $evidence 'verify.log'
[IO.File]::WriteAllText($log, '')

# Local to this PowerShell process. Go writes all build and test data below .aether.
$env:CGO_ENABLED = '0'
$env:GOENV = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOWORK = 'off'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOFLAGS = '-buildvcs=false'
$env:GOCACHE = Join-Path $artifacts 'go-cache'
$env:GOPATH = Join-Path $artifacts 'go'
$env:GOMODCACHE = Join-Path $artifacts 'mod-cache'
$env:GOTELEMETRYDIR = Join-Path $artifacts 'telemetry'
$env:GOTMPDIR = $tempDir
$env:TEMP = $tempDir
$env:TMP = $tempDir
$env:AETHER_DESKTOPUI_EVIDENCE = '1'

function Write-Evidence([string] $Line) {
    Write-Host $Line
    [IO.File]::AppendAllText($log, $Line + [Environment]::NewLine)
}

function Invoke-LocalGo([string[]] $Arguments) {
    Write-Evidence ('> go ' + ($Arguments -join ' '))
    # Capture command stderr as text even on Windows PowerShell 5.1.
    $ErrorActionPreference = 'Continue'
    & $tool @Arguments 2>&1 | ForEach-Object { Write-Evidence ([string] $_) }
    if ($LASTEXITCODE -ne 0) {
        throw ('Go returned exit code ' + $LASTEXITCODE)
    }
}

function Test-PreviewUIAutomation([string] $State, [string] $Primary, [bool] $Enabled, [string] $Secondary) {
    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.FileName = Join-Path $artifacts 'preview.exe'
    $info.Arguments = "-state $State -exit-after 7s"
    $info.WorkingDirectory = $root
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.RedirectStandardOutput = $true
    $info.RedirectStandardError = $true
    $process = [Diagnostics.Process]::Start($info)
    try {
        for ($i = 0; $i -lt 40; $i++) {
            $process.Refresh()
            if ($process.MainWindowHandle -ne [IntPtr]::Zero) { break }
            if ($process.HasExited) { throw ('Preview exited: ' + $process.StandardError.ReadToEnd()) }
            Start-Sleep -Milliseconds 75
        }
        if ($process.MainWindowHandle -eq [IntPtr]::Zero) { throw 'Preview HWND was unavailable to UI Automation' }
        $window = [System.Windows.Automation.AutomationElement]::FromHandle($process.MainWindowHandle)
        $desktopID = [System.Windows.Automation.AutomationElement]::AutomationIdProperty
        $buttonType = [System.Windows.Automation.AutomationElement]::ControlTypeProperty
        $children = [System.Windows.Automation.TreeScope]::Descendants
        $expected = [ordered] @{
            '101' = $Primary
            '102' = $Secondary
            '103' = '最小化'
            '104' = '关闭'
        }
        foreach ($id in $expected.Keys) {
            $condition = [System.Windows.Automation.PropertyCondition]::new($desktopID, $id)
            $control = $window.FindFirst($children, $condition)
            if ($null -eq $control -or
                $control.GetCurrentPropertyValue($buttonType) -ne [System.Windows.Automation.ControlType]::Button -or
                $control.Current.Name -ne $expected[$id]) {
                $all = $window.FindAll($children, [System.Windows.Automation.Condition]::TrueCondition)
                foreach ($element in $all) {
                    Write-Evidence ("UIA descendant id='$($element.Current.AutomationId)' type='$($element.Current.ControlType.ProgrammaticName)' name='$($element.Current.Name)'")
                }
                throw "UIA button $id did not expose '$($expected[$id])' in preview state $State"
            }
            $expectedEnabled = $Enabled -or ($id -ne '101' -and ($id -ne '102' -or $State -ne 'cancelling'))
            if ($control.Current.IsEnabled -ne $expectedEnabled) {
                throw "UIA button $id reported unexpected enabled state in preview state $State"
            }
            Write-Evidence ("UIA $State Button $id name='$($control.Current.Name)' enabled=$($control.Current.IsEnabled)")
            if ($id -eq '101' -and $State -eq 'waiting') {
                $invoke = $control.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
                $invoke.Invoke()
                Start-Sleep -Milliseconds 120
            }
        }
        $process.CloseMainWindow() | Out-Null
        if (!$process.WaitForExit(8000)) { throw "Preview did not exit in state $State" }
        $output = $process.StandardOutput.ReadToEnd()
        if ($process.ExitCode -ne 0 -or ($State -eq 'waiting' -and [string]::IsNullOrWhiteSpace($output))) {
            throw ('Preview action failed: ' + $process.StandardError.ReadToEnd())
        }
        if ($State -eq 'waiting') {
            Write-Evidence 'UIA InvokePattern reached the preview-only action callback.'
        }
    } finally {
        if (!$process.HasExited) {
            $process.Kill()
            $process.WaitForExit()
        }
        $process.Dispose()
    }
}

Push-Location -LiteralPath $root
try {
    Invoke-LocalGo @('version')
    Invoke-LocalGo @('test', '-v', '-count=1', './...')
    Invoke-LocalGo @('vet', './...')
    Invoke-LocalGo @('build', '-trimpath', '-o', '.aether/preview.exe', './cmd/preview')
    if (!$SkipUIAutomation) {
        Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
        Test-PreviewUIAutomation 'waiting' '复制配对码并打开网页' $true '取消配对'
        Test-PreviewUIAutomation 'expired' '获取新配对码' $true '返回'
        Test-PreviewUIAutomation 'cancelling' '正在取消…' $false '取消配对'
    } else {
        Write-Evidence 'UI Automation skipped by request.'
    }
    Write-Evidence 'Verification complete.'
} catch {
    Write-Evidence ('FAIL: ' + $_.Exception.Message)
    throw
} finally {
    Pop-Location
}
