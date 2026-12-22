# Read-only Authenticode verification for exact Windows base artifacts.
# Never signs, provisions identities, exports keys, alters trust, or runs the EXE.
[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][ValidateSet('PreSign','PostSign')][string]$Phase,
    [Parameter(Mandatory=$true)][string]$Exe,
    [Parameter(Mandatory=$true)][string]$ExpectedSha256,
    [Parameter(Mandatory=$true)][long]$ExpectedBytes,
    [string]$ExpectedSignerCertSha256,
    [string]$SignTool,
    [string]$SignToolSha256
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2

function Test-Sha256Pin([string]$pin) { return $pin -cmatch '^[0-9a-f]{64}$' }
function Get-PhysicalExe([string]$path) {
    if ($path -notmatch '^[A-Za-z]:\\' -or $path.IndexOf(':', 2) -ge 0) { throw 'Provide an absolute fixed-disk EXE (no streams, shares or device paths).' }
    $exeItem = Microsoft.PowerShell.Management\Get-Item -LiteralPath $path
    if ($exeItem -isnot [System.IO.FileInfo] -or $exeItem.Extension -ine '.exe' -or ($exeItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint)) { throw 'A plain executable is required.' }
    for ($parent = $exeItem.Directory; $null -ne $parent; $parent = $parent.Parent) {
        if ($parent.Attributes -band [System.IO.FileAttributes]::ReparsePoint) { throw 'Reparse ancestors are not supported.' }
    }
    if ((New-Object System.IO.DriveInfo($exeItem.PSDrive.Root)).DriveType -ne 'Fixed') { throw 'Only fixed local disks are supported.' }
    return $exeItem
}
function Get-RawSha256([byte[]]$data) {
    $hash = [System.Security.Cryptography.SHA256]::Create()
    try { return [BitConverter]::ToString($hash.ComputeHash($data)).Replace('-','').ToLowerInvariant() } finally { $hash.Dispose() }
}
function Get-BasePEFile([System.IO.FileStream]$stream) {
    if ($stream.Length -lt 256) { throw 'Invalid PE length.' }
    $reader = New-Object System.IO.BinaryReader($stream, [Text.Encoding]::UTF8, $true)
    try {
        $stream.Position = 0
        if ($reader.ReadUInt16() -ne 0x5a4d) { throw 'Missing PE DOS header.' }
        $stream.Position = 60
        $header = [long]$reader.ReadUInt32()
        if ($header -lt 64 -or $header -gt $stream.Length-24) { throw 'Invalid PE header address.' }
        $stream.Position = $header
        if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne 0x8664) { throw 'Expected Windows amd64 PE.' }
        $stream.Position = $header + 20
        $length = $reader.ReadUInt16()
        $flags = $reader.ReadUInt16()
        $optional = $header + 24
        if ($length -lt 112 -or $optional+$length -gt $stream.Length -or ($flags -band 0x2002) -ne 0x2 -or $reader.ReadUInt16() -ne 0x020b) { throw 'Expected Windows x64 executable image.' }
        $stream.Position = $optional + 16
        if ($reader.ReadUInt32() -eq 0) { throw 'Missing PE entry point.' }
        $stream.Position = $optional + 68
        if ($reader.ReadUInt16() -ne 2) { throw 'Expected Windows GUI subsystem.' }
        $stream.Position = $optional + 108
        $directories = $reader.ReadUInt32()
        if ($directories -le 4) { return $false }
        if ($length -lt 152) { throw 'Truncated PE certificate directory.' }
        $stream.Position = $optional + 144
        $offset = [long]$reader.ReadUInt32()
        $count = [long]$reader.ReadUInt32()
        if ($offset -eq 0 -and $count -eq 0) { return $false }
        if ($offset -lt $optional+$length -or $offset%8 -ne 0 -or $count -lt 8 -or $offset+$count -gt $stream.Length) { throw 'Invalid PE certificate directory.' }
        return $true
    } finally { $reader.Dispose() }
}

if (!(Test-Sha256Pin $ExpectedSha256) -or $ExpectedBytes -lt 1 -or $ExpectedBytes -gt (16*1024*1024)) { throw 'Provide an independently approved exact lowercase SHA-256 and byte count.' }
if ($Phase -eq 'PreSign' -and ($ExpectedSignerCertSha256 -or $SignTool -or $SignToolSha256)) { throw 'PreSign is a local unsigned byte check only.' }
if ($Phase -eq 'PostSign' -and !(Test-Sha256Pin $ExpectedSignerCertSha256)) { throw 'PostSign requires the independently approved public signer certificate SHA-256 (DER), not the subject or SHA-1 thumbprint.' }
$target = Get-PhysicalExe $Exe
$stream = [IO.File]::Open($target.FullName, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
try {
    if ($stream.Length -ne $ExpectedBytes) { throw 'Artifact byte count does not match the reviewed record.' }
    $sha = (Microsoft.PowerShell.Utility\Get-FileHash -InputStream $stream -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($sha -cne $ExpectedSha256) { throw 'Artifact SHA-256 does not match the reviewed record.' }
    $hasCertificateTable = Get-BasePEFile $stream
    $sig = Microsoft.PowerShell.Security\Get-AuthenticodeSignature -LiteralPath $target.FullName
    if ($Phase -eq 'PreSign') {
        if ($hasCertificateTable -or "$($sig.Status)" -ne 'NotSigned') { throw 'Expected the exact unsigned pre-sign artifact; no signing was attempted.' }
        [pscustomobject]@{phase='PreSign'; size_bytes=$ExpectedBytes; sha256=$sha; embedded_signature=$false; disposition='verified_unsigned_only'}
        return
    }
    if (!$hasCertificateTable -or "$($sig.Status)" -ne 'Valid' -or "$($sig.SignatureType)" -ne 'Authenticode' -or $null -eq $sig.SignerCertificate -or $null -eq $sig.TimeStamperCertificate) {
        throw "PostSign requires a valid embedded Authenticode signature and trusted timestamp; Windows status: $($sig.Status)."
    }
    $signerCertSHA256 = Get-RawSha256 $sig.SignerCertificate.RawData
    if ($signerCertSHA256 -cne $ExpectedSignerCertSha256) { throw 'Valid Windows signature belongs to a different public certificate than approved.' }
    if (!$SignTool -or !(Test-Sha256Pin $SignToolSha256)) { throw 'PostSign additionally requires the reviewed Windows SDK SignTool path and its exact SHA-256.' }
    $sdk = Get-PhysicalExe $SignTool
    if ($sdk.Name -ine 'signtool.exe') { throw 'The verification tool must be an approved Windows SDK signtool.exe.' }
    $sdkRead = [IO.File]::Open($sdk.FullName, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        $sdkHash = (Microsoft.PowerShell.Utility\Get-FileHash -InputStream $sdkRead -Algorithm SHA256).Hash.ToLowerInvariant()
        $sdkSignature = Microsoft.PowerShell.Security\Get-AuthenticodeSignature -LiteralPath $sdk.FullName
        if ($sdkHash -cne $SignToolSha256 -or "$($sdkSignature.Status)" -ne 'Valid') { throw 'SignTool does not match the approved trusted SDK reference.' }
        & $sdk.FullName verify /pa /all /tw $target.FullName | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'SignTool did not confirm all signatures and timestamp under Windows Authenticode policy.' }
    } finally { $sdkRead.Dispose() }
    [pscustomobject]@{phase='PostSign'; size_bytes=$ExpectedBytes; sha256=$sha; embedded_signature=$true; timestamp_present=$true; signer_cert_sha256=$signerCertSHA256; disposition='verified_signature_only_not_release_approval'}
} finally { $stream.Dispose() }
