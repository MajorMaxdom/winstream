# Richtet den Autostart von winstream ein: Aufgabenplanung, bei Anmeldung des Benutzers, mit höchsten Rechten,
# im Benutzerkontext (nicht als Dienst in Session 0, dort gäbe es weder Bild noch Eingabe).
# -watch: Ein Aufpasser startet den Server nach Absturz oder Hänger neu. Priorität 5 = normal; die Vorgabe der
# Aufgabenplanung (7) ist "niedriger als normal", dann verdrängt jedes andere Programm den Stream.
# Aufruf (als Administrator): .\scripts\install-autostart.ps1 [-User Administrator] [-Remove]
param(
    [string]$User = $env:USERNAME,
    [switch]$Remove
)
$ErrorActionPreference = "Stop"
$name = "winstream"
$root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path

if ($Remove) {
    Unregister-ScheduledTask -TaskName $name -Confirm:$false -ErrorAction SilentlyContinue
    Write-Host "Aufgabe '$name' entfernt."
    return
}

$exe = Join-Path $root "bin\winstream.exe"
if (-not (Test-Path $exe)) { throw "$exe fehlt, zuerst scripts\build.ps1 ausführen" }
New-Item -ItemType Directory -Force (Join-Path $root "data") | Out-Null

$action = New-ScheduledTaskAction -Execute $exe -WorkingDirectory $root `
    -Argument "-watch -config `"$root\config.yaml`" -log `"$root\data\winstream.log`""
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $User
$principal = New-ScheduledTaskPrincipal -UserId $User -LogonType Interactive -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -Priority 5 `
    -RestartCount 5 -RestartInterval (New-TimeSpan -Minutes 1)

Register-ScheduledTask -TaskName $name -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
    -Description "winstream: Desktop per NVENC in den Browser streamen" -Force | Out-Null
Write-Host "Aufgabe '$name' angelegt: startet bei Anmeldung von $User, Log: $root\data\winstream.log"
