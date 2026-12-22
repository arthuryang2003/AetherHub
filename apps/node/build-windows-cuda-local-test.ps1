[CmdletBinding()]
param([Parameter(Mandatory=$true)][string]$Go)

$ErrorActionPreference = 'Stop'
if ($env:OS -ne 'Windows_NT') { throw 'A Windows build host is required.' }
$compiler = Get-Item -LiteralPath $Go
if ($compiler -isnot [System.IO.FileInfo] -or $compiler.Name -ne 'go.exe') {
    throw 'Supply the reviewed local Go toolchain go.exe.'
}
$repo = (Get-Item -LiteralPath (Join-Path $PSScriptRoot '..\..')).FullName
$scratch = Join-Path $repo '.aether'
for ($p = Get-Item -LiteralPath $repo; $null -ne $p; $p = $p.Parent) {
    if ($p.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Repository parents must not be reparse points.' }
}
if (-not (Test-Path -LiteralPath $scratch)) { $null = New-Item -ItemType Directory -Path $scratch }
$tmp = Get-Item -LiteralPath $scratch -Force
if ($tmp -isnot [IO.DirectoryInfo] -or ($tmp.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw 'Expected a plain .aether output directory.'
}
$out = (New-Item -ItemType Directory -Path (Join-Path $scratch ('node-cuda-local-test-' + [guid]::NewGuid().ToString('N')))).FullName
$name = 'AetherHubNode-CUDA-UnsignedLocalTest.exe'
$exe = Join-Path $out $name
$tags = 'aetherhub_node_gui,aetherhub_node_internal_cuda,aetherhub_node_cuda_local_test'
$settings = @{
    GOTOOLCHAIN='local'; GOPROXY='off'; GOSUMDB='off'; GOWORK='off'; GOENV='off'; GOFLAGS=''; GOVCS='*:off';
    CGO_ENABLED='0'; GOOS='windows'; GOARCH='amd64'; GOAMD64='v1'; GOEXPERIMENT=''
}
$saved = @{}
Push-Location -LiteralPath $PSScriptRoot
try {
    foreach ($key in $settings.Keys) {
        $saved[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
        [Environment]::SetEnvironmentVariable($key, $settings[$key], 'Process')
    }
    & $compiler.FullName build -trimpath -buildvcs=false "-tags=$tags" '-ldflags=-H windowsgui -s -w' -o $exe .
    if ($LASTEXITCODE -ne 0) { throw 'First-party GUI build failed.' }
    $bytes = [IO.File]::ReadAllBytes($exe)
    if ($bytes.Length -lt 512 -or [BitConverter]::ToUInt16($bytes, 0) -ne 0x5a4d) { throw 'Expected a PE executable.' }
    $pe = [BitConverter]::ToInt32($bytes, 60)
    if ($pe -lt 64 -or $pe -gt ($bytes.Length - 176) -or [BitConverter]::ToUInt32($bytes, $pe) -ne 0x4550 -or
        [BitConverter]::ToUInt16($bytes, ($pe + 4)) -ne 0x8664 -or [BitConverter]::ToUInt16($bytes, ($pe + 24)) -ne 0x20b -or
        [BitConverter]::ToUInt16($bytes, ($pe + 92)) -ne 2 -or [BitConverter]::ToUInt64($bytes, ($pe + 168)) -ne 0) {
        throw 'Expected an AMD64 GUI PE with no embedded certificate table.'
    }
    if ((Get-AuthenticodeSignature -LiteralPath $exe).Status -ne 'NotSigned') { throw 'Expected an unsigned executable.' }
    $record = [ordered]@{
        purpose='UNSIGNED LOCAL TEST ONLY - DO NOT DISTRIBUTE'; file=$name; signature='NotSigned'; tags=$tags;
        sha256=(Get-FileHash -Algorithm SHA256 -LiteralPath $exe).Hash.ToLowerInvariant(); size_bytes=$bytes.Length
    }
    $record | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $out 'UNSIGNED-LOCAL-TEST.json') -Encoding ASCII
    Write-Output $out
} catch {
    Remove-Item -LiteralPath $exe -ErrorAction SilentlyContinue
    throw
} finally {
    Pop-Location
    foreach ($key in $saved.Keys) { [Environment]::SetEnvironmentVariable($key, $saved[$key], 'Process') }
}
