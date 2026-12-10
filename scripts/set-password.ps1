# Setzt oder ändert das winstream-Passwort. Es öffnet sich ein Windows-Dialog; gespeichert wird nur ein
# PBKDF2-Hash in data\auth.json (lesbar nur für Administratoren und SYSTEM). Das Passwort gilt sofort,
# ein Neustart ist nicht nötig. Alle bisherigen Anmeldungen werden ungültig.
#
# Aufruf: .\scripts\set-password.ps1 [-Remove]
param([switch]$Remove)
$ErrorActionPreference = "Stop"
$data = Join-Path (Split-Path $PSScriptRoot -Parent) "data"
$path = Join-Path $data "auth.json"

if ($Remove) {
    Remove-Item -Force $path -ErrorAction SilentlyContinue
    Write-Output "Passwort entfernt: winstream ist jetzt ohne Anmeldung erreichbar."
    return
}

$cred = $Host.UI.PromptForCredential("winstream", "Neues Passwort für winstream (mindestens 10 Zeichen). Der Benutzername spielt keine Rolle.", "winstream", "")
if (-not $cred) { throw "Abgebrochen, nichts geändert." }
$pw = $cred.GetNetworkCredential().Password
if ($pw.Length -lt 10) { throw "Das Passwort braucht mindestens 10 Zeichen. Nichts geändert." }

$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
$salt = New-Object byte[] 16; $rng.GetBytes($salt)
$secret = New-Object byte[] 32; $rng.GetBytes($secret)
$iterations = 600000
$kdf = New-Object Security.Cryptography.Rfc2898DeriveBytes($pw, $salt, $iterations, [Security.Cryptography.HashAlgorithmName]::SHA256)
$json = @{
    iterations = $iterations
    salt       = [Convert]::ToBase64String($salt)
    hash       = [Convert]::ToBase64String($kdf.GetBytes(32))
    secret     = [Convert]::ToBase64String($secret)
} | ConvertTo-Json

# Erst eine leere Datei mit engen Rechten anlegen, dann füllen und an die Stelle der alten setzen.
New-Item -ItemType Directory -Force $data | Out-Null
$tmp = "$path.new"
[IO.File]::WriteAllText($tmp, "")
icacls $tmp /inheritance:r /grant:r "*S-1-5-32-544:F" "*S-1-5-18:F" | Out-Null
if ($LASTEXITCODE -ne 0) { Remove-Item $tmp; throw "Dateirechte konnten nicht gesetzt werden." }
[IO.File]::WriteAllText($tmp, $json)
Move-Item -Force $tmp $path
Write-Output "Passwort gesetzt. Die Anmeldung ist ab sofort aktiv. Offene Verbindungen bleiben bis zum nächsten Neuladen bestehen."
