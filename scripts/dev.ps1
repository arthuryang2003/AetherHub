# Local-only AetherHub launcher (Windows PowerShell 5.1+).
[CmdletBinding()]
param([string]$GoExecutable = 'go', [string]$PythonExecutable = 'python', [switch]$UseBuild)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$web = Join-Path $root 'apps/web'
$studio = Join-Path $root 'apps/studio'
$core = Join-Path $root 'services/core'
$agents = Join-Path $root 'services/agents'
$state = Join-Path $root '.aether'
$go = (Get-Command $GoExecutable -CommandType Application -ErrorAction Stop).Source
$python = (Get-Command $PythonExecutable -CommandType Application -ErrorAction Stop).Source
$node = (Get-Command node.exe -CommandType Application -ErrorAction Stop).Source
$npm = (Get-Command npm.cmd -CommandType Application -ErrorAction Stop).Source
$envKeys = 'PLATFORM_ORIGIN','CORE_URL','STUDIO_URL','ASSIST_URL','NEXT_PUBLIC_STUDIO_URL','RUNTIME_SECRET','LIVETALKING_URL','K1KN_API_KEY','K1KN_MODEL','GITHUB_TOKEN','PORT','HOST','STUDIO_STATE_PATH','STUDIO_ACCESS','CORE_ADDR','STATE_PATH','DATABASE_URL','CORE_INLINE_WORKER','AETHER_DEMO','AETHER_WEB_DIST_DIR','CORE_MODE','CORE_ACCOUNTS_FILE','HOPSAPI_API_KEY_FILE','HOPSAPI_MODEL','HOPSAPI_DAILY_MAX_REQUESTS'
$original = @{}
foreach ($key in $envKeys) { $original[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
$children = @()
function Invoke-Checked([string]$Directory,[string]$App,[string[]]$Arguments) {
    Push-Location $Directory
    try { & $App @Arguments; if ($LASTEXITCODE -ne 0) { throw "$App exited with status $LASTEXITCODE" } }
    finally { Pop-Location }
}
function Start-ServiceProcess([string]$Name,[string]$Directory,[string]$App,[string[]]$Arguments) {
    $params = @{
        FilePath = $App; WorkingDirectory = $Directory; NoNewWindow = $true; PassThru = $true
        RedirectStandardOutput = Join-Path $state "$Name.log"
        RedirectStandardError = Join-Path $state "$Name.err.log"
    }
    if ($Arguments.Count -gt 0) { $params.ArgumentList = $Arguments }
    Start-Process @params
}
try {
    $file = Join-Path $root '.env'
    if (Test-Path -LiteralPath $file) {
        foreach ($line in Get-Content -LiteralPath $file -Encoding UTF8) {
            if ($line -match '^\s*(?<key>[A-Z][A-Z0-9_]*)\s*=\s*(?<value>.*?)\s*$' -and $Matches.key -in $envKeys -and -not $original[$Matches.key]) {
                [Environment]::SetEnvironmentVariable($Matches.key, $Matches.value, 'Process')
            }
        }
    }
    $env:PLATFORM_ORIGIN = 'http://localhost:3000'
    $env:NEXT_PUBLIC_STUDIO_URL = 'http://127.0.0.1:3001'
    $env:CORE_URL = 'http://127.0.0.1:8080'
    $env:STUDIO_URL = 'http://127.0.0.1:3001'
    $env:ASSIST_URL = 'http://127.0.0.1:8100'
    $env:CORE_ADDR = '127.0.0.1:8080'
    $env:AETHER_DEMO = '1'
    $env:CORE_MODE = 'demo'
    $env:CORE_ACCOUNTS_FILE = $null
    $env:HOPSAPI_API_KEY_FILE = $null
    $env:HOPSAPI_MODEL = $null
    $env:HOPSAPI_DAILY_MAX_REQUESTS = $null
    $env:STATE_PATH = Join-Path $state 'core.json'
    $env:DATABASE_URL = $null
    $env:CORE_INLINE_WORKER = 'true'
    if (-not $env:RUNTIME_SECRET) {
        $bytes = New-Object byte[] 32
        $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
        try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
        $env:RUNTIME_SECRET = [Convert]::ToBase64String($bytes)
    }
    New-Item -ItemType Directory -Force $state | Out-Null
    $venvPython = Join-Path $agents '.venv/Scripts/python.exe'
    if (-not (Test-Path -LiteralPath $venvPython)) { Invoke-Checked $agents $python @('-m','venv','.venv') }
    Push-Location $agents
    try { & $venvPython -c 'import app, uvicorn' } finally { Pop-Location }
    if ($LASTEXITCODE -ne 0) { Invoke-Checked $agents $venvPython @('-m','pip','install','-r','requirements.txt') }
    if (-not (Test-Path -LiteralPath (Join-Path $web 'node_modules/next/dist/bin/next'))) { Invoke-Checked $web $npm @('ci') }
    Invoke-Checked $core $go @('build','-o',(Join-Path $state 'aether-api.exe'),'./cmd/api')
    if ($UseBuild) { Invoke-Checked $web $npm @('run','build') }
    elseif (-not $env:AETHER_WEB_DIST_DIR) { $env:AETHER_WEB_DIST_DIR = '.next-dev' }
    $children += Start-ServiceProcess agents $agents $venvPython @('-m','uvicorn','app:app','--host','127.0.0.1','--port','8100')
    foreach ($secret in 'K1KN_API_KEY','K1KN_MODEL','GITHUB_TOKEN') { [Environment]::SetEnvironmentVariable($secret, $null, 'Process') }
    $env:PORT = '3001'
    $env:HOST = '127.0.0.1'
    $env:STUDIO_ACCESS = 'both'
    $env:STUDIO_STATE_PATH = Join-Path $state 'studio.json'
    $children += Start-ServiceProcess studio $studio $node @('server.mjs')
    $children += Start-ServiceProcess core $core (Join-Path $state 'aether-api.exe') @()
    $env:RUNTIME_SECRET = $null
    $env:LIVETALKING_URL = $null
    $env:DATABASE_URL = $null
    $env:PORT = '3000'
    $mode = if ($UseBuild) { 'start' } else { 'dev' }
    $children += Start-ServiceProcess web $web $node @('node_modules/next/dist/bin/next',$mode,'-H','localhost','-p','3000')
    Write-Host 'AetherHub: http://localhost:3000  (Ctrl+C to stop; logs: .aether/)'
    while ($true) {
        foreach ($child in $children) {
            if ($child.HasExited) { throw "Service (PID $($child.Id)) stopped: $($child.ExitCode). See logs: $state" }
        }
        Start-Sleep -Milliseconds 1000
    }
} finally {
    foreach ($child in $children) {
        if (-not $child.HasExited) { Stop-Process -Id $child.Id -ErrorAction SilentlyContinue }
    }
    foreach ($key in $envKeys) { [Environment]::SetEnvironmentVariable($key, $original[$key], 'Process') }
}
