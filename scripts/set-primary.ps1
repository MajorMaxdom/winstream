# Macht einen Monitor zum Hauptbildschirm (Position 0,0) und verschiebt die anderen so,
# dass die Anordnung erhalten bleibt. Ohne -Apply wird nur angezeigt, was passieren würde.
# Aufruf: .\scripts\set-primary.ps1 -Device '\\.\DISPLAY2' [-Apply]
param(
    [Parameter(Mandatory = $true)][string]$Device,
    [switch]$Apply
)
$ErrorActionPreference = "Stop"

# Die Logik liegt komplett in C#: PowerShell kopiert Strukturen bei Zuweisungen,
# Felder wie cb/dmSize kämen sonst nie bei der Windows-API an.
Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;

public class DisplayInfo {
    public string Name; public string Adapter; public bool Primary;
    public int X, Y, W, H, Hz;
}

public static class Disp {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Ansi)]
    struct DEVMODE {
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string dmDeviceName;
        public short dmSpecVersion, dmDriverVersion, dmSize, dmDriverExtra;
        public int dmFields;
        public int dmPositionX, dmPositionY, dmDisplayOrientation, dmDisplayFixedOutput;
        public short dmColor, dmDuplex, dmYResolution, dmTTOption, dmCollate;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string dmFormName;
        public short dmLogPixels;
        public int dmBitsPerPel, dmPelsWidth, dmPelsHeight, dmDisplayFlags, dmDisplayFrequency;
        public int dmICMMethod, dmICMIntent, dmMediaType, dmDitherType, dmReserved1, dmReserved2, dmPanningWidth, dmPanningHeight;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Ansi)]
    struct DISPLAY_DEVICE {
        public int cb;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string DeviceName;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string DeviceString;
        public int StateFlags;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string DeviceID;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string DeviceKey;
    }

    [DllImport("user32.dll", CharSet = CharSet.Ansi)]
    static extern bool EnumDisplayDevices(string lpDevice, int iDevNum, ref DISPLAY_DEVICE dd, int dwFlags);
    [DllImport("user32.dll", CharSet = CharSet.Ansi)]
    static extern bool EnumDisplaySettings(string deviceName, int modeNum, ref DEVMODE devMode);
    [DllImport("user32.dll", CharSet = CharSet.Ansi)]
    static extern int ChangeDisplaySettingsEx(string deviceName, ref DEVMODE devMode, IntPtr hwnd, int flags, IntPtr lParam);
    [DllImport("user32.dll", CharSet = CharSet.Ansi)]
    static extern int ChangeDisplaySettingsEx(string deviceName, IntPtr devMode, IntPtr hwnd, int flags, IntPtr lParam);

    const int ENUM_CURRENT = -1, ATTACHED = 0x1, PRIMARY = 0x4, DM_POSITION = 0x20;
    const int CDS_UPDATEREGISTRY = 0x1, CDS_SET_PRIMARY = 0x10, CDS_NORESET = 0x10000000;

    public static List<DisplayInfo> List() {
        var list = new List<DisplayInfo>();
        for (int i = 0; i < 16; i++) {
            var dd = new DISPLAY_DEVICE();
            dd.cb = Marshal.SizeOf(typeof(DISPLAY_DEVICE));
            if (!EnumDisplayDevices(null, i, ref dd, 0)) break;
            if ((dd.StateFlags & ATTACHED) == 0) continue;
            var dm = new DEVMODE();
            dm.dmSize = (short)Marshal.SizeOf(typeof(DEVMODE));
            if (!EnumDisplaySettings(dd.DeviceName, ENUM_CURRENT, ref dm)) continue;
            list.Add(new DisplayInfo {
                Name = dd.DeviceName, Adapter = dd.DeviceString, Primary = (dd.StateFlags & PRIMARY) != 0,
                X = dm.dmPositionX, Y = dm.dmPositionY, W = dm.dmPelsWidth, H = dm.dmPelsHeight, Hz = dm.dmDisplayFrequency
            });
        }
        return list;
    }

    // Stage merkt eine Position vor (Registry), angewendet wird erst mit Apply.
    public static int Stage(string device, int x, int y, bool primary) {
        var dm = new DEVMODE();
        dm.dmSize = (short)Marshal.SizeOf(typeof(DEVMODE));
        if (!EnumDisplaySettings(device, ENUM_CURRENT, ref dm)) return -100;
        dm.dmFields = DM_POSITION;
        dm.dmPositionX = x;
        dm.dmPositionY = y;
        int flags = CDS_UPDATEREGISTRY | CDS_NORESET;
        if (primary) flags |= CDS_SET_PRIMARY;
        return ChangeDisplaySettingsEx(device, ref dm, IntPtr.Zero, flags, IntPtr.Zero);
    }

    // ---- CCD-API (SetDisplayConfig): funktioniert auch bei gemischten Adaptern ----
    [StructLayout(LayoutKind.Explicit, Size = 72)]
    struct PATH_INFO { [FieldOffset(0)] public uint dummy; }

    [StructLayout(LayoutKind.Explicit, Size = 64)]
    struct MODE_INFO {
        [FieldOffset(0)] public uint infoType;   // 1 = Source
        [FieldOffset(4)] public uint id;
        [FieldOffset(16)] public uint width;     // sourceMode
        [FieldOffset(20)] public uint height;
        [FieldOffset(28)] public int posX;
        [FieldOffset(32)] public int posY;
    }

    [DllImport("user32.dll")] static extern int GetDisplayConfigBufferSizes(uint flags, out uint numPaths, out uint numModes);
    [DllImport("user32.dll")] static extern int QueryDisplayConfig(uint flags, ref uint numPaths, [Out] PATH_INFO[] paths, ref uint numModes, [Out] MODE_INFO[] modes, IntPtr topologyId);
    [DllImport("user32.dll")] static extern int SetDisplayConfig(uint numPaths, PATH_INFO[] paths, uint numModes, MODE_INFO[] modes, uint flags);

    const uint QDC_ONLY_ACTIVE_PATHS = 2;
    const uint SDC_APPLY = 0x80, SDC_USE_SUPPLIED = 0x20, SDC_SAVE = 0x200, SDC_ALLOW_CHANGES = 0x400;

    // SetPrimaryCCD: Der Monitor an Position (tx,ty) kommt auf 0,0 (= Hauptbildschirm), alle anderen werden
    // um denselben Betrag verschoben. Gibt den Win32-Fehlercode zurück (0 = OK).
    public static int SetPrimaryCCD(int tx, int ty) {
        uint np, nm;
        int r = GetDisplayConfigBufferSizes(QDC_ONLY_ACTIVE_PATHS, out np, out nm);
        if (r != 0) return r;
        var paths = new PATH_INFO[np];
        var modes = new MODE_INFO[nm];
        r = QueryDisplayConfig(QDC_ONLY_ACTIVE_PATHS, ref np, paths, ref nm, modes, IntPtr.Zero);
        if (r != 0) return r;
        bool found = false;
        for (int i = 0; i < nm; i++)
            if (modes[i].infoType == 1 && modes[i].posX == tx && modes[i].posY == ty) found = true;
        if (!found) return -200;
        for (int i = 0; i < nm; i++) {
            if (modes[i].infoType != 1) continue;
            modes[i].posX -= tx;
            modes[i].posY -= ty;
        }
        return SetDisplayConfig(np, paths, nm, modes, SDC_APPLY | SDC_USE_SUPPLIED | SDC_SAVE | SDC_ALLOW_CHANGES);
    }

    public static int Apply() {
        return ChangeDisplaySettingsEx(null, IntPtr.Zero, IntPtr.Zero, 0, IntPtr.Zero);
    }

    // SetPrimary verschiebt alle Monitore um die Position des Zielmonitors und macht ihn zum Hauptbildschirm.
    // Reihenfolge: zuerst der neue Hauptbildschirm, dann die übrigen, dann alles auf einmal anwenden.
    // Schlägt ein Schritt fehl, werden die alten Positionen wieder vorgemerkt.
    public static void SetPrimary(string device) {
        var all = List();
        var target = all.Find(d => d.Name == device);
        if (target == null) throw new Exception("Monitor nicht gefunden: " + device);
        int dx = target.X, dy = target.Y;
        all.Sort((a, b) => (a.Name == device ? 0 : 1) - (b.Name == device ? 0 : 1));
        foreach (var d in all) {
            int r = Stage(d.Name, d.X - dx, d.Y - dy, d.Name == device);
            if (r != 0) {
                foreach (var o in all) Stage(o.Name, o.X, o.Y, o.Primary);
                throw new Exception("ChangeDisplaySettingsEx(" + d.Name + ") = " + r + ", alte Positionen wieder vorgemerkt");
            }
        }
        int rr = Apply();
        if (rr != 0) throw new Exception("Anwenden = " + rr);
    }
}
'@

$displays = [Disp]::List()
$target = $displays | Where-Object Name -eq $Device
if (-not $target) { throw "Monitor $Device nicht gefunden. Vorhanden: $($displays.Name -join ', ')" }

Write-Host "Aktuell:"
$displays | Format-Table Name, Adapter, Primary, X, Y, W, H, Hz -AutoSize | Out-String | Write-Host
Write-Host "Neu ($Device wird Hauptbildschirm):"
$displays | Select-Object Name, @{n='X';e={$_.X - $target.X}}, @{n='Y';e={$_.Y - $target.Y}}, W, H |
    Format-Table -AutoSize | Out-String | Write-Host

if (-not $Apply) { Write-Host "Nur Vorschau. Mit -Apply ausführen."; return }
# ChangeDisplaySettingsEx scheitert in der VM (Proxmox-Adapter + P620) mit DISP_CHANGE_FAILED,
# deshalb die CCD-API wie in den Windows-Anzeigeeinstellungen.
$r = [Disp]::SetPrimaryCCD($target.X, $target.Y)
if ($r -ne 0) { throw "SetDisplayConfig fehlgeschlagen: $r" }
Write-Host "Angewendet:"
[Disp]::List() | Format-Table Name, Primary, X, Y, W, H -AutoSize | Out-String | Write-Host
