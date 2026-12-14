# Installs or updates winstream on this computer. Running it several times is fine.
#
#   .\scripts\install.ps1              set everything up, or build and deploy a new version
#   .\scripts\install.ps1 -Check       only check the requirements, change nothing
#   .\scripts\install.ps1 -Uninstall   remove autostart and firewall rule (program, config.yaml and data\ stay)
#
# It changes: FFmpeg and Go (only if missing, with winget), config.yaml (only if missing), the password
# (only if none is set), one firewall rule (one TCP port, LAN only), the task "winstream".
# After asking also: SudoVDA (driver for virtual monitors), VB-CABLE (microphone), the automatic Windows sign-in
# and the policy DisableCAD (no Ctrl+Alt+Del on the lock screen).
# The script does not install the NVIDIA driver, it only tells you that it is missing.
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
function Write-Hint($t) { Write-Host "  NOTE    $t" -ForegroundColor Yellow }
function Write-Bad($t) { Write-Host "  MISSING $t" -ForegroundColor Red; $script:errors++ }
function Update-Path {
    $env:Path = [Environment]::GetEnvironmentVariable("Path", "Machine") + ";" + [Environment]::GetEnvironmentVariable("Path", "User")
}
function Install-Package($name, [string[]]$options) {
    if (-not (Test-Tool winget)) { throw "winget is missing. Install `"App Installer`" (https://aka.ms/getwinget) and start this script again." }
    Write-Host "Installing $name ..."
    winget install @options --exact --accept-source-agreements --accept-package-agreements
    if ($LASTEXITCODE -ne 0) { Write-Hint "winget reported an error for $name ($LASTEXITCODE), see above" }
    Update-Path
}
function Confirm-Step($title, $text) {
    $c = [Management.Automation.Host.ChoiceDescription[]]@((New-Object Management.Automation.Host.ChoiceDescription "&Yes"), (New-Object Management.Automation.Host.ChoiceDescription "&No"))
    try { $Host.UI.PromptForChoice($title, $text, $c, 0) -eq 0 } catch { Write-Hint "Cannot ask here, skipped: $title"; $false }
}
function Test-SudoVDA { [bool](Get-PnpDevice -PresentOnly -Class Display -ErrorAction SilentlyContinue | Where-Object { $_.HardwareID -contains "root\sudomaker\sudovda" -and $_.Status -eq "OK" }) }
function Test-VBCable { [bool](Get-PnpDevice -PresentOnly -Class MEDIA -ErrorAction SilentlyContinue | Where-Object { $_.FriendlyName -like "VB-Audio Virtual Cable*" -and $_.Status -eq "OK" }) }
function Test-Autologon { (Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon").AutoAdminLogon -eq "1" }
$cadKey = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System"
function Test-NoCAD { (Get-ItemProperty $cadKey -ErrorAction SilentlyContinue).DisableCAD -eq 1 }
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
        if (-not $p) { Start-Sleep 1; return } # the driver needs a moment to remove virtual monitors
        if ($i -ge 4) { $p | Stop-Process -Force -ErrorAction SilentlyContinue } # versions before 0.16 outlive the task
        Start-Sleep -Milliseconds 500
    }
    throw "winstream cannot be stopped"
}

function Wait-Health($seconds) {
    $scheme = if ((Get-Setting "mode" "self") -eq "off") { "http" } else { "https" }
    $last = ""
    for ($t = 0; $t -lt $seconds; $t++) {
        $last = (& curl.exe -sk --max-time 3 "${scheme}://127.0.0.1:$(Get-Port)/healthz") -join ""
        if ($last -match '"status"') { return $last }
        Start-Sleep 1
    }
    throw "no answer from winstream (log: $root\data\winstream.log)"
}

function Test-Requirements {
    Write-Host "Requirements"
    Update-Path
    if (Test-Tool nvidia-smi) { Write-Ok "graphics card: $(& nvidia-smi --query-gpu=name,driver_version --format=csv,noheader)" }
    else { Write-Bad "NVIDIA driver (nvidia-smi not found)" }

    $ff = Get-Setting "ffmpeg" "ffmpeg"
    if (-not (Test-Tool $ff)) { Write-Bad "FFmpeg 8.0.x" }
    else {
        $v = (& $ff -hide_banner -version)[0] -replace "^ffmpeg version (\S+).*", '$1'
        if ($v -like "8.0*") { Write-Ok "FFmpeg $v" } else { Write-Hint "FFmpeg $v, only 8.0.x is tested (8.1 and newer do not work with Pascal cards)" }
        & $ff -hide_banner -loglevel error -f lavfi -i color=s=640x480:r=30 -frames:v 5 -c:v h264_nvenc -f null -
        if ($LASTEXITCODE -eq 0) { Write-Ok "NVENC encodes" } else { Write-Bad "NVENC does not work (see the message above)" }
        if ((& $ff -hide_banner -filters) -match "\bddagrab\b") { Write-Ok "screen capture (ddagrab)" } else { Write-Bad "FFmpeg without ddagrab" }
    }
    if (Test-Tool go) { Write-Ok ((& go version) -replace "^go version ", "Go: ") } else { Write-Bad "Go (for building)" }

    if (Test-SudoVDA) { Write-Ok "SudoVDA (virtual monitors)" }
    else { Write-Hint "SudoVDA is missing: no picture then unless a monitor is switched on (scripts\install-sudovda.ps1)." }

    if (Test-VBCable) { Write-Ok "VB-CABLE (microphone)" }
    else { Write-Hint "VB-CABLE is missing: the browser's microphone cannot be used (scripts\install-vbcable.ps1)." }

    if (Test-Autologon) { Write-Ok "automatic sign-in" }
    else { Write-Hint "No automatic sign-in: after a restart winstream only runs once somebody signs in (scripts\set-autologon.ps1)." }
    if (Test-NoCAD) { Write-Ok "lock screen without Ctrl+Alt+Del" }
    else { Write-Hint "Windows asks for Ctrl+Alt+Del on the lock screen, which a browser cannot send (policy DisableCAD, see README)." }
    if ($env:SESSIONNAME -like "RDP*") { Write-Hint "You are connected with RDP: no picture until the session is back on the console (scripts\to-console.cmd)." }
}

if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Please run this in a PowerShell as administrator."
}

if ($Uninstall) {
    if (Get-ScheduledTask winstream -ErrorAction SilentlyContinue) { Stop-Winstream }
    & "$PSScriptRoot\install-autostart.ps1" -Remove
    & "$PSScriptRoot\install-secure.ps1" -Remove
    & "$PSScriptRoot\firewall.ps1" -Port (Get-Port) -Remove
    Write-Host "Removed. Program, settings and password are still in $root. If no longer needed: install-sudovda.ps1 -Remove, install-vbcable.ps1 -Remove, set-autologon.ps1 -Remove. The policy DisableCAD stays; to undo it set it to 0."
    return
}

if (-not $Check) {
    Update-Path
    if (-not (Test-Tool (Get-Setting "ffmpeg" "ffmpeg"))) {
        Install-Package "FFmpeg 8.0.1" @("--id", "Gyan.FFmpeg", "-v", "8.0.1")
        winget pin add --id Gyan.FFmpeg --blocking
    }
    if (-not (Test-Tool go)) {
        Install-Package "Go" @("--id", "GoLang.Go")
    }
}

Test-Requirements
if ($errors) { throw "$errors requirement(s) missing, nothing was deployed." }
if ($Check) {
    Write-Host "State"
    $task = Get-ScheduledTask winstream -ErrorAction SilentlyContinue
    if ($task) { Write-Ok "task winstream: $($task.State)" } else { Write-Hint "the task winstream is not set up" }
    $sec = Get-ScheduledTask winstream-secure -ErrorAction SilentlyContinue
    if ($sec) { Write-Ok "task winstream-secure: $($sec.State)" } else { Write-Hint "the task winstream-secure (UAC dialogs) is not set up" }
    if (Get-NetFirewallRule -DisplayName "winstream TCP $(Get-Port)" -ErrorAction SilentlyContinue) { Write-Ok "firewall rule TCP $(Get-Port)" } else { Write-Hint "firewall rule is missing" }
    if (Test-Path "$root\data\auth.json") { Write-Ok "password set" } else { Write-Hint "no password set" }
    try { Write-Ok "winstream answers: $(Wait-Health 1)" } catch { Write-Hint "winstream does not answer" }
    return
}

Write-Host "Building (winstream keeps running meanwhile)"
& "$PSScriptRoot\build.ps1" -Out $new

Write-Host "Setting up"
if (-not (Test-Path $config)) { Copy-Item (Join-Path $root "config.example.yaml") $config; Write-Ok "config.yaml created" }
if (-not (Test-Path "$root\data\auth.json")) { & "$PSScriptRoot\set-password.ps1" }
if ($Subnet -or -not (Get-NetFirewallRule -DisplayName "winstream TCP $(Get-Port)" -ErrorAction SilentlyContinue)) {
    $fw = @{ Port = Get-Port }
    if ($Subnet) { $fw.Subnet = $Subnet }
    & "$PSScriptRoot\firewall.ps1" @fw
}

if (-not (Test-SudoVDA) -and (Confirm-Step "Virtual monitors" "Install the driver SudoVDA? Needed when the monitors are off or none is connected. Windows then trusts the certificate of the developer (CN=sudovda@su.mk).")) {
    & "$PSScriptRoot\install-sudovda.ps1"
}
if (-not (Test-VBCable) -and (Confirm-Step "Microphone" "Install VB-CABLE, a virtual sound card by VB-Audio (www.vb-cable.com, donationware)? Only needed to use the browser's microphone in Windows programs.")) {
    & "$PSScriptRoot\install-vbcable.ps1"
}
if (-not (Test-Autologon) -and (Confirm-Step "Automatic sign-in" "Should Windows sign in by itself after a restart? Otherwise winstream only runs once somebody signs in. Anybody with access to the console is then in the system without a password.")) {
    & "$PSScriptRoot\set-autologon.ps1"
}
if (-not (Test-NoCAD) -and (Confirm-Step "Lock screen" "Switch off Ctrl+Alt+Del on the Windows lock screen (policy DisableCAD)? A browser cannot send Ctrl+Alt+Del, so without this you cannot sign in on the lock screen through winstream. At the console, the sign-in then appears without pressing Ctrl+Alt+Del.")) {
    Set-ItemProperty $cadKey DisableCAD 1 -Type DWord
    Write-Ok "Ctrl+Alt+Del switched off"
}

Write-Host "Deploying (the picture is gone for a moment)"
& "$PSScriptRoot\install-secure.ps1" -Stop
Stop-Winstream
if (Test-Path $exe) { Move-Item -Force $exe $old }
Move-Item -Force $new $exe
& "$PSScriptRoot\install-autostart.ps1" -User $User
& "$PSScriptRoot\install-secure.ps1"
Start-ScheduledTask winstream
try { $h = Wait-Health 20 }
catch {
    if (-not (Test-Path $old)) { throw }
    Write-Host "The new version does not start, going back to the old one ..." -ForegroundColor Red
    & "$PSScriptRoot\install-secure.ps1" -Stop
    Stop-Winstream
    Move-Item -Force $exe "$exe.broken"
    Move-Item -Force $old $exe
    & "$PSScriptRoot\install-secure.ps1" -Start
    Start-ScheduledTask winstream
    throw "Update rolled back, the old version is running again. $_"
}
$ip = (Get-NetIPAddress -AddressFamily IPv4 -PrefixOrigin Dhcp, Manual -ErrorAction SilentlyContinue | Where-Object IPAddress -notlike "127.*" | Select-Object -First 1).IPAddress
Write-Host "Done: https://${ip}:$(Get-Port)  state: $h"
