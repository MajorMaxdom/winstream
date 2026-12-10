# Installs SudoVDA, the driver for virtual monitors (needed when no real monitor is switched on).
#
#   .\scripts\install-sudovda.ps1           install (does nothing if it is already there)
#   .\scripts\install-sudovda.ps1 -Fetch    only download and verify, install nothing
#   .\scripts\install-sudovda.ps1 -Remove   remove the virtual device, the driver and the certificate
#
# The driver comes out of the Apollo installer; Apollo itself is not installed. It is signed with the developer's
# own certificate (CN=sudovda@su.mk). Windows only loads it if this certificate is registered as trusted.
# The certificate can only sign code and cannot issue further certificates. That is why pinned values are
# checked: the checksum of the download and the fingerprint of the certificate.
param([switch]$Fetch, [switch]$Remove)
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue" # otherwise PowerShell 5.1 downloads very slowly

$url = "https://github.com/ClassicOldSong/Apollo/releases/download/v0.4.6/Apollo-0.4.6.exe"
$sha256 = "42B2AEFAACB3474511517A56B96EE9F0517F30AC38B5DD2FDA9FD5B478F5021A"
$thumb = "3C918FC73525AD8B1521B6DB26B71F694277CC49"
$hwid = "root\sudomaker\sudovda"
$class = "4D36E968-E325-11CE-BFC1-08002BE10318"
$dir = Join-Path (Split-Path $PSScriptRoot -Parent) "data\sudovda" # stays there, -Remove needs nefconc

function Get-Device { Get-PnpDevice -PresentOnly -Class Display -ErrorAction SilentlyContinue | Where-Object { $_.HardwareID -contains $hwid } }

function Get-Files {
    if (-not (Test-Path "$dir\SudoVDA.inf")) {
        $7z = @((Get-Command 7z -ErrorAction SilentlyContinue).Source, "$env:ProgramFiles\7-Zip\7z.exe") | Where-Object { $_ -and (Test-Path $_) } | Select-Object -First 1
        if (-not $7z) {
            Write-Host "Installing 7-Zip (for unpacking) ..."
            winget install --id 7zip.7zip --exact --silent --accept-source-agreements --accept-package-agreements | Out-Null
            $7z = "$env:ProgramFiles\7-Zip\7z.exe"
            if (-not (Test-Path $7z)) { throw "7-Zip could not be installed" }
        }
        $tmp = Join-Path ([IO.Path]::GetTempPath()) "winstream-sudovda-$PID"
        New-Item -ItemType Directory -Force $tmp | Out-Null
        try {
            Write-Host "Downloading the driver (17 MB) ..."
            [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
            Invoke-WebRequest $url -OutFile "$tmp\apollo.exe" -UseBasicParsing
            $got = (Get-FileHash "$tmp\apollo.exe" -Algorithm SHA256).Hash
            if ($got -ne $sha256) { throw "Checksum does not match ($got). Nothing was installed." }
            & $7z e "$tmp\apollo.exe" "-o$tmp\x" "drivers\sudovda\*" -y | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "unpacking failed" }
            New-Item -ItemType Directory -Force $dir | Out-Null
            Copy-Item "$tmp\x\*" $dir -Force
        } finally { Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue }
    }
    $cert = New-Object Security.Cryptography.X509Certificates.X509Certificate2 "$dir\sudovda.cer"
    $signers = @("SudoVDA.dll", "sudovda.cat") | ForEach-Object { (Get-AuthenticodeSignature "$dir\$_").SignerCertificate.Thumbprint }
    if ($cert.Thumbprint -ne $thumb -or ($signers | Where-Object { $_ -ne $thumb })) { throw "The signature is not from the expected developer. Nothing was installed." }
    $nef = Get-AuthenticodeSignature "$dir\nefconc.exe"
    if ($nef.Status -ne "Valid" -or $nef.SignerCertificate.Subject -notlike "CN=Nefarius Software Solutions*") { throw "nefconc.exe has no valid signature. Nothing was installed." }
}

if ($Fetch) { Get-Files; Write-Host "Downloaded and verified: $dir"; return }

if ($Remove) {
    Get-Files
    if (Get-Device) { & "$dir\nefconc.exe" --remove-device-node --hardware-id $hwid --class-guid $class }
    foreach ($d in Get-CimInstance Win32_PnPSignedDriver -ErrorAction SilentlyContinue | Where-Object { $_.HardWareID -eq $hwid } | Select-Object -ExpandProperty InfName -Unique) { pnputil /delete-driver $d | Out-Null }
    foreach ($s in "Root", "TrustedPublisher") { Remove-Item "Cert:\LocalMachine\$s\$thumb" -ErrorAction SilentlyContinue }
    Write-Host "SudoVDA removed."
    return
}

if (Get-Device) { Write-Host "SudoVDA is already installed."; return }
Get-Files
foreach ($s in "Root", "TrustedPublisher") { Import-Certificate -FilePath "$dir\sudovda.cer" -CertStoreLocation "Cert:\LocalMachine\$s" | Out-Null }
& "$dir\nefconc.exe" --create-device-node --class-name Display --class-guid $class --hardware-id $hwid
if ($LASTEXITCODE -ne 0) { throw "creating the device failed (nefconc $LASTEXITCODE)" }
& "$dir\nefconc.exe" --install-driver --inf-path "$dir\SudoVDA.inf"
if ($LASTEXITCODE -notin 0, 3010) { throw "installing the driver failed (nefconc $LASTEXITCODE)" } # 3010 = restart required
for ($i = 0; $i -lt 10; $i++) {
    if (Get-Device | Where-Object Status -eq "OK") { Write-Host "SudoVDA installed."; return }
    Start-Sleep 1
}
throw "The driver is installed, but the device is not running. Restart Windows and run 'install.ps1 -Check'."
