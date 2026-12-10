# Installiert SudoVDA, den Treiber für virtuelle Monitore (nötig, wenn kein echter Monitor eingeschaltet ist).
#
#   .\scripts\install-sudovda.ps1           installieren (ist er schon da, passiert nichts)
#   .\scripts\install-sudovda.ps1 -Fetch    nur herunterladen und prüfen, nichts installieren
#   .\scripts\install-sudovda.ps1 -Remove   virtuelles Gerät, Treiber und Zertifikat entfernen
#
# Der Treiber steckt im Installer von Apollo; Apollo selbst wird nicht installiert. Er ist mit einem eigenen Zertifikat
# des Entwicklers signiert (CN=sudovda@su.mk). Windows lädt ihn nur, wenn dieses Zertifikat als vertrauenswürdig
# eingetragen ist. Es darf nur Code signieren und keine weiteren Zertifikate ausstellen. Geprüft werden deshalb
# fest hinterlegte Werte: die Prüfsumme des Downloads und der Fingerabdruck des Zertifikats.
param([switch]$Fetch, [switch]$Remove)
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue" # sonst lädt PowerShell 5.1 sehr langsam

$url = "https://github.com/ClassicOldSong/Apollo/releases/download/v0.4.6/Apollo-0.4.6.exe"
$sha256 = "42B2AEFAACB3474511517A56B96EE9F0517F30AC38B5DD2FDA9FD5B478F5021A"
$thumb = "3C918FC73525AD8B1521B6DB26B71F694277CC49"
$hwid = "root\sudomaker\sudovda"
$class = "4D36E968-E325-11CE-BFC1-08002BE10318"
$dir = Join-Path (Split-Path $PSScriptRoot -Parent) "data\sudovda" # bleibt liegen, -Remove braucht nefconc

function Get-Device { Get-PnpDevice -PresentOnly -Class Display -ErrorAction SilentlyContinue | Where-Object { $_.HardwareID -contains $hwid } }

function Get-Files {
    if (-not (Test-Path "$dir\SudoVDA.inf")) {
        $7z = @((Get-Command 7z -ErrorAction SilentlyContinue).Source, "$env:ProgramFiles\7-Zip\7z.exe") | Where-Object { $_ -and (Test-Path $_) } | Select-Object -First 1
        if (-not $7z) {
            Write-Host "Installiere 7-Zip (zum Entpacken) ..."
            winget install --id 7zip.7zip --exact --silent --accept-source-agreements --accept-package-agreements | Out-Null
            $7z = "$env:ProgramFiles\7-Zip\7z.exe"
            if (-not (Test-Path $7z)) { throw "7-Zip ließ sich nicht installieren" }
        }
        $tmp = Join-Path ([IO.Path]::GetTempPath()) "winstream-sudovda-$PID"
        New-Item -ItemType Directory -Force $tmp | Out-Null
        try {
            Write-Host "Lade den Treiber (17 MB) ..."
            [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
            Invoke-WebRequest $url -OutFile "$tmp\apollo.exe" -UseBasicParsing
            $got = (Get-FileHash "$tmp\apollo.exe" -Algorithm SHA256).Hash
            if ($got -ne $sha256) { throw "Prüfsumme stimmt nicht ($got). Nichts installiert." }
            & $7z e "$tmp\apollo.exe" "-o$tmp\x" "drivers\sudovda\*" -y | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "Entpacken fehlgeschlagen" }
            New-Item -ItemType Directory -Force $dir | Out-Null
            Copy-Item "$tmp\x\*" $dir -Force
        } finally { Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue }
    }
    $cert = New-Object Security.Cryptography.X509Certificates.X509Certificate2 "$dir\sudovda.cer"
    $signers = @("SudoVDA.dll", "sudovda.cat") | ForEach-Object { (Get-AuthenticodeSignature "$dir\$_").SignerCertificate.Thumbprint }
    if ($cert.Thumbprint -ne $thumb -or ($signers | Where-Object { $_ -ne $thumb })) { throw "Signatur stammt nicht vom erwarteten Entwickler. Nichts installiert." }
    $nef = Get-AuthenticodeSignature "$dir\nefconc.exe"
    if ($nef.Status -ne "Valid" -or $nef.SignerCertificate.Subject -notlike "CN=Nefarius Software Solutions*") { throw "nefconc.exe ist nicht gültig signiert. Nichts installiert." }
}

if ($Fetch) { Get-Files; Write-Host "Heruntergeladen und geprüft: $dir"; return }

if ($Remove) {
    Get-Files
    if (Get-Device) { & "$dir\nefconc.exe" --remove-device-node --hardware-id $hwid --class-guid $class }
    foreach ($d in Get-CimInstance Win32_PnPSignedDriver -ErrorAction SilentlyContinue | Where-Object { $_.HardWareID -eq $hwid } | Select-Object -ExpandProperty InfName -Unique) { pnputil /delete-driver $d | Out-Null }
    foreach ($s in "Root", "TrustedPublisher") { Remove-Item "Cert:\LocalMachine\$s\$thumb" -ErrorAction SilentlyContinue }
    Write-Host "SudoVDA entfernt."
    return
}

if (Get-Device) { Write-Host "SudoVDA ist schon installiert."; return }
Get-Files
foreach ($s in "Root", "TrustedPublisher") { Import-Certificate -FilePath "$dir\sudovda.cer" -CertStoreLocation "Cert:\LocalMachine\$s" | Out-Null }
& "$dir\nefconc.exe" --create-device-node --class-name Display --class-guid $class --hardware-id $hwid
if ($LASTEXITCODE -ne 0) { throw "Gerät anlegen fehlgeschlagen (nefconc $LASTEXITCODE)" }
& "$dir\nefconc.exe" --install-driver --inf-path "$dir\SudoVDA.inf"
if ($LASTEXITCODE -notin 0, 3010) { throw "Treiber installieren fehlgeschlagen (nefconc $LASTEXITCODE)" } # 3010 = Neustart nötig
for ($i = 0; $i -lt 10; $i++) {
    if (Get-Device | Where-Object Status -eq "OK") { Write-Host "SudoVDA installiert."; return }
    Start-Sleep 1
}
throw "Treiber installiert, aber das Gerät läuft nicht. Windows neu starten und 'install.ps1 -Check' ausführen."
