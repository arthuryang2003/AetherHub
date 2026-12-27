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
$options = @($Action)
if ($Go) { $options += @('--go', $Go) }
if ($AgentsPython) { $options += @('--agents-python', $AgentsPython) }
if ($ModuleProxy) { $options += @('--module-proxy', $ModuleProxy) }
if ($RegistrationClosed) { $options += '--registration-closed' }
if ($ModelFixture) { $options += '--model-fixture' }
if ($PSBoundParameters.ContainsKey('WebPid')) { $options += @('--web-pid', "$WebPid") }
if ($PSBoundParameters.ContainsKey('LifetimeSeconds')) { $options += @('--lifetime-seconds', "$LifetimeSeconds") }
& py -3.10 -B (Join-Path $PSScriptRoot 'aetherhub-v2-local.py') @options
exit $LASTEXITCODE
