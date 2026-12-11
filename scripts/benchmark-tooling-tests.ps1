# Deterministic wrapper tests. The go function is a stub: no builds, services or workloads.
$ErrorActionPreference = 'Stop'
$savedCapture = $global:CloudForgeBenchmarkToolingArguments
$global:CloudForgeBenchmarkToolingArguments = @()
function go { $global:CloudForgeBenchmarkToolingArguments = @($args); $global:LASTEXITCODE = 0 }
function Assert-BenchmarkTooling { param([bool]$Condition, [string]$Message) if (-not $Condition) { throw "Benchmark wrapper safety assertion failed: $Message" } }
$scriptPath = Join-Path $PSScriptRoot 'benchmark.ps1'
$before = [Environment]::GetEnvironmentVariable('GOMAXPROCS', 'Process')
try {
    & $scriptPath
    Assert-BenchmarkTooling ($global:CloudForgeBenchmarkToolingArguments -notcontains '--run') 'default executed workload'
    Assert-BenchmarkTooling ($global:CloudForgeBenchmarkToolingArguments -contains '.env.benchmark') 'dedicated config missing'
    Assert-BenchmarkTooling ([Environment]::GetEnvironmentVariable('GOMAXPROCS', 'Process') -eq $before) 'environment not restored'
    & $scriptPath -Smoke -Images 2 -Run
    Assert-BenchmarkTooling ($global:CloudForgeBenchmarkToolingArguments -contains '--run') 'explicit execution flag missing'
    Assert-BenchmarkTooling ($global:CloudForgeBenchmarkToolingArguments -contains '--smoke') 'smoke classification missing'
    foreach ($bad in @(@{ Workers = 3 }, @{ Images = 2 }, @{ Smoke = $true; Images = 2; Workers = 2 }, @{ Repeat = 4 })) {
        $global:CloudForgeBenchmarkToolingArguments = @()
        $rejected = $false
        try { & $scriptPath @bad } catch { $rejected = $true }
        Assert-BenchmarkTooling $rejected 'invalid arguments accepted'
        Assert-BenchmarkTooling ($global:CloudForgeBenchmarkToolingArguments.Count -eq 0) 'invalid invocation reached Go'
    }
    Write-Host 'Benchmark wrapper opt-in, bounds and environment restoration checks passed (Go stubbed).'
} finally {
    $global:CloudForgeBenchmarkToolingArguments = $savedCapture
}
