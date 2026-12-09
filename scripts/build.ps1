# Baut winstream und den Smoke-Test nach bin\.
$ErrorActionPreference = "Stop"
Set-Location (Join-Path $PSScriptRoot "..")
go vet ./...
go test ./...
go build -trimpath -ldflags "-s -w" -o bin\winstream.exe .\server\cmd\winstream
go build -trimpath -o bin\smoketest.exe .\server\cmd\smoketest
Write-Host "OK: bin\winstream.exe, bin\smoketest.exe"
