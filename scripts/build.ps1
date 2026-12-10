# Prüft, testet und baut winstream und den Smoke-Test nach bin\. Bricht beim ersten Fehler ab.
# Aufruf: .\scripts\build.ps1 [-Out bin\winstream.exe]   (install.ps1 baut neben das laufende Programm)
param([string]$Out = "bin\winstream.exe")
$ErrorActionPreference = "Stop"
Set-Location (Join-Path $PSScriptRoot "..")
function Invoke-Go {
    & go @args
    if ($LASTEXITCODE -ne 0) { throw "go $($args[0]) fehlgeschlagen" } # $ErrorActionPreference gilt nicht für Programme
}
Invoke-Go vet ./...
Invoke-Go test ./...
# -H windowsgui: kein Konsolenfenster beim Autostart; Logs per -log in eine Datei
Invoke-Go build -trimpath -ldflags "-s -w -H windowsgui" -o $Out .\server\cmd\winstream
Invoke-Go build -trimpath -o bin\smoketest.exe .\server\cmd\smoketest
Write-Host "OK: $Out, bin\smoketest.exe"
