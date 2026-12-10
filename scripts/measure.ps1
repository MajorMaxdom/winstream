# Automatic measurement: Edge (headless) connects to winstream locally, measures the latency with the
# timestamp in the picture and reports to the server log every 5 s. Meanwhile the CPU load (total, and only
# winstream + ffmpeg) and the GPU/NVENC load (nvidia-smi) are recorded.
#
# Note: the headless browser decodes on the server itself (usually in software) and raises its CPU load.
# What counts for the server is therefore the line "winstream + ffmpeg". The network is not included
# (localhost). Measure over the LAN in a real browser with the button "Measure latency".
#
# Usage: .\scripts\measure.ps1 [-Seconds 30] [-Size 1920x1080] [-Screen 1] [-Url https://localhost:8443]
param(
    [int]$Seconds = 30,
    [string]$Size = "1920x1080",
    [int]$Screen = 1,
    [string]$Url = "https://localhost:8443",
    [string]$Log = (Join-Path $PSScriptRoot "..\data\winstream.log")
)
$ErrorActionPreference = "Stop"
$edge = @("${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe", "$env:ProgramFiles\Microsoft\Edge\Application\msedge.exe") |
    Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $edge) { throw "Microsoft Edge not found" }
$w, $h = $Size -split "x"
$profileDir = Join-Path ([IO.Path]::GetTempPath()) "winstream-measure-$PID"
# A fresh profile would try an empty Windows password and count as a failed sign-in (see internal/testbrowser).
New-Item -ItemType Directory $profileDir | Out-Null
[IO.File]::WriteAllText("$profileDir\Local State", '{"password_manager":{"os_password_blank":false,"os_password_last_changed":"99999999999999999"}}')
$start = Get-Date
$page = "$Url/?screen=$Screen&measure=1&size=$Size"

Write-Host "Measuring for $Seconds s: $page"
$p = Start-Process -FilePath $edge -PassThru -ArgumentList @(
    "--headless=new", "--ignore-certificate-errors", "--no-first-run", "--disable-extensions",
    "--user-data-dir=$profileDir", "--window-size=$w,$([int]$h + 60)", "--autoplay-policy=no-user-gesture-required", $page)

# Record the load
$procs = { Get-Process winstream, ffmpeg -ErrorAction SilentlyContinue }
$cpu0 = (& $procs | Measure-Object -Property CPU -Sum).Sum
$smi = Start-Job { nvidia-smi --query-gpu=utilization.gpu,utilization.encoder,memory.used --format=csv,noheader,nounits -lms 1000 }
$total = @()
$t0 = Get-Date
while (((Get-Date) - $t0).TotalSeconds -lt $Seconds) {
    $total += (Get-Counter '\Prozessor(_Total)\Prozessorzeit (%)', '\Processor(_Total)\% Processor Time' -ErrorAction SilentlyContinue |
        Select-Object -ExpandProperty CounterSamples | Select-Object -First 1).CookedValue
}
$elapsed = ((Get-Date) - $t0).TotalSeconds
$cpu1 = (& $procs | Measure-Object -Property CPU -Sum).Sum
Stop-Job $smi; $gpu = Receive-Job $smi; Remove-Job $smi
Stop-Process -Id $p.Id -ErrorAction SilentlyContinue
Get-Process msedge -ErrorAction SilentlyContinue | Where-Object { $_.StartTime -ge $start } | Stop-Process -ErrorAction SilentlyContinue
Start-Sleep 1
Remove-Item -Recurse -Force $profileDir -ErrorAction SilentlyContinue

# Reports from the server log (this run only)
$reports = Get-Content $Log -Encoding utf8 | Where-Object { $_ -match 'msg=measurement' } | ForEach-Object {
    if ($_ -match '^time=(\S+)') { $t = [datetime]::Parse($Matches[1]) } else { return }
    if ($t -lt $start) { return }
    if ($_ -match 'values="(.*)"\s*$') { $Matches[1].Replace('\"', '"') | ConvertFrom-Json }
}
$cores = [Environment]::ProcessorCount
$srvCpu = if ($elapsed -gt 0) { ($cpu1 - $cpu0) / $elapsed / $cores * 100 } else { 0 }
$gpuRows = $gpu | ForEach-Object { $a = $_ -split ',\s*'; [pscustomobject]@{ Gpu = [int]$a[0]; Enc = [int]$a[1]; Mem = [int]$a[2] } }

Write-Host ""
Write-Host "=== Result ($Size, screen $($Screen + 1), $([int]$elapsed) s)"
if (-not $reports) {
    Write-Host "No reports in the log. Is winstream running? Did the browser get a picture?"
} else {
    $r = @($reports)
    $p50 = ($r.p50 | Measure-Object -Average).Average
    $p95 = ($r.p95 | Measure-Object -Maximum).Maximum
    $max = ($r.max | Measure-Object -Maximum).Maximum
    $n = ($r.n | Measure-Object -Sum).Sum
    $miss = ($r.misses | Measure-Object -Sum).Sum
    "Latency server screen → canvas: p50 {0:N0} ms (mean of the 5 s values), p95 max {1} ms, max {2} ms, {3} pictures, {4} without timestamp" -f $p50, $p95, $max, $n, $miss
    "Resolution in the browser: {0}x{1}" -f $r[-1].w, $r[-1].h
}
"CPU total: Ø {0:N0} %, max {1:N0} % ({2} cores, incl. headless browser)" -f ($total | Measure-Object -Average).Average, ($total | Measure-Object -Maximum).Maximum, $cores
"CPU winstream + ffmpeg: Ø {0:N1} % of the machine" -f $srvCpu
if ($gpuRows) {
    "GPU: Ø {0:N0} %, NVENC: Ø {1:N0} % (max {2} %), VRAM max {3} MB" -f ($gpuRows.Gpu | Measure-Object -Average).Average,
        ($gpuRows.Enc | Measure-Object -Average).Average, ($gpuRows.Enc | Measure-Object -Maximum).Maximum, ($gpuRows.Mem | Measure-Object -Maximum).Maximum
}
