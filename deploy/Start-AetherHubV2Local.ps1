param(
    [ValidateSet('up', 'stop', 'verify', 'infra')]
    [string]$Action = 'up',
    [string]$Go,
    [string]$AgentsPython,
    [string]$ModuleProxy,
    [switch]$RegistrationClosed,
    [switch]$ModelFixture,
    [int]$WebPid,
    [int]$LifetimeSeconds
)
$ErrorActionPreference = 'Stop'
$python = 'py'
$pythonArgs = @('-3.10')
if ($env:AETHER_V2_PYTHON) {
    $python = $env:AETHER_V2_PYTHON
    if ($python -notmatch '^[A-Za-z]:[\\/].+\.exe$' -or !(Test-Path -LiteralPath $python -PathType Leaf)) {
        throw 'AETHER_V2_PYTHON must be an absolute path to a local Python 3.10 executable.'
    }
    $pythonArgs = @()
}
& $python @pythonArgs -I -B -S -c 'import sys; sys.exit(sys.version_info[:2] != (3, 10))'
if ($LASTEXITCODE -ne 0) {
    throw 'Python 3.10 is required. Check py -3.10 or set AETHER_V2_PYTHON.'
}
$options = @($Action)
if ($Go) { $options += @('--go', $Go) }
if ($AgentsPython) { $options += @('--agents-python', $AgentsPython) }
if ($ModuleProxy) { $options += @('--module-proxy', $ModuleProxy) }
if ($RegistrationClosed) { $options += '--registration-closed' }
if ($ModelFixture) { $options += '--model-fixture' }
if ($PSBoundParameters.ContainsKey('WebPid')) { $options += @('--web-pid', "$WebPid") }
if ($PSBoundParameters.ContainsKey('LifetimeSeconds')) { $options += @('--lifetime-seconds', "$LifetimeSeconds") }
& $python @pythonArgs -B (Join-Path $PSScriptRoot 'aetherhub-v2-local.py') @options
exit $LASTEXITCODE
