# Checks, tests and builds winstream and the smoke test into bin\. Stops at the first error.
# Usage: .\scripts\build.ps1 [-Out bin\winstream.exe]   (install.ps1 builds next to the running program)
param([string]$Out = "bin\winstream.exe")
$ErrorActionPreference = "Stop"
Set-Location (Join-Path $PSScriptRoot "..")
function Invoke-Go {
    & go @args
    if ($LASTEXITCODE -ne 0) { throw "go $($args[0]) failed" } # $ErrorActionPreference does not apply to programs
}
Invoke-Go vet ./...
Invoke-Go test ./...
# -H windowsgui: no console window at autostart; logs go to a file with -log
Invoke-Go build -trimpath -ldflags "-s -w -H windowsgui" -o $Out .\server\cmd\winstream
Invoke-Go build -trimpath -o bin\smoketest.exe .\server\cmd\smoketest
Write-Host "OK: $Out, bin\smoketest.exe"
