# Installiert oder aktualisiert winstream auf diesem Rechner. Mehrfaches Ausführen ist erlaubt.
#
#   .\scripts\install.ps1              alles einrichten bzw. neue Version bauen und einspielen
#   .\scripts\install.ps1 -Check       nur Voraussetzungen prüfen, nichts ändern
#   .\scripts\install.ps1 -Uninstall   Autostart und Firewall-Regel entfernen (Programm, config.yaml und data\ bleiben)
#
# Geändert wird: FFmpeg und Go (nur falls sie fehlen, per winget), config.yaml (nur falls sie fehlt), Passwort
# (nur falls keines gesetzt ist), eine Firewall-Regel (ein TCP-Port, nur LAN), Aufgabe "winstream".
# Nach Rückfrage außerdem: SudoVDA (Treiber für virtuelle Monitore) und die automatische Windows-Anmeldung.
# Den NVIDIA-Treiber installiert das Skript nicht, es sagt nur, dass er fehlt.
param(
    [switch]$Check,
    [switch]$Uninstall,
    [string]$Subnet,
    [string]$User = $env:USERNAME
)
$ErrorActionPreference = "Stop"
$root = Split-Path $PSScriptRoot -Parent
$exe = Join-Path $root "bin\winstream.exe"
$new = Join-Path $root "bin\winstream.new.exe"
$old = Join-Path $root "bin\winstream.old.exe"
$config = Join-Path $root "config.yaml"
$script:errors = 0

function Write-Ok($t) { Write-Host "  ok      $t" }
function Write-Hint($t) { Write-Host "  HINWEIS $t" -ForegroundColor Yellow }
function Write-Bad($t) { Write-Host "  FEHLT   $t" -ForegroundColor Red; $script:errors++ }
function Update-Path {
    $env:Path = [Environment]::GetEnvironmentVariable("Path", "Machine") + ";" + [Environment]::GetEnvironmentVariable("Path", "User")
}
function Confirm-Step($title, $text) {
    $c = [Management.Automation.Host.ChoiceDescription[]]@((New-Object Management.Automation.Host.ChoiceDescription "&Ja"), (New-Object Management.Automation.Host.ChoiceDescription "&Nein"))
    try { $Host.UI.PromptForChoice($title, $text, $c, 0) -eq 0 } catch { Write-Hint "Keine Rückfrage möglich, übersprungen: $title"; $false }
}
function Test-SudoVDA { [bool](Get-PnpDevice -PresentOnly -Class Display -ErrorAction SilentlyContinue | Where-Object { $_.HardwareID -contains "root\sudomaker\sudovda" -and $_.Status -eq "OK" }) }
function Test-Autologon { (Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon").AutoAdminLogon -eq "1" }
function Test-Tool($name) { [bool](Get-Command $name -ErrorAction SilentlyContinue) }

function Get-Setting($key, $default) {
    if (Test-Path $config) {
        foreach ($l in Get-Content $config -Encoding utf8) {
            if ($l -match "^\s*$key\s*:\s*`"?([^`"#]+?)`"?\s*(#.*)?$") { return $Matches[1] }
        }
    }
    $default
}
function Get-Port { [int]((Get-Setting "listen" ":8443") -split ":")[-1] }

function Stop-Winstream {
    Stop-ScheduledTask -TaskName winstream -ErrorAction SilentlyContinue
    for ($i = 0; $i -lt 20; $i++) {
        $p = @(Get-Process winstream -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })
        if (-not $p) { Start-Sleep 1; return } # der Treiber entfernt virtuelle Monitore erst nach einem Moment
        if ($i -ge 4) { $p | Stop-Process -Force -ErrorAction SilentlyContinue } # Versionen vor 0.16 überleben die Aufgabe
        Start-Sleep -Milliseconds 500
    }
    throw "winstream lässt sich nicht beenden"
}

function Wait-Health($seconds) {
    $scheme = if ((Get-Setting "mode" "self") -eq "off") { "http" } else { "https" }
    $last = ""
    for ($t = 0; $t -lt $seconds; $t++) {
        $last = (& curl.exe -sk --max-time 3 "${scheme}://127.0.0.1:$(Get-Port)/healthz") -join ""
        if ($last -match '"status"') { return $last }
        Start-Sleep 1
    }
    throw "keine Antwort von winstream (Log: $root\data\winstream.log)"
}

function Test-Requirements {
    Write-Host "Voraussetzungen"
    Update-Path
    if (Test-Tool nvidia-smi) { Write-Ok "Grafikkarte: $(& nvidia-smi --query-gpu=name,driver_version --format=csv,noheader)" }
    else { Write-Bad "NVIDIA-Treiber (nvidia-smi nicht gefunden)" }

    $ff = Get-Setting "ffmpeg" "ffmpeg"
    if (-not (Test-Tool $ff)) { Write-Bad "FFmpeg 8.0.x" }
    else {
        $v = (& $ff -hide_banner -version)[0] -replace "^ffmpeg version (\S+).*", '$1'
        if ($v -like "8.0*") { Write-Ok "FFmpeg $v" } else { Write-Hint "FFmpeg $v, getestet ist nur 8.0.x (8.1 und neuer laufen nicht mit Pascal-Karten)" }
        & $ff -hide_banner -loglevel error -f lavfi -i color=s=640x480:r=30 -frames:v 5 -c:v h264_nvenc -f null -
        if ($LASTEXITCODE -eq 0) { Write-Ok "NVENC kodiert" } else { Write-Bad "NVENC funktioniert nicht (Meldung oben)" }
        if ((& $ff -hide_banner -filters) -match "\bddagrab\b") { Write-Ok "Bildschirmaufnahme (ddagrab)" } else { Write-Bad "FFmpeg ohne ddagrab" }
    }
    if (Test-Tool go) { Write-Ok ((& go version) -replace "^go version ", "Go: ") } else { Write-Bad "Go (zum Bauen)" }

    if (Test-SudoVDA) { Write-Ok "SudoVDA (virtuelle Monitore)" }
    else { Write-Hint "SudoVDA fehlt: Ohne eingeschalteten Monitor gibt es dann kein Bild (scripts\install-sudovda.ps1)." }

    if (Test-Autologon) { Write-Ok "automatische Anmeldung" }
    else { Write-Hint "Keine automatische Anmeldung: Nach einem Neustart läuft winstream erst, wenn sich jemand anmeldet (scripts\set-autologon.ps1)." }
    if ($env:SESSIONNAME -like "RDP*") { Write-Hint "Du bist per RDP verbunden: kein Bild, bis die Sitzung wieder an der Konsole hängt (scripts\to-console.cmd)." }
}

if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Bitte in einer PowerShell als Administrator ausführen."
}

if ($Uninstall) {
    if (Get-ScheduledTask winstream -ErrorAction SilentlyContinue) { Stop-Winstream }
    & "$PSScriptRoot\install-autostart.ps1" -Remove
    & "$PSScriptRoot\firewall.ps1" -Port (Get-Port) -Remove
    Write-Host "Entfernt. Programm, Einstellungen und Passwort liegen noch in $root. Falls nicht mehr gebraucht: install-sudovda.ps1 -Remove, set-autologon.ps1 -Remove."
    return
}

if (-not $Check) {
    Update-Path
    if (-not (Test-Tool (Get-Setting "ffmpeg" "ffmpeg"))) {
        Write-Host "Installiere FFmpeg 8.0.1 ..."
        winget install --id Gyan.FFmpeg -v 8.0.1 --exact --accept-source-agreements --accept-package-agreements
        winget pin add --id Gyan.FFmpeg --blocking
    }
    if (-not (Test-Tool go)) {
        Write-Host "Installiere Go ..."
        winget install --id GoLang.Go --exact --accept-source-agreements --accept-package-agreements
    }
}

Test-Requirements
if ($errors) { throw "$errors Voraussetzung(en) fehlen, nichts eingespielt." }
if ($Check) {
    Write-Host "Zustand"
    $task = Get-ScheduledTask winstream -ErrorAction SilentlyContinue
    if ($task) { Write-Ok "Aufgabe winstream: $($task.State)" } else { Write-Hint "Aufgabe winstream ist nicht eingerichtet" }
    if (Get-NetFirewallRule -DisplayName "winstream TCP $(Get-Port)" -ErrorAction SilentlyContinue) { Write-Ok "Firewall-Regel TCP $(Get-Port)" } else { Write-Hint "Firewall-Regel fehlt" }
    if (Test-Path "$root\data\auth.json") { Write-Ok "Passwort gesetzt" } else { Write-Hint "kein Passwort gesetzt" }
    try { Write-Ok "winstream antwortet: $(Wait-Health 1)" } catch { Write-Hint "winstream antwortet nicht" }
    return
}

Write-Host "Bauen (winstream läuft solange weiter)"
& "$PSScriptRoot\build.ps1" -Out $new

Write-Host "Einrichten"
if (-not (Test-Path $config)) { Copy-Item (Join-Path $root "config.example.yaml") $config; Write-Ok "config.yaml angelegt" }
if (-not (Test-Path "$root\data\auth.json")) { & "$PSScriptRoot\set-password.ps1" }
if ($Subnet -or -not (Get-NetFirewallRule -DisplayName "winstream TCP $(Get-Port)" -ErrorAction SilentlyContinue)) {
    $fw = @{ Port = Get-Port }
    if ($Subnet) { $fw.Subnet = $Subnet }
    & "$PSScriptRoot\firewall.ps1" @fw
}

if (-not (Test-SudoVDA) -and (Confirm-Step "Virtuelle Monitore" "Treiber SudoVDA installieren? Nötig, wenn die Monitore aus sind oder keiner angeschlossen ist. Windows vertraut danach dem Zertifikat des Entwicklers (CN=sudovda@su.mk).")) {
    & "$PSScriptRoot\install-sudovda.ps1"
}
if (-not (Test-Autologon) -and (Confirm-Step "Automatische Anmeldung" "Soll sich Windows nach einem Neustart selbst anmelden? Sonst läuft winstream erst, wenn sich jemand anmeldet. Wer an die Konsole kommt, ist dann ohne Passwort im System.")) {
    & "$PSScriptRoot\set-autologon.ps1"
}

Write-Host "Einspielen (das Bild ist kurz weg)"
Stop-Winstream
if (Test-Path $exe) { Move-Item -Force $exe $old }
Move-Item -Force $new $exe
& "$PSScriptRoot\install-autostart.ps1" -User $User
Start-ScheduledTask winstream
try { $h = Wait-Health 20 }
catch {
    if (-not (Test-Path $old)) { throw }
    Write-Host "Die neue Version startet nicht, zurück zur alten ..." -ForegroundColor Red
    Stop-Winstream
    Move-Item -Force $exe "$exe.defekt"
    Move-Item -Force $old $exe
    Start-ScheduledTask winstream
    throw "Update zurückgenommen, die alte Version läuft wieder. $_"
}
$ip = (Get-NetIPAddress -AddressFamily IPv4 -PrefixOrigin Dhcp, Manual -ErrorAction SilentlyContinue | Where-Object IPAddress -notlike "127.*" | Select-Object -First 1).IPAddress
Write-Host "Fertig: https://${ip}:$(Get-Port)  Zustand: $h"
