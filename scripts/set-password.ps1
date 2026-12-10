# Sets or changes the winstream password. A Windows dialog opens; only a PBKDF2 hash is stored in
# data\auth.json (readable for administrators and SYSTEM only). The password applies at once,
# no restart needed. All existing sign-ins become invalid.
#
# Usage: .\scripts\set-password.ps1 [-Remove]
param([switch]$Remove)
$ErrorActionPreference = "Stop"
$data = Join-Path (Split-Path $PSScriptRoot -Parent) "data"
$path = Join-Path $data "auth.json"

if ($Remove) {
    Remove-Item -Force $path -ErrorAction SilentlyContinue
    Write-Output "Password removed: winstream can now be reached without signing in."
    return
}

$cred = $Host.UI.PromptForCredential("winstream", "New password for winstream (at least 10 characters). The user name does not matter.", "winstream", "")
if (-not $cred) { throw "Cancelled, nothing changed." }
$pw = $cred.GetNetworkCredential().Password
if ($pw.Length -lt 10) { throw "The password needs at least 10 characters. Nothing changed." }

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

# First create an empty file with tight permissions, then fill it and put it in place of the old one.
New-Item -ItemType Directory -Force $data | Out-Null
$tmp = "$path.new"
[IO.File]::WriteAllText($tmp, "")
icacls $tmp /inheritance:r /grant:r "*S-1-5-32-544:F" "*S-1-5-18:F" | Out-Null
if ($LASTEXITCODE -ne 0) { Remove-Item $tmp; throw "The file permissions could not be set." }
[IO.File]::WriteAllText($tmp, $json)
Move-Item -Force $tmp $path
Write-Output "Password set. Signing in is required from now on. Open connections stay until the next reload."
