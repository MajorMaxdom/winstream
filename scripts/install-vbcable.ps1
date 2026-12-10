# Installs VB-CABLE, the virtual sound card that carries the browser's microphone into Windows.
#
#   .\scripts\install-vbcable.ps1           install (does nothing if it is already there)
#   .\scripts\install-vbcable.ps1 -Fetch    only download and verify
#   .\scripts\install-vbcable.ps1 -Remove   uninstall
#
# VB-CABLE is made by VB-Audio (www.vb-cable.com). It is donationware: if you find it useful, please support the author.
# The official setup program is used unchanged. Pinned here: the checksum of the download. The driver itself is
# countersigned by Microsoft, so it also works with Secure Boot.
#
# winstream plays the microphone into the cable; programs record from "CABLE Output". The default playback device
# stays what it was, because winstream streams what the default device plays.
param([switch]$Fetch, [switch]$Remove)
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue" # otherwise PowerShell 5.1 downloads very slowly

$url = "https://download.vb-audio.com/Download_CABLE/VBCABLE_Driver_Pack46.zip"
$sha256 = "BC44E8974191A5A2427D6C979E2DAB08DBB09925F3F435DFA2F0BA3E45B6EB90"
$dir = Join-Path (Split-Path $PSScriptRoot -Parent) "data\vbcable" # stays there, -Remove needs the setup program

if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw "Please run as administrator." }

Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class AudioDefault {
    [ComImport, Guid("A95664D2-9614-4F35-A746-DE8DB63617E6"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IEnumerator {
        [PreserveSig] int EnumAudioEndpoints(int flow, int mask, out IntPtr list);
        [PreserveSig] int GetDefaultAudioEndpoint(int flow, int role, out IDevice device);
    }
    [ComImport, Guid("D666063F-1587-4E43-81F1-B948E807363F"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IDevice {
        [PreserveSig] int Activate(ref Guid iid, int ctx, IntPtr p, out IntPtr o);
        [PreserveSig] int OpenPropertyStore(int access, out IntPtr store);
        [PreserveSig] int GetId([MarshalAs(UnmanagedType.LPWStr)] out string id);
    }
    // Not documented by Microsoft, but used by every tool that switches the default device. Slots before
    // SetDefaultEndpoint are only placeholders.
    [ComImport, Guid("F8679F50-850A-41CF-9C72-430F290290C8"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IPolicyConfig {
        void a(); void b(); void c(); void d(); void e(); void f(); void g(); void h(); void i(); void j();
        [PreserveSig] int SetDefaultEndpoint([MarshalAs(UnmanagedType.LPWStr)] string id, int role);
    }
    [ComImport, Guid("BCDE0395-E52F-467C-8E3D-C4579291692E")] class Enumerator { }
    [ComImport, Guid("870AF99C-171D-4F9E-AF0D-E63DF40C2BC9")] class PolicyConfig { }
    public static string Get(int flow, int role) {
        IDevice d; string id;
        if (((IEnumerator)new Enumerator()).GetDefaultAudioEndpoint(flow, role, out d) != 0) return null;
        return d.GetId(out id) == 0 ? id : null;
    }
    public static void Set(string id, int role) {
        int r = ((IPolicyConfig)new PolicyConfig()).SetDefaultEndpoint(id, role);
        if (r != 0) Marshal.ThrowExceptionForHR(r);
    }
}
'@

function Get-Cable { Get-PnpDevice -PresentOnly -Class MEDIA -ErrorAction SilentlyContinue | Where-Object { $_.HardwareID -contains "VBAudioVACWDM" } }
# The first part of the names is translated by Windows ("Lautsprecher"), the part in brackets is not.
function Get-Endpoint($flow) { # 0 = playback, 1 = recording -> endpoint ID
    Get-PnpDevice -PresentOnly -Class AudioEndpoint -ErrorAction SilentlyContinue | Where-Object { $_.InstanceId -like "*{0.0.$flow.*" -and $_.FriendlyName -like "*(VB-Audio Virtual Cable)" -and $_.FriendlyName -notlike "*16*" } | Select-Object -First 1 | ForEach-Object { $_.InstanceId.Substring("SWD\MMDEVAPI\".Length).ToLower() }
}

function Get-Files {
    if (-not (Test-Path "$dir\VBCABLE_Setup_x64.exe")) {
        $zip = Join-Path ([IO.Path]::GetTempPath()) "winstream-vbcable-$PID.zip"
        try {
            Write-Host "Downloading VB-CABLE from VB-Audio ..."
            [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
            Invoke-WebRequest $url -OutFile $zip -UseBasicParsing
            $got = (Get-FileHash $zip -Algorithm SHA256).Hash
            if ($got -ne $sha256) { throw "Checksum does not match ($got). Nothing was installed." }
            Expand-Archive $zip $dir -Force
        } finally { Remove-Item $zip -ErrorAction SilentlyContinue }
    }
    $s = Get-AuthenticodeSignature "$dir\VBCABLE_Setup_x64.exe"
    if ($s.Status -ne "Valid" -or $s.SignerCertificate.Subject -notlike "CN=BUREL VINCENT*") { throw "The setup program is not signed by VB-Audio. Nothing was installed." }
}

function Invoke-Setup($switch) {
    $p = Start-Process "$dir\VBCABLE_Setup_x64.exe" -ArgumentList $switch, "-h" -WorkingDirectory $dir -PassThru
    if (-not $p.WaitForExit(120000)) { throw "The setup program is still waiting, probably for a Windows security question on the desktop. Answer it and run this script again." }
}

if ($Fetch) { Get-Files; Write-Host "Downloaded and verified: $dir"; return }

$before = 0..2 | ForEach-Object { [AudioDefault]::Get(0, $_) }
if ($Remove) {
    if (Get-Cable) { Get-Files; Invoke-Setup "-u" }
    Write-Host "VB-CABLE removed. Windows finishes this with the next restart."
    return
}
if (-not (Get-Cable)) {
    Get-Files
    Write-Host "Installing VB-CABLE (donationware by VB-Audio, www.vb-cable.com) ..."
    Invoke-Setup "-i"
    for ($i = 0; $i -lt 15 -and -not ((Get-Endpoint 0) -and (Get-Endpoint 1)); $i++) { Start-Sleep 1 }
    Start-Sleep 2 # Windows picks its defaults a moment after the devices appear
    foreach ($role in 0..2) { if ($before[$role]) { [AudioDefault]::Set($before[$role], $role) } }
} else { Write-Host "VB-CABLE is already installed." }

$cableIn, $cableOut = (Get-Endpoint 0), (Get-Endpoint 1)
if (-not $cableIn -or -not $cableOut) { throw "VB-CABLE is installed, but its devices are missing. Restart Windows and run this script again." }
foreach ($role in 0..2) { # programs find the microphone by themselves
    if (-not [AudioDefault]::Get(1, $role)) { [AudioDefault]::Set($cableOut, $role) }
}
if ([AudioDefault]::Get(0, 0) -eq $cableIn) { Write-Warning "VB-Audio Virtual Cable is the default playback device. Choose another one in the Windows sound settings, otherwise you hear your own microphone." }
Write-Host "VB-CABLE is ready. Programs find the browser's microphone as 'CABLE Output'."
