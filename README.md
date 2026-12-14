# winstream

Self-hosted, low-latency remote desktop for Windows Server 2025. The desktop is encoded with NVENC and streamed to the browser over a single WebSocket (WebCodecs). Nothing has to be installed on the client.

Measured in the LAN: 1080p60 with 31 ms (p50) and 38 ms (p95) from the server's screen to the browser's canvas, see [docs/measurements.md](docs/measurements.md).

## Features

- **Picture:** H.264 with full colour resolution (4:4:4) for sharp coloured text, up to two screens in separate windows
- **Monitors:** shows the physical monitors while they are on. When they are off, winstream creates virtual monitors in the size of the browser window
- **[Single programs](#single-programs):** a start page offers the desktop, configured programs and the open windows; a program opens alone in the browser window, at its size
- **Input:** mouse, keyboard (layout of the server), touch as a trackpad or direct, on-screen keyboard, pointer lock
- **Sound:** what Windows plays, as Opus. Optionally the browser's [microphone](#microphone) in the other direction
- **Clipboard:** text, images and files in both directions
- **Shortcuts:** key combinations the local computer keeps to itself (Alt+Tab and others), "Lock Windows" (Win+L), screenshot as file or to the clipboard
- **Menu:** hidden at the edge of the window. Click its tab to open it, drag the tab to move it to any of the four edges
- **Connection indicator:** green, yellow or red with the current latency; pointing at it shows whether the network or the browser is to blame. The closed menu shows a dot only when something is wrong
- **[Signing out and locking](#signing-out-and-locking)**, also by itself when nobody is there
- **Slow networks:** bitrate and resolution drop in steps and recover by themselves
- **[Recording](#recording)** to MP4, with or without sound
- **[View-only links](#view-only-links)** for guests
- **Operation:** password, self-signed or own certificate, autostart with a supervisor, health check, installer with rollback

## Requirements

- Windows Server 2025 with Desktop Experience
- NVIDIA GPU with NVENC, driver installed (tested with a Quadro P620 and driver 582.99)
- **FFmpeg 8.0.x**, installed and pinned by `install.ps1`. 8.1 and newer no longer work with the drivers for Pascal cards (R580)
- Go 1.27 for building, installed by `install.ps1`
- A browser with WebCodecs: current Chrome, Edge or Firefox

Optional, `install.ps1` asks for each of them:

| What | Why | Script |
|---|---|---|
| SudoVDA | virtual monitors, needed when the real ones are off | `scripts\install-sudovda.ps1` |
| VB-CABLE | the browser's microphone in Windows programs | `scripts\install-vbcable.ps1` |
| Automatic Windows sign-in | winstream runs by itself after a restart | `scripts\set-autologon.ps1` |

## Install on a new computer

1. **Virtual machine only:** pass the graphics card through and switch on RDP in Windows.
2. **Graphics driver:** install the NVIDIA driver for your card and restart. For Pascal cards such as the P620 that is the R580 branch (tested: 582.99). `nvidia-smi` has to show the card. In a virtual machine, check that RDP works and then remove the emulated display (Proxmox: Display → none), otherwise windows can open on a screen nobody sees.
3. **Get the code.** In a PowerShell as administrator:

   ```powershell
   winget install --id Git.Git --exact
   ```

   Open a new PowerShell as administrator, so that it finds Git:

   ```powershell
   git clone https://github.com/MajorMaxdom/winstream.git C:\src\winstream
   cd C:\src\winstream
   ```

   The repository is private: Git opens a window to sign in to GitHub. With a ZIP download instead of Git, run `Unblock-File` on the ZIP before unpacking, otherwise Windows refuses to run the scripts.
4. **Install:** `.\scripts\install.ps1`. It installs FFmpeg and Go if they are missing, builds and tests winstream, and asks for the password and the optional parts: virtual monitors, microphone, automatic sign-in and the lock screen without Ctrl+Alt+Del.
5. **Over RDP only:** there is no picture while RDP is connected. Open winstream and choose "Bring the desktop back", or run `.\scripts\to-console.cmd`. Both end the RDP connection.
6. **Restart Windows once** and check that winstream comes back by itself.

If `winget` is missing or reports an error with its sources on a fresh Windows: install the updates of "App Installer" from the Microsoft Store or <https://aka.ms/getwinget>, then start `install.ps1` again. It continues where it stopped.

## Install and update

In a PowerShell as administrator:

```powershell
.\scripts\install.ps1 -Check       # only check, change nothing
.\scripts\install.ps1              # set up, or deploy a new version
.\scripts\install.ps1 -Uninstall   # remove autostart and firewall rule
```

Then open `https://<IP>:8443`. With the self-signed certificate, confirm the warning once or import `data\cert.pem` as trusted.

During an update the old version keeps running until the new one is built and tested. If the new one does not start, the old one comes back.

The installer asks for a winstream password. Change it with `.\scripts\set-password.ps1`. **Without a password, everybody in the LAN can control the desktop.** The firewall rule only lets the LAN in; winstream is not meant to be reachable from the internet.

## Install as an app

winstream can run in its own window without tabs and address bar.

- **Chrome, Edge:** icon in the address bar, or menu → "Install"
- **Android (Chrome):** menu → "Add to home screen"
- **iPhone, iPad (Safari):** Share → "Add to Home Screen". The app starts without the Safari bars; the iPhone has no full screen button, the app fills the screen anyway
- **Firefox** on macOS and Linux cannot install web apps. Use Chrome or Edge there

This only works if the browser trusts the certificate; confirming the warning is not enough. With the self-signed certificate, copy `data\cert.pem` to the client (never `key.pem`) and trust it there:

- **macOS:** open it in Keychain Access, then Trust → "Always Trust"
- **Windows:** double-click, "Install Certificate", store "Trusted Root Certification Authorities"
- **Linux (Chrome):** `certutil -d sql:$HOME/.pki/nssdb -A -t "P,," -n winstream -i cert.pem`

Open winstream with the address in the certificate: the IP at the time it was created, or the computer name.

On iPhone and iPad the simplest way is a reverse proxy with a certificate iOS already trusts, see [docs/caddy.md](docs/caddy.md). Trusting the self-signed certificate on iOS is not tested.

## Single programs

After signing in, the **start page** shows the desktop, the programs from `apps:` in `config.yaml` and the windows that are open right now. The desktop is at `/desktop`; old links like `/?screen=1` keep working.

A program opens in the browser **on its own**: winstream gives it a virtual monitor in the size of the browser window, maximizes it there and streams only that monitor, without the taskbar. Its dialogs open there as well; dialogs that appear on another monitor are fetched. This works with the physical monitors on and off. The button with the four squares in the menu goes back to the start page.

- An open window of a configured program is taken over, otherwise winstream starts it
- When the browser window closes, the program goes back to the primary monitor after 15 s and keeps running
- When the program is closed in Windows, the browser goes back to the start page
- Several programs in several tabs work (`app_max`, default 3). There is one keyboard: the tab in front gets the keys
- All programs run in the one Windows session; the desktop view shows them on their own monitors at the right

## Touch

On phones and tablets touch works like the **trackpad** of a laptop, the picture stays still:

| Gesture | Effect |
|---|---|
| move one finger | moves the pointer, nothing is pressed. Fast swipes go further, slow ones are finer |
| tap | click where the pointer is |
| tap twice | double click |
| tap, touch again and move | drag with the button pressed (select text, move windows) |
| two-finger tap or long press | right click |
| move two fingers | scroll |

The button with the arrow in the menu switches to **direct touch**: the finger is the pointer, a tap clicks where the finger is, dragging presses the button. The browser remembers the choice. The keyboard button opens the on-screen keyboard.

## Recording

Open "Manage" in the menu (icon with two people). "Start recording" records **the screen shown in this window**.

The checkbox **"with sound"** decides whether the file has a sound track. The browser remembers the choice, the default is on.

| | with sound | without sound |
|---|---|---|
| Picture | H.264, 30 fps, native resolution | the same |
| Sound | everything the default playback device of Windows plays, AAC 160 kbit/s | no audio track at all, sound is not captured |

Good to know:

- The sound is recorded on the server. It does not matter whether the sound is switched on in your browser.
- The browser's microphone is not recorded, only what Windows plays.
- The choice applies to the whole recording. To change it, stop and start again.
- While recording, every browser on that screen shows a red "REC", guests too. The recording continues when you close the browser.
- It does not depend on the quality of the stream: a slow network does not make the recording worse.
- One recording at a time, at most 4 hours. It stops when less than 5 GB are free on the disk.
- If the monitor changes its size, the recording continues in a new file.
- Files are in `data\recordings` and can be downloaded and deleted in the same panel. winstream never deletes them by itself.

## View-only links

"Manage" → "Create link" makes a link for the screen of this window, valid for 15 minutes to 24 hours. Guests see the picture and can listen, but have no mouse, keyboard, clipboard, files or settings.

Guests can only watch while somebody with the password is connected. A link can be revoked at any time, and restarting winstream revokes all of them. Links need a password to be set.

The same panel shows who is connected, disconnects others and restarts winstream or Windows.

## Signing out and locking

A sign-in lasts 7 days. In "Manage" under "Leave":

- **Sign out** removes the sign-in from this browser.
- **Sign out all devices** makes every sign-in and every view-only link invalid, for example after losing a notebook. The password stays the same.
- **Lock desktop** disconnects all browsers and shows the Windows sign-in on the monitors. All programs keep running. The next browser that connects with the winstream password unlocks it again, which takes about 2 s.

With automatic Windows sign-in, anybody in front of the monitors can use the desktop. winstream can lock it by itself when nobody is there: no browser connected, no recording running, and no mouse or keyboard used. Set the minutes in `config.yaml` and restart winstream:

```yaml
lock_after: 10
```

A browser that stays open counts as connected, so nothing is locked then.

The button unlocks by itself as soon as a browser connects. After Win+L (also in the key menu: "Lock Windows") the Windows lock screen appears in the browser; sign in there with the Windows password (tested). Windows Server asks for Ctrl+Alt+Del first, which a browser cannot send. `install.ps1` offers to switch that off with the policy `DisableCAD`; by hand (as administrator):

```powershell
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System' DisableCAD 1
```

## Microphone

Windows needs a virtual sound card for this. `scripts\install-vbcable.ps1` installs [VB-CABLE](https://www.vb-cable.com) by VB-Audio. It is donationware: if you find it useful, please support its author. The default playback device stays what it was.

After that the menu shows a microphone button. Windows programs find the microphone as "CABLE Output". It never starts by itself, and only one browser has it at a time. If programs hear nothing, check Settings → Privacy & security → Microphone in Windows.

## Operation

- Scheduled task `winstream`: `Stop-ScheduledTask winstream`, `Start-ScheduledTask winstream`
- Scheduled task `winstream-secure` (SYSTEM): the helper for UAC dialogs, log `data\secure.log`
- Log: `data\winstream.log`
- Settings: `config.yaml`, explained in [config.example.yaml](config.example.yaml). They are read at startup
- `https://<IP>:8443/healthz` answers without a password: 200 and `{"status":"ok"}`, otherwise 503 and the reason: `session` (RDP connected, locked or UAC prompt), `gpu`, `stream` (no pictures). Signed-in users also see version, screens, frame rate, bitrate and connected browsers
- The supervisor checks every 10 s and restarts winstream after three failures, but not for `session` and `gpu`, where a restart does not help

### Your own certificate

In `config.yaml`, then restart the task:

```yaml
tls:
  mode: "file"
  cert: "data/server.crt"   # PEM, with intermediate certificates
  key: "data/server.key"    # PEM, without a password
```

A renewed certificate is picked up within 30 s, without a restart. For a reverse proxy see [docs/caddy.md](docs/caddy.md).

### UAC dialogs

UAC dialogs appear on the **secure desktop**, which Windows hides from normal programs. The task `winstream-secure` runs a small helper as SYSTEM from boot on (set up by `install.ps1`, log: `data\secure.log`). While a UAC dialog is open, winstream captures the picture and sends mouse and keyboard through this helper, so the dialog can be seen and confirmed in the browser.

- Only administrators can talk to the helper, and it only accepts `bin\winstream.exe` from the same folder. winstream checks in turn that the helper really runs as SYSTEM
- The browser draws the pointer there too, with the position from the helper
- The Windows lock screen (Win+L) is a secure desktop too and appears the same way. To sign in there, Ctrl+Alt+Del must be switched off (see "Signing out and locking")
- Remove it with `.\scripts\install-secure.ps1 -Remove`. UAC dialogs are then invisible again

### RDP and the console

winstream can only capture the **console** session. Connecting with RDP pulls the session away from it, and after closing RDP it stays away. Both mean: no picture. If RDP was closed, winstream brings the desktop back by itself as soon as somebody is connected. While RDP is in use, the page offers **"Bring the desktop back"**: this ends the RDP connection. From within RDP, `scripts\to-console.cmd` (as administrator) does the same.

### If something goes wrong

| What happens | What winstream does |
|---|---|
| Server crashes or hangs | the supervisor restarts it, the browser reconnects |
| Connection goes silent (Wi-Fi, standby) | the browser notices after about 10 s and reconnects |
| No picture because of RDP, lock screen or graphics card (UAC dialogs: see above) | the page shows the reason and continues by itself afterwards |
| The page itself does not start | it says so and reloads every 10 s until it works |
| A new version has a broken page | a test opens the page in a browser before deploying, the old version stays |
| A new version does not start | `install.ps1` goes back to the old one |

RDP remains the emergency access if none of this helps.

## Known limits

- Ctrl+Alt+Del cannot be sent: the key menu opens the Task Manager instead, and the lock screen needs `DisableCAD` (see "Signing out and locking")
- Recordings and the two live screens share one encoder chip. Small cards such as the P620 reach their limit with two large screens
- Content protected by DRM stays black

## Development

```powershell
.\scripts\build.ps1                         # vet, test, build
Copy-Item config.example.yaml config.yaml
.\bin\winstream.exe -config config.yaml     # -web web serves the frontend from disk, -print-ffmpeg shows the command line
```

Against a running server:

```powershell
go run ./server/cmd/smoketest -d 30s        # connecting < 2 s and >= 30 fps; -input, -clip
go run ./server/cmd/uitest                  # the page in a headless Edge; -audio, -freeze, -detach, -web web (before deploying)
go run ./server/cmd/apitest                 # links, permissions, recording; -restart, -leave (locks and unlocks)
go run ./server/cmd/uactest                 # opens a UAC dialog, checks picture and Esc through winstream
go run ./server/cmd/uactest -open           # only opens a UAC dialog, to answer it by hand
```

| Folder | Content |
|---|---|
| `server/` | Go server (`cmd/winstream`), test and measuring tools, `internal/…` |
| `web/` | frontend, vanilla JS, embedded in the binary |
| `docs/` | [protocol](docs/protocol.md), [measurements](docs/measurements.md), [Caddy](docs/caddy.md) |
| `scripts/` | installation, build, autostart, firewall, password, drivers |

Open points are in [TODO.md](TODO.md), changes in [CHANGELOG.md](CHANGELOG.md).
