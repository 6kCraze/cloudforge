[CmdletBinding()]
param(
    [ValidateSet('v060-thumbnail')][string]$Profile = 'v060-thumbnail',
    [ValidateSet(2, 10, 25)][int]$Images = 10,
    [ValidateRange(1, 2)][int]$Workers = 1,
    [ValidateRange(1, 3)][int]$Repeat = 1,
    [ValidateRange(10, 300)][int]$TimeoutSeconds = 120,
    [string]$EnvFile = '.env.benchmark',
    [switch]$Smoke,
    [switch]$Run
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'common.ps1')
Require-CloudCommand go 'Use the locally installed Go toolchain; this workflow never downloads dependencies.'
if (($Smoke -and ($Images -ne 2 -or $Workers -ne 1 -or $Repeat -ne 1)) -or (-not $Smoke -and $Images -eq 2)) {
    throw 'Use 10/25 images, or -Smoke -Images 2 -Workers 1 -Repeat 1.'
}
$saved = @{}
foreach ($key in @('GOMAXPROCS', 'GOTOOLCHAIN', 'GOPROXY', 'GOSUMDB', 'GOFLAGS')) {
    $saved[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}
Push-Location $script:CloudForgeRoot
try {
    $env:GOMAXPROCS = '2'
    $env:GOTOOLCHAIN = 'local'
    $env:GOPROXY = 'off'
    $env:GOSUMDB = 'off'
    $env:GOFLAGS = ''
    $arguments = @('run', '-p', '1', '-mod=readonly', './cmd/benchmark', '--profile', $Profile,
        '--images', "$Images", '--workers', "$Workers", '--repeat', "$Repeat",
        '--timeout', "${TimeoutSeconds}s", '--env-file', $EnvFile, '--repo', $script:CloudForgeRoot)
    if ($Smoke) { $arguments += '--smoke' }
    if ($Run) { $arguments += '--run' }
    Invoke-CloudCommand go $arguments
} finally {
    foreach ($key in $saved.Keys) { Set-CloudProcessEnvironment $key $saved[$key] }
    Pop-Location
}
