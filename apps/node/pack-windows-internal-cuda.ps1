# Reviewer-only offline packaging, never run by the end user. No signing/download/installation.
[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$Go,
    [Parameter(Mandatory=$true)][string]$ReviewedZip,
    [Parameter(Mandatory=$true)][string]$ReviewedMediaInventory,
    [Parameter(Mandatory=$true)][string]$OutDir
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2
$utf8 = New-Object Text.UTF8Encoding($false)
$zipPin = '8b80b3ce19f67f4b135486052ec53a6c7b541e54650dbf83cd88aa4a03c59304'
$nodePin = '1d562d67b8d18b94e9ca670296dbdfbd39ca1161b5c9a9c0e0efa60079a36273'
$seedPin = '76001cb6879b58af876f7b227a3cf9d868ffa90940f11b065c50e023cf81742f'
$mediaPin = '04af77c43fddffafedeba0fa40cd275430b7ad8fc93fbe7695afe74b83879fbf'
function Hash-File([string]$path) { return (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() }
function Assert-Local([string]$path, [bool]$file) {
    if ($path -notmatch '^[A-Za-z]:\\' -or $path.IndexOf(':', 2) -ge 0 -or [IO.Path]::GetFullPath($path) -cne $path) { throw 'Review inputs must use canonical physical local paths.' }
    $entry = Get-Item -LiteralPath $path
    if (($file -and $entry -isnot [IO.FileInfo]) -or (!$file -and $entry -isnot [IO.DirectoryInfo])) { throw 'Review input type mismatch.' }
    if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Review inputs may not be reparse points.' }
    $dir = $entry
    if ($file) { $dir = $entry.Directory }
    for (; $null -ne $dir; $dir = $dir.Parent) { if ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Review input ancestors may not be reparse points.' } }
    if ((New-Object IO.DriveInfo($entry.PSDrive.Root)).DriveType -ne 'Fixed') { throw 'Review inputs must be on a fixed local disk.' }
    return $entry
}
if ($OutDir -notmatch '^[A-Za-z]:\\' -or $OutDir.IndexOf(':',2) -ge 0 -or [IO.Path]::GetFullPath($OutDir) -cne $OutDir -or (Test-Path -LiteralPath $OutDir)) { throw 'A fresh canonical private output directory is required.' }
[void](Assert-Local ([IO.Path]::GetDirectoryName($OutDir)) $false)
$compiler = Assert-Local $Go $true
$zip = Assert-Local $ReviewedZip $true
$inv = Assert-Local $ReviewedMediaInventory $true
$terms = Assert-Local (Join-Path $PSScriptRoot 'cmd\setup\windows-cuda-internal-terms.txt') $true
if ($zip.Length -ne 8434667 -or $inv.Length -ne 136935 -or (Hash-File $inv.FullName) -cne $mediaPin) { throw 'Wrong independently reviewed CUDA ZIP or media inventory.' }
if ($terms.Length -gt 32768 -or !(Select-String -LiteralPath $terms.FullName -SimpleMatch 'NOT APPROVED FOR PUBLICATION' -Quiet)) { throw 'Missing internal-only terms poison.' }
$root = (New-Item -ItemType Directory -Path $OutDir).FullName
$work = (New-Item -ItemType Directory -Path (Join-Path $root 'review-source')).FullName
$setup = Join-Path $work 'cmd\setup'
$embedded = Join-Path $setup 'single-bundle'
[void][IO.Directory]::CreateDirectory($embedded)
[IO.File]::Copy((Assert-Local (Join-Path $PSScriptRoot 'go.mod') $true).FullName, (Join-Path $work 'go.mod'), $false)
foreach ($source in Get-ChildItem -LiteralPath (Join-Path $PSScriptRoot 'cmd\setup') -File -Filter '*.go') {
    $checked = Assert-Local $source.FullName $true
    [IO.File]::Copy($checked.FullName, (Join-Path $setup $checked.Name), $false)
}
$termsPath = Join-Path $embedded 'windows-terms.txt'
$invPath = Join-Path $embedded 'active.sha256'
[IO.File]::Copy($terms.FullName, $termsPath, $false)
[IO.File]::Copy($inv.FullName, $invPath, $false)
if ((Hash-File $invPath) -cne $mediaPin) { throw 'Media inventory changed while staging.' }
$termsPin = Hash-File $termsPath
if ($termsPin -cne 'e65b381ccfe754edce38aff7458e2d7a84863778e12ecedf1ea1412dda955970') { throw 'Unreviewed internal terms fixture.' }
Add-Type -AssemblyName System.IO.Compression
$stream = [IO.File]::Open($zip.FullName, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
try {
    if ((Get-FileHash -InputStream $stream -Algorithm SHA256).Hash.ToLowerInvariant() -cne $zipPin) { throw 'Unreviewed CUDA GUI ZIP.' }
    $stream.Position = 0
    $archive = New-Object IO.Compression.ZipArchive($stream,[IO.Compression.ZipArchiveMode]::Read,$true)
    try {
        $allowed = [ordered]@{}
        $allowed['AetherHubNode-InternalCUDA.exe'] = $nodePin
        $allowed['media-kit/seed.sha256'] = $seedPin
        $allowed['notices/WINDOWS-THIRD-PARTY.md'] = '9d292628e6ceddffd801d43dbbbb7aa9588d567c184f9be66cca6e3c132f9695'
        $allowed['notices/GO-LICENSE.txt'] = '911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad'
        $allowed['notices/GO-PATENTS.txt'] = '96f408bfae65bf137fc2525d3ecb030271c50c1e90799f87abf8846d8dd505cc'
        $seed = $archive.GetEntry('media-kit/seed.sha256')
        if ($null -eq $seed -or $seed.Length -gt 8192) { throw 'Missing fixed seed manifest.' }
        $reader = New-Object IO.StreamReader($seed.Open(), $utf8)
        try { $seedText = $reader.ReadToEnd() } finally { $reader.Dispose() }
        foreach ($line in $seedText.TrimEnd("`n") -split "`n") {
            if ($line -cnotmatch '^([0-9a-f]{64})  (engine/|renderer/|voice/|notes/)?[A-Za-z0-9._/-]+$') { throw 'Unexpected seed entry.' }
            $p = $line -split '  ',2
            if ($p[1] -match '(^/|\.\.|//)' -or $allowed.Contains('media-kit/'+$p[1])) { throw 'Unsafe seed path.' }
            $allowed['media-kit/'+$p[1]] = $p[0]
        }
        if ($allowed.Count -ne 20) { throw 'Wrong seed/notices/app inventory.' }
        foreach ($name in $allowed.Keys) {
            $entry = $archive.GetEntry($name)
            if ($null -eq $entry -or $entry.Length -le 0 -or $entry.Length -gt 8MB -or $entry.FullName -cne $name) { throw "Unexpected reviewed entry: $name" }
            $dst = Join-Path $embedded $name
            [void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($dst))
            $from = $entry.Open()
            try {
                $to = [IO.File]::Open($dst, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
                try { $from.CopyTo($to) } finally { $to.Dispose() }
            } finally { $from.Dispose() }
            if ((Hash-File $dst) -cne $allowed[$name]) { throw "Changed embedded member: $name" }
        }
    } finally { $archive.Dispose() }
} finally { $stream.Dispose() }
$node = Get-Item -LiteralPath (Join-Path $embedded 'AetherHubNode-InternalCUDA.exe')
if ($node.Length -ne 7841792) { throw 'Wrong inner Node size.' }
$manifest = [ordered]@{profile='internal-cuda-single';version='0.2.0';terms_version='cuda-internal-fixture-1';terms_sha256=$termsPin;node_sha256=$nodePin;node_bytes=$node.Length;seed_sha256=$seedPin;active_sha256=$mediaPin}
$manifestPath = Join-Path $embedded 'manifest.json'
[IO.File]::WriteAllText($manifestPath, (($manifest | ConvertTo-Json -Compress)+"`n"), $utf8)
# Embed a deterministic bounded private archive, not a user-selected ZIP.
$embeddedZip = Join-Path $setup 'single-bundle.zip'
[string[]]$embedFiles = @(Get-ChildItem -LiteralPath $embedded -Recurse -File | ForEach-Object { $_.FullName.Substring($embedded.Length+1).Replace('\','/') })
[Array]::Sort($embedFiles,[StringComparer]::Ordinal)
if ($embedFiles.Count -ne 23) { throw 'Wrong internal bundle member count.' }
$zipOutStream = [IO.File]::Open($embeddedZip, [IO.FileMode]::CreateNew, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
try {
    $zipOut = New-Object IO.Compression.ZipArchive($zipOutStream,[IO.Compression.ZipArchiveMode]::Create,$true)
    try {
        foreach ($name in $embedFiles) {
            $member = $zipOut.CreateEntry($name,[IO.Compression.CompressionLevel]::Optimal)
            $member.LastWriteTime = [DateTimeOffset]::new(1980,1,1,0,0,0,[TimeSpan]::Zero)
            $original = [IO.File]::OpenRead((Join-Path $embedded $name))
            try { $into = $member.Open(); try { $original.CopyTo($into) } finally { $into.Dispose() } } finally { $original.Dispose() }
        }
    } finally { $zipOut.Dispose() }
} finally { $zipOutStream.Dispose() }
[IO.File]::Copy((Assert-Local $PSCommandPath $true).FullName, (Join-Path $work 'pack-windows-internal-cuda.ps1'), $false)
$inputManifest = Join-Path $root 'CUDA-SETUP-SOURCE.SHA256'
[string[]]$lines = @(Get-ChildItem -LiteralPath $work -Recurse -File | ForEach-Object { "$(Hash-File $_.FullName)  $($_.FullName.Substring($work.Length+1).Replace('\','/'))" })
[Array]::Sort($lines,[StringComparer]::Ordinal)
[IO.File]::WriteAllText($inputManifest, (($lines -join "`n")+"`n"), $utf8)
$out = (New-Item -ItemType Directory -Path (Join-Path $root 'owner-review-only')).FullName
$exe = Join-Path $out 'AetherHubSetup-CUDA-Internal.exe'
$env:GOOS='windows'; $env:GOARCH='amd64'; $env:GOAMD64='v1'; $env:GOTOOLCHAIN='local'; $env:GOPROXY='off'; $env:GOSUMDB='off'; $env:GOENV='off'; $env:GOWORK='off'; $env:GOFLAGS=''; $env:CGO_ENABLED='0'; $env:GOVCS='*:off'
Push-Location -LiteralPath $work
try {
    $version = & $compiler.FullName version
    if ($LASTEXITCODE -ne 0 -or "$version" -cne 'go version go1.27.5 windows/amd64') { throw 'Use the approved Go 1.27.5 toolchain.' }
    & $compiler.FullName build -trimpath -buildvcs=false -tags 'aetherhub_maintained_windows,aetherhub_gpu_setup_gui,aetherhub_cuda_single_setup,aetherhub_cuda_single_bundle' -ldflags "-H windowsgui -s -w -X main.seedManifestSHA=$seedPin" -o $exe ./cmd/setup
    if ($LASTEXITCODE -ne 0) { throw 'Private single-executable build failed.' }
} finally { Pop-Location }
$size = (Get-Item -LiteralPath $exe).Length
if ($size -gt 16MB) { throw 'Internal artifact exceeds 16 MiB review limit.' }
$record = [ordered]@{status='UNSIGNED_INTERNAL_QA_NOT_APPROVED_FOR_PUBLICATION';profile='internal-cuda-single';size_bytes=$size;sha256=(Hash-File $exe);release_sha256=(Hash-File $manifestPath);source_sha256=(Hash-File $inputManifest);node_sha256=$nodePin;seed_sha256=$seedPin;active_inventory_sha256=$mediaPin;terms_sha256=$termsPin;go_version='go1.27.5 windows/amd64';go_sha256=(Hash-File $compiler.FullName)}
[IO.File]::WriteAllText((Join-Path $root 'CUDA-SETUP-REVIEW.json'), (($record | ConvertTo-Json -Compress)+"`n"), $utf8)
& (Join-Path $PSScriptRoot 'verify-windows-base-signature.ps1') -Phase PreSign -Exe $exe -ExpectedSha256 $record.sha256 -ExpectedBytes $size
$record | Format-List
