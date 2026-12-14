# Changelog

Format based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), versions follow [SemVer](https://semver.org/).

## [2.1.0] - 2026-12-14

### Added
- Key menu: "Lock Windows" (Win+L). The server locks with LockWorkStation, because Windows ignores an injected Win+L. Only the host can lock, guests have no input. Sign in again in the browser (needs the policy `DisableCAD`)

### Changed
- `install.ps1` checks the policy `DisableCAD` and offers to set it, so the lock screen can be used from the browser

### Fixed
- `uitest` with physical monitors: the touch checks tap relative to the picture (it is shown at its own size in the middle of the window), and the test browser gets a simulated sound output and a tone file as microphone (the audio clock of headless Edge 159 did not run, so the microphone stayed silent)
- `uitest` waits up to 15 s for the screenshot (encoding the full picture as PNG sometimes took longer than 5 s)

## [2.0.1] - 2026-12-14

### Fixed
- On a fast network (shortest round trip under 10 ms) a full send buffer no longer counts as a slow network: the browser does not read the pictures fast enough (for example software decoding of 4:4:4 with several streams). Instead of lowering the bitrate to 12 %, the server asks the browser to lower its load: first 4:2:0 (with "Automatic" colour), then the frame rate. Only after that the network steps apply. The indicator says "This browser cannot decode the pictures fast enough" instead of blaming the network
- The browser reports the shortest round trip of its pings to the server

## [2.0.0] - 2026-12-14

### Added
- Single programs (Appstream): a start page at `/` with the desktop, the programs from `apps:` and the open windows. A program gets its own virtual monitor in the size of the browser window, maximized, captured without the taskbar (`ddagrab` region). Dialogs that open elsewhere are fetched, a closed program leads back to the start page, the window returns to the primary monitor when the stream ends. Works with physical and virtual monitors. `GET /api/apps`; WebSocket `?app=N` and `?window=ID`; config `apps`, `app_max`
- Menu button "Start page"; the installed app starts on the start page, the desktop is at `/desktop`
- `smoketest -app N`, `uitest -app` and `-start`, live tests `WINSTREAM_APPS=1` in `apps` and `screens`

### Changed
- README: the Windows lock screen appears in the browser and can be unlocked there once Ctrl+Alt+Del is switched off (`DisableCAD`, set on this server)

## [1.4.1] - 2026-12-13

### Fixed
- UAC dialogs: the pointer crawled, because only the video showed it and the video changes rarely on the dialog. The browser now draws the pointer there as well, with the position from the helper (the standard arrow if no shape is known)
- The helper reads the pointer position on the secure desktop, so touch in trackpad mode works there too, and it uses real pixels, so clicks land in the right place with display scaling above 100 %

## [1.4.0] - 2026-12-13

### Added
- UAC dialogs can be seen and confirmed in the browser. A helper runs as SYSTEM (task `winstream-secure`, set up by `install.ps1`); while the secure desktop is active, winstream captures and sends input through it. Only administrators can reach it, and both sides check each other
- `uactest` opens a UAC dialog and checks picture and input through winstream

## [1.3.1] - 2026-12-13

### Fixed
- iPhone and iPad: every tap clicked twice, because Safari also sends mouse events after a touch. Menus opened and closed at once, a single tap became a double click, and tap-and-drag did not work

## [1.3.0] - 2026-12-13

### Added
- Touch works like a trackpad: one finger moves the pointer without pressing anything, a tap clicks, a two-finger tap or a long press is a right click, two fingers scroll, tap and touch again and move drags. The button with the arrow in the menu switches to direct touch (the finger is the pointer), the browser remembers the choice
- iPhone and iPad: winstream can be added to the home screen and then starts without the Safari bars

### Changed
- On touch screens a long press no longer selects text of the page or opens the menu of the browser
- The full screen button is hidden where the browser cannot do full screen (iPhone). On the iPad it uses the full screen of Safari
- README: step by step guide for a new computer
- `install.ps1` says so if `winget` is missing or fails
- The test programs look for the password file in the folder they are started from, not in `C:\src\winstream`

### Fixed
- The tab of the menu could sit 1 px off the middle

## [1.2.0] - 2026-12-11

### Changed
- The bar at the top is gone. The menu at the edge is now there in the window too, not only in full screen, and the picture uses the whole window
- The tab of the closed menu shows a yellow or red dot when the connection is not good; the latency is in the open menu, everything else in the tooltip
- "REC" is a badge of its own in the picture, so that it is visible while the menu is closed
- Short pauses because the encoder restarts (a guest joins, settings change) no longer count as a bad network

## [1.1.0] - 2026-12-11

### Added
- The menu in full screen can be moved: drag its tab along any of the four edges. The browser remembers the place

### Changed
- Settings and other panels move aside when the full screen menu is open next to them
- `uitest -web web` checks the page from the project folder before it is deployed, `-shot-menu` takes a screenshot of the full screen menu

## [1.0.0] - 2026-12-11

First stable version. The program is the same as 0.24.0; the remaining tests on the real machine are done.

### Verified
- Sound and lips fit together, the microphone is clear in Windows programs
- Monitors without power: picture and sound keep running, and winstream switches back by itself once they are on again
- Restarting Windows with the button: picture and sound are back by themselves after 31 s
- Key combinations and "Sign out all devices" on the running server

## [0.24.0] - 2026-12-10

### Added
- "Sign out" and "Sign out all devices" in the manage panel. The second one also ends all view-only links
- "Lock desktop": the monitors show the Windows sign-in, programs keep running, and connecting with winstream unlocks it. With `lock_after` this happens by itself when nobody is there (off by default)
- Menu with key combinations the local computer keeps to itself: Alt+Tab, Win+Tab, Win+D, Alt+F4, Print Screen. It replaces the button for the Task Manager, which is in there too
- Screenshot in full resolution, as a file or to the local clipboard
- The status dot shows how good the connection is, with the latency next to it; its tooltip names the network or the browser as the cause

### Changed
- After RDP was closed, the desktop comes back by itself as soon as a browser is connected
- While the desktop is away (RDP, lock screen, UAC prompt), FFmpeg is no longer started in vain every 2 s, and the picture returns faster
- The restart button starts winstream again at once instead of after 1 s

### Fixed
- The microphone no longer keeps listening after the connection was ended on purpose
- The status line stayed at "No picture" although pictures were arriving again after RDP or a UAC prompt
- The settings can be operated with the keyboard; the keys went to Windows before
- The server waits until the browser has received the reason for a disconnect, so that it does not connect again by itself
- The browser tests and `measure.ps1` could lock the Windows account, RDP included: with every fresh profile Edge tries an empty password, and ten of these within ten minutes are too many. The tests now use prepared profiles

## [0.23.0] - 2026-12-10

### Added
- winstream can be installed as an app (own window, icon, shortcut for the second screen). Needs a certificate the browser trusts, see README
- If no pictures arrive, the page shows the reason (RDP, lock screen, UAC prompt, graphics card) and continues by itself once it is gone
- "Bring the desktop back" on the page ends an RDP connection and attaches the session to the console again
- A page that cannot start says so and reloads every 10 s. Before, a browser that had loaded a broken version stayed dead
- The build opens the page in a real browser; a broken page is no longer deployed

### Fixed
- `to-console.cmd` failed with error 5023 in windows that were opened before RDP connected, because `%SESSIONNAME%` was outdated there

## [0.22.0] - 2026-12-10

### Added
- Recordings with or without sound: checkbox "with sound" in the panel (default on, remembered by the browser). Without it, the file has no audio track. The README explains recording
- `install.ps1` also offers VB-CABLE for the microphone

### Changed
- Everything is in English: page, log, scripts, code and documentation. The docs are now called `docs/protocol.md` and `docs/measurements.md`
- Log keys changed with it, for example `msg=measurement values=…` instead of `msg=Messung werte=…`

### Fixed
- Audio calls into Windows could use an outdated stack address when Go moved the stack (same kind of bug as in 0.5.1, found while reading the code, no crash observed)

## [0.21.0] - 2026-12-10

### Added
- Microphone: the browser's microphone arrives in Windows as "CABLE Output" (button with the microphone). Needs the
  virtual sound card VB-CABLE, `scripts/install-vbcable.ps1` installs it and leaves the default playback device alone.
  It never starts by itself; the browser that switches it on last has it. Echo is removed in the browser.

## [0.20.0] - 2026-12-10

### Added
- "Manage" panel (icon with two people): shows who is connected and disconnects others. A disconnected browser
  does not come back on its own, it offers a "Reconnect" button.
- View-only links: valid for 15 minutes to 24 hours, revocable, for one screen. Guests see the picture and can listen,
  but have no mouse, keyboard, clipboard, files or settings. They can only watch while a regular user is connected
  (15 s grace), and cannot slow the stream down. Restarting winstream revokes all links.
- Recording of one screen with sound to MP4 (30 fps, up to 4 hours, stops when less than 5 GB are free). Files are in
  `data/recordings` and can be downloaded and deleted in the panel. A red "REC" appears in every browser on that screen.
- Restart buttons for winstream and Windows, both with confirmation.
- A renewed certificate (`tls.mode: file`) is used within 30 s, without a restart.
- `server/cmd/apitest` checks links, permissions, recording, disconnecting and restarting against a running server.

## [0.19.0] - 2026-12-10

### Added
- The browser draws the mouse pointer itself, so it follows the hand without delay. Shape and size come from Windows. With a captured mouse and with touch it is drawn at the reported position. The setting "Mouse pointer" puts it back into the video

## [0.18.0] - 2026-12-10

### Fixed
- A tab in the background counted as overloaded and lowered the frame rate to 30 for good

### Added
- If the page is not visible for 10 s, the picture pauses (sound continues). If nobody else is watching, the encoder stops too. On return it continues at full frame rate
- `install.ps1` also sets up, after asking, the driver for virtual monitors (`install-sudovda.ps1`) and the automatic Windows sign-in (`set-autologon.ps1`)

## [0.17.0] - 2026-12-10

### Added
- `/healthz` shows signed-in users all details: version, uptime, mode, screens (size, pictures/s, Mbit/s, colour, quality) and connected browsers (address, duration, sound, pictures sent and dropped). Without signing in it remains the plain state

## [0.16.0] - 2026-12-10

### Added
- Supervisor (`winstream.exe -watch`, used by the autostart): restarts the server after a crash or hang and always ends FFmpeg with it
- `/healthz` tells whether streaming is really possible (session on the console, GPU, pictures arriving) and otherwise answers 503
- `scripts/install.ps1`: check requirements, set up, update (with a way back to the old version), remove
- The log file is limited to 10 MB, the previous one stays as `winstream.log.1`

### Changed
- The browser notices a silent connection (Wi-Fi gone, standby) after about 10 s and reconnects, at once when the network is back or the window becomes visible again
- winstream and FFmpeg run with normal priority instead of "below normal"
- If FFmpeg hangs for 10 s without a picture, it is restarted
- `build.ps1` stops when tests fail

## [0.15.0] - 2026-12-10

### Added
- Sound: winstream captures what Windows plays (WASAPI loopback) and sends it as Opus. Button in the toolbar, off the first time, remembered afterwards
- The statistics show age and buffer of the sound; `uitest -audio` checks playback

## [0.14.0] - 2026-12-10

### Added
- Dynamic bitrate and resolution: if the network cannot keep up, the quality drops in three steps (50, 25, 12 %) and rises again by itself. The settings panel shows when it is lowered
- `server/cmd/nettest`: receiving over an artificially throttled connection

### Fixed
- Colours in the scaled-down picture (`capture.width`) were slightly wrong

## [0.13.0] - 2026-12-10

### Added
- Full colour resolution (H.264 4:4:4): coloured text stays sharp. If the browser cannot keep up, it goes back to 4:2:0 by itself
- Settings panel in the toolbar: colour resolution, bitrate, frame rate and picture size (1:1 without scaling)
- `encoder.chroma` (auto | 420), `latbench -chroma`, UI test `server/cmd/uitest`

### Fixed
- `capture.width`/`height` did not work (`scale_d3d11` needs a fixed output format)

## [0.12.2] - 2026-12-10

### Changed
- The statistics in the picture are hidden at the start (the button in the toolbar shows them)

## [0.12.1] - 2026-12-10

### Fixed
- Files dragged into the window were overwritten at Ctrl+V by the old content of the local clipboard

## [0.12.0] - 2026-12-10

### Added
- Files to Windows: paste with Ctrl+V or drag them into the window (progress display, up to 8 GB)
- Files from Windows: copy them and download with the button in the toolbar, several files and folders as ZIP

## [0.11.0] - 2026-12-10

### Added
- A button shows the other physical monitor in the same window, also in full screen

## [0.10.0] - 2026-12-10

### Added
- The clipboard also transfers images in both directions (for example screenshots), as PNG up to 32 MB

## [0.9.1] - 2026-12-10

### Fixed
- Gathering windows (button, and when switching to virtual screens) missed maximized windows whose normal position was already on the target screen

## [0.9.0] - 2026-12-10

### Added
- A button in the toolbar switches the physical monitors on and completely off with DDC/CI, the mode changes right afterwards

## [0.8.0] - 2026-12-10

### Added
- Shared clipboard for text: what is copied in Windows arrives on the browser's computer, Ctrl+V (Mac: Cmd+V) pastes what was copied there into Windows, plus a button in the toolbar
- Mode `auto` follows the physical monitors while running too: switched on → they are mirrored in their own resolution, all off → virtual monitors in window size
- `smoketest -clip` checks the clipboard

### Changed
- `screens.framerate` (60) also applies to physical monitors (values and correction in `docs/measurements.md`)

## [0.7.0] - 2026-12-10

### Changed
- Latency with virtual monitors lowered from about 90 to 31 ms (Chrome, 1080p): monitor at 120 instead of 60 Hz (`screens.refresh`), stream at 60 pictures/s (new: `screens.framerate`)

### Added
- `latbench` measures the latency on the server without a browser

## [0.6.1] - 2026-12-10

### Added
- The latency measurement also reports frame rate and decoder time
- First results in `docs/measurements.md`

## [0.6.0] - 2026-12-10

### Added
- Running behind Caddy: `trusted_proxies` in `config.yaml` (real client address for the log and the delay after wrong passwords), instructions in `docs/caddy.md`

### Changed
- Authentik is no longer part of the plan, winstream signs users in with its own password only

## [0.5.2] - 2026-12-10

### Changed
- If the browser's decoder cannot keep up, the server lowers the frame rate of this screen (30, then 20 fps) instead of only restarting the encoder. After a reload or a change of size the full rate applies again
- On overload the browser reports diagnostic values to the server log

## [0.5.1] - 2026-12-10

### Fixed
- Crash of the server (exit code 2) when querying monitors: Windows wrote results to an outdated stack address when Go moved the stack during the DXGI call

## [0.5.0] - 2026-12-10

### Added
- **Sign-in with a password** (`scripts/set-password.ps1`): PBKDF2 hash in `data/auth.json`, signed session cookie (7 days), delay after 5 wrong attempts. Without a password access stays open, and the server warns in the log
- Protection against foreign web pages: origin check for the WebSocket and the sign-in, Content Security Policy, no embedding in frames
- **Selectable scaling** (75–200 %, remembered per screen in the browser). Above 100 % only the Windows scaling changes, the picture keeps its full resolution
- `smoketest` aborts if the screen is in use

## [0.4.1] - 2026-12-10

### Added
- Latency measurement with a timestamp in the picture (button "Measure latency"), not validated yet

### Fixed
- Virtual monitors sometimes got an earlier resolution (measured: 2560×1288 wanted, 1704×924 received). The resolution is now checked and corrected, and arrangements with virtual monitors are no longer stored in Windows
- A browser that was too slow caused an encoder restart every 1–2 s. The interval now grows up to 12 s
- Encoders are stopped before every change of the screen arrangement and no longer run twice on a restart. The reason was a bluescreen (0x119, GPU engine could not be reset) during such a series of restarts; a connection is likely but not proven

## [0.4.0] - 2026-12-09

### Added
- **Sharp picture on Retina displays and phones:** the virtual monitor renders in display pixels (CSS size × `devicePixelRatio`, at most `screens.max_pixels` = 2560×1440). winstream sets the matching Windows scaling per monitor (undocumented DPI API of the display settings). Measured: MacBook 1704×924 @2 → 2600×1414 at 150 %, phone 390×700 @3 → 1168×2100 at 175 %. Windows allows only as much scaling as keeps about 600 logical pixels on the shorter side
- **Touch:** tap = click, long press (0.5 s) = right click, drag = drag with the mouse, two fingers = scroll (natural direction). A double tap at almost the same spot uses the same position, so that Windows recognizes the double click. Browser zoom and scrolling are disabled on the page
- **On-screen keyboard:** a button (touch devices only) opens the phone's keyboard. The text goes to Windows as Unicode (`text` message, KEYEVENTF_UNICODE), backspace and Enter as keys. While the keyboard is open, the resolution does not follow
- The statistics show the Windows scaling
- Smoke test: `-dpr`

## [0.3.1] - 2026-12-09

### Fixed
- Narrow, tall windows produced an almost square virtual monitor with borders: the minimum width was rigidly set to 800 (measured 800×920). Windows that are too small or too large are now scaled proportionally, the aspect ratio is kept. The minimum size is now 640×480 (for example 400×1100 → 640×1760)

### Verified
- Cleaning up after disconnecting works: the virtual monitor is removed after 15 s, Lenovo 1 is the primary screen again, the arrangement is exactly as before

## [0.3.0] - 2026-12-09

### Added
- **Dynamic resolution (moved up from stage 5):** if the physical monitors are off (DDC/CI, VCP 0xD6), winstream creates a virtual monitor (SudoVDA) in the size of the browser window on connecting and makes it the primary screen. Windows are moved there. If the window size changes and stays stable for 1 s, the monitor is replaced in the new size (portrait too). Measured: 60–220 ms until the new monitor, longest still picture 0.75 s. 15 s after disconnecting, the monitor is removed and the previous primary screen restored
- If the physical monitors are on, they are streamed (screen 1 = primary screen, 2 = next one)
- **Several screens:** `?screen=N` selects the screen, each has its own encoder. The new button "Open another screen in a new window" opens screen 2 in its own window (virtual: second virtual monitor in that window's size). Input and "gather windows" apply to the screen of the window
- Configuration `screens` (mode auto|physical|virtual, max, refresh, idle)
- Protocol: `size` (client → server), `screen` and `error` (server → client), see `docs/protocol.md`
- Smoke test: `-screen`, `-w`, `-h`, `-resize WxH`; the input test takes the position of the screen from the server

### Changed
- `capture.output` is no longer used; the captured monitor is determined by its name
- The width of virtual monitors is rounded down to multiples of 8 (the reason was wrong, removed in 0.4.1)

## [0.2.9] - 2026-12-09

### Added
- Virtual display driver SudoVDA 1.10.9 installed. Package `vdisplay` (IOCTL control: create/remove monitor, render GPU, watchdog) and test program `vdtest`. Result: a virtual monitor of 1366×900 appears after 270 ms as an output of the P620 and is captured with ddagrab + NVENC

### Changed
- Restart after encoder errors first after 100 ms, with repeated errors up to 2 s. A change of the screen arrangement therefore costs about 0.7 s instead of 2.4 s of still picture
- With `-log`, panics are written to the log file; exit code 3 if the log file cannot be opened

## [0.2.8] - 2026-12-09

### Added
- Button "Gather windows": moves all normal windows that are not on the streamed monitor to its centre. Maximized windows stay maximized, taskbar and desktop are not touched

## [0.2.7] - 2026-12-09

### Added
- Autostart (moved up from stage 7): `scripts/install-autostart.ps1` creates the task "winstream". It starts at sign-in with highest privileges in the user's context, restarts up to 5 times, one instance
- `-log <file>`: logs to a file, including the messages of net/http
- winstream.exe is built without a console window (`-H windowsgui`), FFmpeg starts without a window too (`CREATE_NO_WINDOW`)

### Notes
- After a restart, Windows shows the sign-in screen only on the primary screen (now Lenovo 1). The Proxmox console then stays black. Emergency access is RDP; autologon is needed for the stream after a restart

## [0.2.6] - 2026-12-09

### Fixed
- The stream failed after another monitor became the primary screen: Windows counts the DXGI adapters starting with the adapter of the primary screen, and the index found at startup no longer matched. The NVIDIA GPU is now looked up with DXGI at every encoder start and every position query (vendor ID 0x10DE). The search with an FFmpeg probe is gone

### Added
- `scripts/set-primary.ps1`: makes a monitor the primary screen and keeps the arrangement. Uses SetDisplayConfig, because ChangeDisplaySettingsEx fails in the VM (Proxmox adapter + P620) with DISP_CHANGE_FAILED. Without `-Apply` it only shows a preview

## [0.2.5] - 2026-12-09

### Changed
- Mac clients: Cmd acts as Ctrl (Cmd+C/V/Z… as usual). Keys pressed together with Cmd are released at once, because macOS does not report their keyup

### Added
- Button "Windows key" in the menu

## [0.2.4] - 2026-12-09

### Added
- The server delivers the page with `Cache-Control: no-cache`, and the page reloads itself after a server update (version check with the `hello` message). A hard reload is no longer needed for updates, which was not possible with forwarded keys anyway

## [0.2.3] - 2026-12-09

### Changed
- Constant rhythm again, now 120 Hz with repeated pictures (`dup_frames: true`). With 0.2.2 the picture felt more delayed on the MacBook (Firefox, 5 GHz Wi-Fi). Suspected causes: with a still picture only 1–2 packets per second arrived, the client's Wi-Fi then goes into power saving, and a decoder that holds back a picture only shows it with the next one.
  Measured on the server (mouse moving, 30 s): 0 gaps > 25 ms, 2.7 Mbit/s; still picture ~100 fps at 6 Mbit/s. 90 Hz was worse (14 gaps > 25 ms)

### Added
- Diagnostics in the statistics: largest receiving gap and gaps > 40 ms per second (network), and the time from receiving to output (decoder)

## [0.2.2] - 2026-12-09

### Fixed
- Stutter ("micro freezes"): at 60 Hz with repeated pictures, the polling clock of ddagrab drifted against the monitor clock (59.95 Hz). About 9 frames per second arrived one period late (measured on the server: 65 gaps > 25 ms in 15 s). Now ddagrab polls at 120 Hz and only delivers real changes (`dup_frames: false`): 0–8 gaps > 25 ms in 40 s

### Changed
- Rate control VBR instead of CBR: ~1–2 Mbit/s for a still picture instead of a constant 20 Mbit/s. CBR had brought every frame to ~40 KB. Nominal bitrate 40M (related to 120 fps, at most ~20–25 Mbit/s in practice)
- Mouse movements produce their own frames, also between monitor updates: up to ~70 fps while moving, only one or two frames per second for a still picture (the fps display then drops, which is intended)
- The smoke test moves the mouse by default (`-wiggle`) and measures frame gaps and frame sizes

## [0.2.1] - 2026-12-09

### Fixed
- The picture got stuck every 10 to 50 s: the browser requested an IDR even for short bursts of frames (network jitter), and every IDR means ~350 ms of still picture because of the encoder restart. Now only with a backlog of more than 30 frames
- The server buffers up to 4 frames per client before dropping (previously 1). Short TCP hiccups no longer cause an IDR, latency keeps its upper limit
- With a captured mouse the pointer was much too fast (raw sensor values plus Windows acceleration). Now the local mouse speed applies, converted 1:1 to picture pixels, and the pointer stays on the streamed monitor
- The DXGI query of the monitor position (peaks > 10 ms) no longer runs in the input path

### Added
- Fold-out side menu in full screen (tab at the left edge)
- The log names the reason of every IDR request

## [0.2.0] - 2026-12-09

Stage 2: input.

### Added
- Mouse (absolute, pixel-accurate on the streamed monitor), all five mouse buttons, wheel including horizontal and high resolution
- Pointer lock (relative movement) with a button, Esc ends it
- Keyboard by scancode: the de-DE layout of Windows applies; umlauts, AltGr, `<>|` and dead keys work
- Button instead of Ctrl+Alt+Del (Task Manager), keyboard lock in full screen
- No stuck keys: released on loss of focus and on disconnect
- Monitors are found with DXGI and logged at startup, DPI-aware
- Smoke test `-input` checks the input path end to end

### Changed
- The local mouse pointer is hidden over the picture, the pointer in the video counts
- The statistics can only be toggled with the button (F2 now goes to Windows)

## [0.1.1] - 2026-12-09

### Fixed
- The picture now fits the window size with the correct aspect ratio and is no longer cut off

## [0.1.0] - 2026-12-09

Stage 1: picture in the browser.

### Added
- Go server with embedded frontend, HTTPS (self-signed, file, or off for Caddy) and WebSocket `/ws`
- Capture and encoding with FFmpeg (`ddagrab` + `h264_nvenc`, frames stay on the GPU); the NVIDIA GPU is found automatically
- Backpressure: at most one pending frame per client, only keyframes after a loss, IDR by restarting the encoder
- Browser client: WebCodecs `VideoDecoder` → canvas, statistics overlay (fps, bitrate, latency, round trip), full screen, automatic reconnect
- Headless smoke test `smoketest` for the acceptance criteria
- Scripts: `build.ps1`, `firewall.ps1`, `to-console.cmd`

### Notes
- FFmpeg 8.0.x required: 8.1 and newer need NVENC API 13.1 (driver ≥ 610), which no longer exists for Pascal (P620)
