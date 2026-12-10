# Richtet die automatische Windows-Anmeldung ein, damit winstream nach einem Neustart von selbst läuft.
#
#   .\scripts\set-autologon.ps1           fragt Benutzer und Windows-Passwort in einem Dialog ab
#   .\scripts\set-autologon.ps1 -Remove   automatische Anmeldung wieder ausschalten, Passwort löschen
#
# Das Passwort wird zuerst geprüft und dann verschlüsselt als LSA-Geheimnis abgelegt (wie bei Autologon von
# Sysinternals), nie im Klartext in der Registry. Administratoren dieses Rechners könnten es trotzdem auslesen.
# Außerdem gilt: Wer an die Konsole des Rechners kommt, ist nach einem Neustart ohne Passwort angemeldet.
# Nach einer Änderung des Windows-Passworts dieses Skript erneut ausführen.
param([switch]$Remove)
$ErrorActionPreference = "Stop"
$key = "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon"

if (-not ("Winstream.Lsa" -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
namespace Winstream {
public static class Lsa {
    [StructLayout(LayoutKind.Sequential)] struct STR { public ushort Length, Max; public IntPtr Buffer; }
    [StructLayout(LayoutKind.Sequential)] struct ATTR { public int Length; public IntPtr Root, Name; public int Attributes; public IntPtr Sd, Qos; }
    [DllImport("advapi32.dll")] static extern uint LsaOpenPolicy(IntPtr system, ref ATTR attr, uint access, out IntPtr policy);
    [DllImport("advapi32.dll")] static extern uint LsaStorePrivateData(IntPtr policy, ref STR key, IntPtr data);
    [DllImport("advapi32.dll")] static extern uint LsaClose(IntPtr h);
    [DllImport("advapi32.dll")] static extern int LsaNtStatusToWinError(uint s);
    [DllImport("advapi32.dll", CharSet = CharSet.Unicode, SetLastError = true)] static extern bool LogonUser(string u, string d, string p, int type, int provider, out IntPtr token);
    [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr h);

    static STR Make(string s) { return new STR { Length = (ushort)(s.Length * 2), Max = (ushort)(s.Length * 2 + 2), Buffer = Marshal.StringToHGlobalUni(s) }; }
    static void Check(uint s) { if (s != 0) throw new Win32Exception(LsaNtStatusToWinError(s)); }

    // value = null löscht das Geheimnis.
    public static void Store(string name, string value) {
        var a = new ATTR(); a.Length = Marshal.SizeOf(typeof(ATTR));
        IntPtr pol;
        Check(LsaOpenPolicy(IntPtr.Zero, ref a, 0x20, out pol)); // POLICY_CREATE_SECRET
        STR k = Make(name), v = new STR(); IntPtr pv = IntPtr.Zero;
        try {
            if (value != null) { v = Make(value); pv = Marshal.AllocHGlobal(Marshal.SizeOf(typeof(STR))); Marshal.StructureToPtr(v, pv, false); }
            uint s = LsaStorePrivateData(pol, ref k, pv);
            if (value == null && s == 0xC0000034) s = 0; // gab es nicht
            Check(s);
        } finally {
            LsaClose(pol); Marshal.FreeHGlobal(k.Buffer);
            if (pv != IntPtr.Zero) { Marshal.ZeroFreeGlobalAllocUnicode(v.Buffer); Marshal.FreeHGlobal(pv); }
        }
    }

    public static bool Valid(string user, string domain, string password) {
        IntPtr t;
        if (!LogonUser(user, domain, password, 2, 0, out t)) return false; // LOGON32_LOGON_INTERACTIVE, wie beim Start
        CloseHandle(t); return true;
    }
}}
'@
}

if ($Remove) {
    Set-ItemProperty $key AutoAdminLogon "0"
    Remove-ItemProperty $key DefaultPassword -ErrorAction SilentlyContinue
    [Winstream.Lsa]::Store("DefaultPassword", $null)
    Write-Host "Automatische Anmeldung ist aus."
    return
}

$cred = $Host.UI.PromptForCredential("Automatische Windows-Anmeldung", "Windows-Passwort des Benutzers, unter dem winstream laufen soll.", $env:USERNAME, "")
if (-not $cred) { throw "Abgebrochen, nichts geändert." }
$n = $cred.GetNetworkCredential()
$domain = if ($n.Domain) { $n.Domain } else { $env:COMPUTERNAME }
if (-not [Winstream.Lsa]::Valid($n.UserName, $domain, $n.Password)) { throw "Windows lehnt diese Anmeldung ab (Benutzer oder Passwort falsch). Nichts geändert." }

[Winstream.Lsa]::Store("DefaultPassword", $n.Password)
Remove-ItemProperty $key DefaultPassword -ErrorAction SilentlyContinue # Klartext aus älteren Einrichtungen
Remove-ItemProperty $key AutoLogonCount -ErrorAction SilentlyContinue  # würde nach n Anmeldungen abschalten
Set-ItemProperty $key DefaultUserName $n.UserName
Set-ItemProperty $key DefaultDomainName $domain
Set-ItemProperty $key AutoAdminLogon "1"
Write-Host "Automatische Anmeldung eingerichtet für $domain\$($n.UserName), gilt ab dem nächsten Neustart."
