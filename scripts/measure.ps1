# Automatischer Messlauf für Etappe 3: Edge (headless) verbindet sich lokal mit winstream, misst per
# Zeitstempel im Bild die Latenz und meldet alle 5 s an den Server-Log. Parallel werden CPU-Last
# (gesamt und nur winstream + ffmpeg) und GPU/NVENC-Last (nvidia-smi) aufgezeichnet.
#
# Achtung: Der Headless-Browser dekodiert auf der VM selbst (meist per Software). Er erhöht die CPU-Last
# der VM; aussagekräftig für den Server ist deshalb die Zeile "winstream + ffmpeg". Das Netz ist nicht
# enthalten (localhost). Die LAN-Messung macht man im echten Browser mit dem Button "Latenz messen".
#
# Aufruf: .\scripts\measure.ps1 [-Seconds 30] [-Size 1920x1080] [-Screen 1] [-Url https://localhost:8443]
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
if (-not $edge) { throw "Microsoft Edge nicht gefunden" }
$w, $h = $Size -split "x"
$profileDir = Join-Path ([IO.Path]::GetTempPath()) "winstream-measure-$PID"
$start = Get-Date
$page = "$Url/?screen=$Screen&measure=1&size=$Size"

Write-Host "Messe $Seconds s: $page"
$p = Start-Process -FilePath $edge -PassThru -ArgumentList @(
    "--headless=new", "--ignore-certificate-errors", "--no-first-run", "--disable-extensions",
    "--user-data-dir=$profileDir", "--window-size=$w,$([int]$h + 60)", "--autoplay-policy=no-user-gesture-required", $page)

# Last aufzeichnen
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

# Berichte aus dem Server-Log (nur dieser Lauf)
$reports = Get-Content $Log -Encoding utf8 | Where-Object { $_ -match 'msg=Messung' } | ForEach-Object {
    if ($_ -match '^time=(\S+)') { $t = [datetime]::Parse($Matches[1]) } else { return }
    if ($t -lt $start) { return }
    if ($_ -match 'werte="(.*)"\s*$') { $Matches[1].Replace('\"', '"') | ConvertFrom-Json }
}
$cores = [Environment]::ProcessorCount
$srvCpu = if ($elapsed -gt 0) { ($cpu1 - $cpu0) / $elapsed / $cores * 100 } else { 0 }
$gpuRows = $gpu | ForEach-Object { $a = $_ -split ',\s*'; [pscustomobject]@{ Gpu = [int]$a[0]; Enc = [int]$a[1]; Mem = [int]$a[2] } }

Write-Host ""
Write-Host "=== Ergebnis ($Size, Bildschirm $($Screen + 1), $([int]$elapsed) s)"
if (-not $reports) {
    Write-Host "Keine Messberichte im Log. Läuft winstream? Hat der Browser ein Bild bekommen?"
} else {
    $r = @($reports)
    $p50 = ($r.p50 | Measure-Object -Average).Average
    $p95 = ($r.p95 | Measure-Object -Maximum).Maximum
    $max = ($r.max | Measure-Object -Maximum).Maximum
    $n = ($r.n | Measure-Object -Sum).Sum
    $miss = ($r.misses | Measure-Object -Sum).Sum
    "Latenz Server-Bildschirm → Canvas: p50 {0:N0} ms (Mittel der 5-s-Werte), p95 max {1} ms, max {2} ms, {3} Bilder, {4} ohne Zeitstempel" -f $p50, $p95, $max, $n, $miss
    "Auflösung im Browser: {0}x{1}" -f $r[-1].w, $r[-1].h
}
"CPU VM gesamt: Ø {0:N0} %, max {1:N0} % ({2} Kerne, inkl. Headless-Browser)" -f ($total | Measure-Object -Average).Average, ($total | Measure-Object -Maximum).Maximum, $cores
"CPU winstream + ffmpeg: Ø {0:N1} % der VM" -f $srvCpu
if ($gpuRows) {
    "GPU: Ø {0:N0} %, NVENC: Ø {1:N0} % (max {2} %), VRAM max {3} MB" -f ($gpuRows.Gpu | Measure-Object -Average).Average,
        ($gpuRows.Enc | Measure-Object -Average).Average, ($gpuRows.Enc | Measure-Object -Maximum).Maximum, ($gpuRows.Mem | Measure-Object -Maximum).Maximum
}
