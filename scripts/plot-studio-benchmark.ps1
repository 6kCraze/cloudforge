[CmdletBinding()]
param(
    [string]$EvidenceDir = (Join-Path $PSScriptRoot '..\benchmarks\studio-native-10'),
    [string]$OutputPath = (Join-Path $PSScriptRoot '..\docs\images\studio-10-image-comparison.png')
)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms.DataVisualization
$evidence = [IO.Path]::GetFullPath($EvidenceDir)
$output = [IO.Path]::GetFullPath($OutputPath)
$manifest = Get-Content -LiteralPath (Join-Path $evidence 'manifest.json') -Raw | ConvertFrom-Json
if ($manifest.profile -ne 'studio-native-thumbnail-inprocess' -or $manifest.images -ne 10 -or $manifest.repetitions_per_worker -ne 3) {
    throw 'Expected the reviewed three-repetition, 10-image Studio profile.'
}
$chart = New-Object System.Windows.Forms.DataVisualization.Charting.Chart
$chart.Width = 960
$chart.Height = 540
$chart.BackColor = [System.Drawing.Color]::FromArgb(13, 23, 39)
$chart.AntiAliasing = 'All'
$area = New-Object System.Windows.Forms.DataVisualization.Charting.ChartArea 'throughput'
$area.BackColor = $chart.BackColor
$area.AxisX.Minimum = 1
$area.AxisX.Maximum = 3
$area.AxisX.Interval = 1
$area.AxisX.LabelStyle.Format = '0'
$area.AxisX.Title = 'Sequential run'
$area.AxisY.Minimum = 0
$area.AxisY.Maximum = 50
$area.AxisY.Interval = 10
$area.AxisY.LabelStyle.Format = '0'
$area.AxisY.Title = 'Successful jobs / second'
foreach ($axis in @($area.AxisX, $area.AxisY)) {
    $axis.LabelStyle.ForeColor = [System.Drawing.Color]::WhiteSmoke
    $axis.TitleForeColor = [System.Drawing.Color]::WhiteSmoke
    $axis.MajorGrid.LineColor = [System.Drawing.Color]::FromArgb(52, 70, 89)
    $axis.LineColor = [System.Drawing.Color]::FromArgb(120, 143, 160)
}
$chart.ChartAreas.Add($area)
$title = New-Object System.Windows.Forms.DataVisualization.Charting.Title
$title.Text = 'CloudForge Studio — 10-image native batch'
$title.ForeColor = [System.Drawing.Color]::WhiteSmoke
$title.Font = New-Object System.Drawing.Font('Segoe UI', 17)
$chart.Titles.Add($title)
$legend = New-Object System.Windows.Forms.DataVisualization.Charting.Legend
$legend.BackColor = $chart.BackColor
$legend.ForeColor = [System.Drawing.Color]::WhiteSmoke
$chart.Legends.Add($legend)
foreach ($workers in @(1, 2)) {
    $series = New-Object System.Windows.Forms.DataVisualization.Charting.Series ("$workers worker" + $(if ($workers -eq 1) { '' } else { 's' }))
    $series.ChartType = 'Line'
    $series.BorderWidth = 4
    $series.MarkerStyle = 'Circle'
    $series.MarkerSize = 12
    $series.Color = if ($workers -eq 1) { [System.Drawing.Color]::FromArgb(249, 183, 91) } else { [System.Drawing.Color]::FromArgb(69, 220, 206) }
    for ($run = 1; $run -le 3; $run++) {
        $record = Get-Content -LiteralPath (Join-Path $evidence "workers-$workers-run-$run.json") -Raw | ConvertFrom-Json
        if ($record.engine_commit -ne $manifest.commit -or $record.source_dirty -or $record.succeeded -ne 10 -or $record.failed -ne 0) {
            throw "Unverified run: workers=$workers run=$run"
        }
        [void]$series.Points.AddXY($run, [double]$record.successful_jobs_per_second)
    }
    $chart.Series.Add($series)
}
try {
    $chart.SaveImage($output, 'Png')
} finally {
    $chart.Dispose()
}
Write-Host "Wrote $output"
