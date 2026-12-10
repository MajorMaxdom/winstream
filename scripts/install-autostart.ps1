# Sets up the autostart of winstream: a scheduled task at sign-in of the user, with highest privileges,
# in the user's context (not as a service in session 0, which has neither picture nor input).
# -watch: a supervisor restarts the server after a crash or hang. Priority 5 = normal; the default of the
# task scheduler (7) is "below normal", and then every other program pushes the stream aside.
# Usage (as administrator): .\scripts\install-autostart.ps1 [-User Administrator] [-Remove]
param(
    [string]$User = $env:USERNAME,
    [switch]$Remove
)
$ErrorActionPreference = "Stop"
$name = "winstream"
$root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path

if ($Remove) {
    Unregister-ScheduledTask -TaskName $name -Confirm:$false -ErrorAction SilentlyContinue
    Write-Host "Task '$name' removed."
    return
}

$exe = Join-Path $root "bin\winstream.exe"
if (-not (Test-Path $exe)) { throw "$exe is missing, run scripts\build.ps1 first" }
New-Item -ItemType Directory -Force (Join-Path $root "data") | Out-Null

$action = New-ScheduledTaskAction -Execute $exe -WorkingDirectory $root `
    -Argument "-watch -config `"$root\config.yaml`" -log `"$root\data\winstream.log`""
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $User
$principal = New-ScheduledTaskPrincipal -UserId $User -LogonType Interactive -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -Priority 5 `
    -RestartCount 5 -RestartInterval (New-TimeSpan -Minutes 1)

Register-ScheduledTask -TaskName $name -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
    -Description "winstream: stream the desktop to the browser with NVENC" -Force | Out-Null
Write-Host "Task '$name' created: starts when $User signs in, log: $root\data\winstream.log"
