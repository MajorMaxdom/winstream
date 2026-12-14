# Appstream: single programs in the browser (plan)

Status: in progress on branch `appstream`: steps 1-3 are done (live tests `WINSTREAM_APPS=1` in `apps` and `screens`; `smoketest -app 0` streams a program), step 4 is next. Target version 2.0.0.

## Goal

After signing in, a start page shows tiles: **Desktop** (winstream as today) and the **programs** from
`config.yaml`, plus the windows that are open right now. A tile opens a browser view that shows only that program,
at the size of the browser window. Several programs can be open in several tabs at the same time.

## Feasibility (2026-12-14, `go run ./server/cmd/apptest`)

| Check | Result |
|---|---|
| Virtual monitor for a program (SudoVDA) | appears after 155-230 ms |
| Move the window there and maximize it | works (Notepad, Control Panel) |
| Capture only that monitor (ddagrab) | works; the first frame is black, as everywhere |
| Dialogs of the program (Open dialog) | open on the same monitor, on top of the program |
| Program whose window belongs to another process (Control Panel lives in Explorer) | found by comparing the window list before and after the start |
| Bring the window to the front from winstream | works after a short Alt key press (Windows only lets the process with the last input take the foreground) |
| Single-window capture in FFmpeg (`gfxcapture`) | not in FFmpeg 8.0.1; 8.1 does not run with the P620 driver |
| Taskbar | Windows shows a taskbar on the app monitor too; ddagrab can capture a region (`video_size`, `offset_x/y`), so the picture is cut to the work area |
| Region capture | checked: 1600x900 monitor, region = work area gives 1600x852 with only the program |

Decision: **one virtual monitor per program**, not window capture. Menus, tooltips and dialogs are separate windows;
on its own monitor they are in the picture without extra work, and input stays a plain SendInput on that monitor.

## What it is not

- All programs run in the one Windows session. The desktop view shows them too, on their own monitors (to the
  right of the others).
- One keyboard focus: two people cannot type in two programs at the same moment.
- Separate sessions per program (like RemoteApp) would need Remote Desktop Services with licences: not planned.
- Sound stays the sound of the whole computer.

## Configuration

```yaml
apps:
  - name: Notepad
    path: notepad.exe
  - name: Control Panel
    path: control.exe
  - name: Firefox
    path: C:\Program Files\Mozilla Firefox\firefox.exe
    args: ["-new-window"]
    dir: C:\Users\Administrator     # optional working folder
app_max: 3                          # programs streamed at the same time (encoder load)
```

Running windows can be opened without configuration.

## Server

New package `server/internal/apps`:

- `Windows()`: visible top-level windows with title, process and program path; icons as PNG (for the start page)
- `Launch(app)`: starts the program and finds its new window (own process first, then the window list compared with
  before the start, up to 10 s)
- `Place(hwnd, monitor)`: restore, move onto the monitor, maximize; returns the work area
- `Front(hwnd)`: bring to the front (Alt trick)
- `Strays(pid, monitor)`: windows of the program that opened elsewhere are moved onto its monitor (polled every
  500 ms while the program is streamed)
- `Release(hwnd, primary)`: when the stream ends, move the window back to the primary monitor, normal size

`screens.Manager` gets app slots next to the screen slots:

- `AttachApp(id, w, h, dpr, zoom)`: virtual monitor of the browser size plus the height of the taskbar, the program
  placed there, capture region = work area
- the same `stream.Hub`, encoder and pointer handling as for screens; input is mapped to the work area
- the browser closes: after the usual grace period the window goes back to the primary monitor and the virtual
  monitor is removed; the program keeps running
- the window is closed in Windows: the browser gets `{"type":"appclosed"}` and goes back to the start page
- the browser window changes size: new monitor size, the window is maximized again

Integration (decided while reading the code): a program is an extra **slot** of `screens.Manager`, with an index after
the screens (`screens.max` and up). Everything that takes a screen index today (Attach, Resize, Detach, Rect, Hold,
input, pointer) then works for programs without changes in the WebSocket handler; only the index comes from
`OpenApp(id)` instead of the `screen` parameter. The slot keeps the window, its process and the work area. SudoVDA
is opened on demand, also in physical mode, and `endIfIdleLocked` counts program slots too.

`capture.Config` gets a region (`ddagrab=...:video_size=WxH:offset_x=X:offset_y=Y`).

HTTP: `GET /api/apps` (configured programs and open windows, with icons); the WebSocket `size` message gets
`"app": "<id>"` or `"window": <hwnd>`.

## Browser

- `/` becomes the start page (tiles, dark, same style as the rest); the desktop moves to `/desktop`. Old bookmarks and
  the installed web app keep working through a redirect
- the stream page is reused: `?app=<id>` shows one program; the edge menu offers "Back to the start page"
- the start page refreshes the list of windows every few seconds

## Steps

1. `apps` package with live test (`WINSTREAM_APPS=1`): launch, find, place, strays, release
2. Capture region in `capture`, app slots in `screens.Manager`
3. WebSocket and `/api/apps`
4. Start page and `?app=` in the stream page; uitest for both
5. README, CHANGELOG, 2.0.0

Findings while building:

- `winmgmt.Gather` moves every window to screen 1 when a virtual primary screen appears. App windows must be left
  out, or they would be pulled off their monitors
- A dialog has the focus a few hundred ms before Windows reports it as visible; code that looks for new windows has
  to wait for that

Open questions for later: guest links for a single program; thumbnails of the open windows.
