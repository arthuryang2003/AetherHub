# Assemble an INTERNAL/OWNER-REVIEW Windows base setup. This never signs,
# promotes, executes the input, connects to vendors, or mutates startup.
[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$Go,
    [Parameter(Mandatory=$true)][string]$NodeExe,
    [Parameter(Mandatory=$true)][string]$NodeSha256,
    [Parameter(Mandatory=$true)][string]$TermsFile,
    [Parameter(Mandatory=$true)][string]$TermsSha256,
    [Parameter(Mandatory=$true)][ValidatePattern('^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$')][string]$Version,
    [Parameter(Mandatory=$true)][string]$TermsVersion,
    [Parameter(Mandatory=$true)][string]$OutDir
)
$ErrorActionPreference = 'Stop'
$utf8 = New-Object System.Text.UTF8Encoding($false, $true)

function Get-PlainFile([string]$literal) {
    if ($literal -notmatch '^[A-Za-z]:\\' -or $literal.IndexOf(':', 2) -ge 0) { throw 'Inputs must be absolute local drive-letter paths.' }
    $item = Get-Item -LiteralPath $literal -ErrorAction Stop
    if ($item.PSIsContainer -or ($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint)) { throw 'Expected a plain local input file.' }
    $path = $item.Directory
    while ($null -ne $path) {
        if ($path.Attributes -band [System.IO.FileAttributes]::ReparsePoint) { throw 'Reparse parents are not supported.' }
        $path = $path.Parent
    }
    if ((New-Object System.IO.DriveInfo($item.PSDrive.Root)).DriveType -ne 'Fixed') { throw 'Only fixed local disks are supported.' }
    return $item
}
function File-Digest([string]$literal) { return (Get-FileHash -Algorithm SHA256 -LiteralPath $literal).Hash.ToLowerInvariant() }
function Confirm-Input([System.IO.FileInfo]$item, [string]$pin) {
    if ($pin -cnotmatch '^[0-9a-f]{64}$' -or (File-Digest $item.FullName) -cne $pin) { throw 'Independently reviewed input SHA-256 did not match.' }
}

if ($TermsVersion -cnotmatch '^[a-z0-9][a-z0-9.-]{0,63}$') { throw 'Invalid reviewed terms version.' }
$compiler = Get-PlainFile $Go
$node = Get-PlainFile $NodeExe
$terms = Get-PlainFile $TermsFile
Confirm-Input $node $NodeSha256
Confirm-Input $terms $TermsSha256
if ($node.Length -lt 1 -or $node.Length -gt 134217728 -or $terms.Length -lt 1 -or $terms.Length -gt 32768) { throw 'Payload or terms length is out of range.' }
$termsBytes = [System.IO.File]::ReadAllBytes($terms.FullName)
$decoded = $utf8.GetString($termsBytes)
if ([string]::IsNullOrWhiteSpace($decoded) -or $decoded[0] -eq [char]0xFEFF) { throw 'Terms require nonempty UTF-8 without a BOM.' }
foreach ($ch in $decoded.ToCharArray()) {
    if (([char]::IsControl($ch) -and $ch -notin @([char]9,[char]10,[char]13)) -or [char]::GetUnicodeCategory($ch) -eq 'Format') { throw 'Terms contain hidden or unsupported text.' }
}
if ($OutDir -notmatch '^[A-Za-z]:\\' -or $OutDir.IndexOf(':', 2) -ge 0 -or (Test-Path -LiteralPath $OutDir)) { throw 'Provide a fresh absolute local output directory; no replacement is allowed.' }
$parent = Get-Item -LiteralPath ([System.IO.Path]::GetDirectoryName($OutDir.TrimEnd('\')))
for ($p = $parent; $null -ne $p; $p = $p.Parent) {
    if ($p -isnot [System.IO.DirectoryInfo] -or ($p.Attributes -band [System.IO.FileAttributes]::ReparsePoint)) { throw 'Output parent must be a plain existing local directory.' }
}
if ((New-Object System.IO.DriveInfo($parent.PSDrive.Root)).DriveType -ne 'Fixed') { throw 'Output must be on a fixed local disk.' }
$root = (New-Item -ItemType Directory -Path $OutDir).FullName
$work = (New-Item -ItemType Directory -Path (Join-Path $root 'review-source')).FullName
$src = Join-Path $PSScriptRoot 'cmd\setup-base'
$cmdRoot = (New-Item -ItemType Directory -Path (Join-Path $work 'cmd')).FullName
$setup = (New-Item -ItemType Directory -Path (Join-Path $cmdRoot 'setup-base')).FullName
$bundle = (New-Item -ItemType Directory -Path (Join-Path $setup 'bundle')).FullName
$env:GOTOOLCHAIN='local'; $env:GOPROXY='off'; $env:GOSUMDB='off'; $env:GOWORK='off'; $env:GOENV='off'; $env:GOFLAGS=''; $env:GOVCS='*:off'; $env:CGO_ENABLED='0'; $env:GOOS='windows'; $env:GOARCH='amd64'
$goModule = Get-PlainFile (Join-Path $PSScriptRoot 'go.mod')
Copy-Item -LiteralPath $goModule.FullName -Destination (Join-Path $work 'go.mod')
$copied = @('go.mod')
foreach ($file in (Get-ChildItem -LiteralPath $src -File -Filter '*.go' | Sort-Object Name)) {
    $checked = Get-PlainFile $file.FullName
    Copy-Item -LiteralPath $checked.FullName -Destination (Join-Path $setup $checked.Name)
    $copied += 'cmd/setup-base/' + $checked.Name
}
$app = Join-Path $bundle 'AetherHubNode.exe'
$termsStaged = Join-Path $bundle 'windows-terms.txt'
Copy-Item -LiteralPath $node.FullName -Destination $app
Copy-Item -LiteralPath $terms.FullName -Destination $termsStaged
Confirm-Input (Get-Item -LiteralPath $app) $NodeSha256
Confirm-Input (Get-Item -LiteralPath $termsStaged) $TermsSha256
$inputManifest = [ordered]@{version=$Version; profile='base'; terms_version=$TermsVersion; terms_sha256=$TermsSha256; payload_sha256=$NodeSha256; payload_size=(Get-Item -LiteralPath $app).Length}
[System.IO.File]::WriteAllText((Join-Path $bundle 'bundle.json'), ($inputManifest | ConvertTo-Json -Compress), $utf8)
$copied += @('cmd/setup-base/bundle/AetherHubNode.exe','cmd/setup-base/bundle/windows-terms.txt','cmd/setup-base/bundle/bundle.json')
$sourceRecord = Join-Path $root 'SETUP-SOURCE.SHA256'
$lines = @($copied | Sort-Object | ForEach-Object { "$(File-Digest (Join-Path $work $_))  $_" })
[System.IO.File]::WriteAllText($sourceRecord, (($lines -join "`n") + "`n"), $utf8)
$art = (New-Item -ItemType Directory -Path (Join-Path $root 'owner-review-only')).FullName
$target = Join-Path $art 'aether-node-windows-amd64.exe'
Push-Location -LiteralPath $work
try {
    & $compiler.FullName build '-trimpath' '-buildvcs=false' '-tags' 'aetherhub_setup_gui,aetherhub_setup_bundle' '-ldflags' '-H windowsgui -s -w' '-o' $target './cmd/setup-base'
    if ($LASTEXITCODE -ne 0) { throw 'Bundled setup build failed.' }
} finally { Pop-Location }
if ((Get-Item -LiteralPath $target).Length -gt (16 * 1024 * 1024)) { throw 'Installer exceeds the protected Windows download size cap; do not publish.' }
$termsOutput = Join-Path $art 'windows-terms.txt'
Copy-Item -LiteralPath $termsStaged -Destination $termsOutput
Confirm-Input (Get-Item -LiteralPath $termsOutput) $TermsSha256
$record = [ordered]@{status='unsigned_owner_review_only'; version=$Version; profile='base'; terms_version=$TermsVersion; terms_sha256=$TermsSha256; payload_sha256=$NodeSha256; payload_size=(Get-Item -LiteralPath $app).Length; package_sha256=(File-Digest $target); package_size=(Get-Item -LiteralPath $target).Length; setup_source_sha256=(File-Digest $sourceRecord)}
[System.IO.File]::WriteAllText((Join-Path $root 'BASE-SETUP-RECORD.json'), ($record | ConvertTo-Json), $utf8)
$record | ConvertTo-Json
