# Sets up the helper for UAC dialogs and the lock screen: a scheduled task that runs "winstream -secure" as SYSTEM
# from boot on. It starts an agent in the session at the console, on the secure desktop, which only winstream from
# this folder may talk to (named pipe for administrators, the client is checked).
# Usage (as administrator): .\scripts\install-secure.ps1 [-Remove] [-Stop] [-Start]
param(
    [switch]$Remove,
    [switch]$Stop,
    [switch]$Start
)
$ErrorActionPreference = "Stop"
$name = "winstream-secure"
$root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$exe = Join-Path $root "bin\winstream.exe"

function Stop-Helper {
    Stop-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue
    for ($i = 0; $i -lt 20; $i++) { # the agent ends with the broker (job object)
        if (-not @(Get-CimInstance Win32_Process -Filter "Name='winstream.exe'" | Where-Object { $_.CommandLine -match '-secure' })) { return }
        Start-Sleep -Milliseconds 250
    }
    Get-CimInstance Win32_Process -Filter "Name='winstream.exe'" | Where-Object { $_.CommandLine -match '-secure' } |
        ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
}

if ($Stop -or $Remove) {
    if (Get-ScheduledTask $name -ErrorAction SilentlyContinue) { Stop-Helper }
    if ($Remove) {
        Unregister-ScheduledTask -TaskName $name -Confirm:$false -ErrorAction SilentlyContinue
        Write-Host "Task '$name' removed."
    }
    return
}
if ($Start) {
    Start-ScheduledTask -TaskName $name
    return
}

if (-not (Test-Path $exe)) { throw "$exe is missing, run scripts\build.ps1 first" }
$action = New-ScheduledTaskAction -Execute $exe -WorkingDirectory $root -Argument "-secure -log `"$root\data\secure.log`""
$trigger = New-ScheduledTaskTrigger -AtStartup
$principal = New-ScheduledTaskPrincipal -UserId "SYSTEM" -LogonType ServiceAccount -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -Priority 5 `
    -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)
Register-ScheduledTask -TaskName $name -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
    -Description "winstream: shows and operates UAC dialogs and the lock screen" -Force | Out-Null
Start-ScheduledTask -TaskName $name
Write-Host "Task '$name' created and started: runs as SYSTEM from boot on, log: $root\data\secure.log"
