[CmdletBinding()]
param(
    [switch]$Run,
    [ValidateSet(10,25)][int]$Images = 10,
    [ValidateRange(1,3)][int]$Repeat = 3,
    [string]$EnvFile = '.env.test',
    [string]$OutputDir = (Join-Path $env:TEMP ("cloudforge-studio-benchmark-" + (Get-Date -Format 'yyyyMMdd-HHmmss')))
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'common.ps1')
if (-not [IO.Path]::IsPathRooted($EnvFile)) { $EnvFile = Join-Path $script:CloudForgeRoot $EnvFile }
$values = Read-CloudEnv $EnvFile
Assert-CloudTestTargets $values
$memory = Get-CimInstance Win32_OperatingSystem
$available = [int64]$memory.FreePhysicalMemory * 1024
if ($available -lt 2GB) { throw 'At least 2 GiB available RAM is required; no workload started.' }
if (-not [IO.Path]::IsPathRooted($OutputDir)) { throw 'OutputDir must be absolute.' }
$drive = Get-PSDrive -Name ([IO.Path]::GetPathRoot($OutputDir).TrimEnd(':\')) -ErrorAction Stop
if ($drive.Free -lt 1GB) { throw 'At least 1 GiB free disk is required; no workload started.' }
if (-not $Run) {
    Write-Host "Preflight passed; no workload started. Run explicitly with -Run. Images=$Images Repeat=$Repeat Workers=1,2."
    return
}
if (Test-Path -LiteralPath $OutputDir) { throw 'OutputDir already exists; choose a fresh destination.' }
New-Item -ItemType Directory -Path $OutputDir -ErrorAction Stop | Out-Null
$saved = @{}
foreach ($key in @('TEST_DATABASE_URL','TEST_RABBITMQ_URL','CLOUDFORGE_STUDIO_BENCHMARK','CLOUDFORGE_BENCH_WORKERS','CLOUDFORGE_BENCH_IMAGES','CLOUDFORGE_BENCH_RESULT','GOMAXPROCS','GOTOOLCHAIN','GOPROXY','GOSUMDB')) {
    $saved[$key] = [Environment]::GetEnvironmentVariable($key,'Process')
}
Push-Location $script:CloudForgeRoot
try {
    $env:TEST_DATABASE_URL = $values.TEST_DATABASE_URL
    $env:TEST_RABBITMQ_URL = $values.TEST_RABBITMQ_URL
    $env:CLOUDFORGE_STUDIO_BENCHMARK = '1'
    $env:CLOUDFORGE_BENCH_IMAGES = [string]$Images
    $env:GOMAXPROCS = '2'
    $env:GOTOOLCHAIN = 'local'
    $env:GOPROXY = 'off'
    $env:GOSUMDB = 'off'
    $commit = (& git rev-parse HEAD).Trim()
    if ($LASTEXITCODE -ne 0) { throw 'Cannot identify Git commit.' }
    $dirty = @(& git status --porcelain=v1).Count -gt 0
    $goVersion = (& go version).Trim()
    $cpu = (Get-CimInstance Win32_Processor | Select-Object -First 1 -ExpandProperty Name).Trim()
    $rabbitVersion = $null
    $broker = @(docker ps --filter 'label=com.docker.compose.service=rabbitmq' --format '{{.Names}}') | Select-Object -First 1
    if ($broker) { $rabbitVersion = (& docker exec $broker rabbitmq-diagnostics --version 2>$null | Select-Object -First 1) }
    $manifest = [ordered]@{
        profile = 'studio-native-thumbnail-inprocess'
        commit = $commit
        source_dirty = $dirty
        images = $Images
        repetitions_per_worker = $Repeat
        worker_counts = @(1,2)
        go_version = $goVersion
        rabbitmq_version = $rabbitVersion
        cpu_model = $cpu
        total_memory_bytes = [int64]$memory.TotalVisibleMemorySize * 1024
        os_version = [Environment]::OSVersion.Version.ToString()
        minimum_available_memory_bytes = 2GB
        minimum_free_disk_bytes = 1GB
        environment = 'isolated cloudforge_test database and RabbitMQ vhost'
        resource_limit = 'API, dispatcher and workers share the Go test process; per-service CPU and memory are unavailable'
    }
    $manifest | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $OutputDir 'manifest.json') -Encoding utf8
    foreach ($workers in @(1,2)) {
        for ($index = 1; $index -le $Repeat; $index++) {
            $freshMemory = Get-CimInstance Win32_OperatingSystem
            if ([int64]$freshMemory.FreePhysicalMemory * 1024 -lt 2GB) { throw 'Available RAM fell below 2 GiB; later runs stopped.' }
            $env:CLOUDFORGE_BENCH_WORKERS = [string]$workers
            $env:CLOUDFORGE_BENCH_RESULT = Join-Path $OutputDir ("workers-$workers-run-$index.json")
            Write-Host "Measuring $Images images with $workers worker(s), run $index of $Repeat..."
            & go test -p 1 -tags=integration ./internal/system -run '^TestStudioMeasuredNativeBatch$' -count=1 -timeout=90s -v
            if ($LASTEXITCODE -ne 0) { throw "Measurement failed; partial evidence retained in $OutputDir" }
            Start-Sleep -Seconds 1
        }
    }
    Write-Host "Measurements finished. Raw files: $OutputDir"
} finally {
    Pop-Location
    foreach ($key in $saved.Keys) { Set-CloudProcessEnvironment $key $saved[$key] }
}
