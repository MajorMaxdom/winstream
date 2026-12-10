# Protocol (WebSocket `/ws`)

One WebSocket, without compression. Binary messages carry video, sound and microphone, text messages are JSON.

## Connecting

The URL selects the screen: `/ws?screen=N` (0 = primary screen). The server sends `hello`. The client sends `size`, and only then the server attaches the screen and starts to stream.

## Server → client

### Video (binary, type 1)

| Offset | Size | Content |
|---|---|---|
| 0 | 1 | type, `1` = video, `2` = sound |
| 1 | 1 | flags, bit 0 = keyframe (IDR) |
| 2 | 8 | server time on arrival from the encoder, µs since the Unix epoch (BE) |
| 10 | 4 | sequence number (BE) |
| 14 | … | video: access unit in AVCC format (4-byte length prefixes); sound: one Opus packet |

### Text messages

| Message | Meaning |
|---|---|
| `{"type":"hello","version":"0.22.0","users":0,…}` | first message. `users` = clients already using this screen; also says whether this is a guest and whether a microphone is available. If the version differs from the one seen before, the page reloads itself |
| `{"type":"config","codec":"avc1.640032","description":"<base64 avcC>","gen":3}` | on connecting and on every encoder start. `description` is the AVCDecoderConfigurationRecord, so the decoder runs in AVC format, not Annex B. If something changes, the client configures the decoder again and waits for a keyframe |
| `{"type":"screen","index":0,"count":2,"mode":"virtual","name":"\\\\.\\DISPLAY6","w":1704,"h":924,…}` | after attaching and after every change of size. `count` = available screens in this mode, `w`/`h` = actual resolution, `scale` = Windows scaling in percent, `power` = monitors can be switched |
| `{"type":"error","text":"…"}` | for example when the chosen screen does not exist |
| `{"type":"pong","t":<client µs>,"server":<server µs>}` | answer to `ping`. The client derives round trip and clock offset from it |
| `{"type":"net","percent":50}` | quality on a slow network, see below |
| `{"type":"cursor","png":"<base64>","w":48,"h":48,"x":0,"y":0}` | new shape of the mouse pointer; `x`/`y` = tip, `png:null` = invisible |
| `{"type":"cpos","x":0.5,"y":0.5}` | position of the pointer, after `cursorpos` |
| `{"type":"clip",…}` | clipboard, see below |
| `{"type":"rec","on":true,"screen":0}` | a recording is running |

### Close codes

- `4001`: the mode changed (physical ↔ virtual monitors). The client reconnects and returns to the screen in its address.
- `4002`: ended on purpose (disconnected by another user, signed out, desktop locked, link revoked or expired). The client does not reconnect by itself.

## Client → server (text)

### Screen

- `{"type":"size","w":1710,"h":924,"dpr":2,"zoom":100,…}`: picture area in CSS pixels, `devicePixelRatio` and the chosen scaling in percent, plus the settings below. Sent again once the window size has been stable for 1 s. In virtual mode the server then replaces the monitor with one of the new size (even edge lengths, 640×480 to 3840×2160, aspect ratio kept; about 0.2 s plus an encoder restart). If several clients use the same screen, the last reported size counts. In physical mode the monitor decides, `size` changes nothing.
- With `screens.hidpi` the virtual monitor renders in display pixels (CSS × dpr, limited by `screens.max_pixels`), and Windows gets the matching scaling (steps of 100–500 %). Windows limits the scaling so that the shorter side keeps at least about 600 logical pixels.
- `{"type":"settings","full":true,"mbit":20,"fps":0,"cursor":true,"code":"…"}`: `full` = the browser can and wants 4:4:4, `mbit` and `fps` = upper limits (0 = server default), `cursor` = draws the mouse pointer itself. All browsers on a screen share one encoder, so the most economical wish wins. If the result changes, the encoder restarts (~350 ms still picture). The pointer is left out of the video once all clients draw it themselves.
- `{"type":"visible","down":false}`: page not visible, send no more pictures (sound continues); `true` resumes with a keyframe.
- `{"type":"idr","code":"<reason>"}`: request a keyframe.
- `{"type":"gather"}`: move all windows to this client's screen.
- `{"type":"monitors","down":true}`: switch all physical monitors on, `false` off.
- `{"type":"ping","t":<µs>}`
- `{"type":"measure","down":true}`: show the timestamp in the picture. `{"type":"report","text":"…"}` sends the result, it appears as `msg=measurement` in the log.

URL parameters of the page: `measure=1` starts the measurement, `size=1920x1080` forces a size.

### Input

| Message | Meaning |
|---|---|
| `{"type":"mabs","x":0.5,"y":0.5}` | mouse absolute, 0..1 in the streamed picture. The server converts it to desktop pixels of the monitor (DXGI coordinates) |
| `{"type":"mrel","dx":3,"dy":-1}` | mouse relative (pointer lock), in picture pixels. The server sets the position absolutely (current position + delta, without Windows acceleration) and keeps it on the monitor |
| `{"type":"mbtn","b":0,"down":true}` | mouse button: 0 left, 1 middle, 2 right, 3 back, 4 forward |
| `{"type":"wheel","dx":0,"dy":120}` | wheel in WHEEL_DELTA units (120 = one notch, positive = up/right), fractions are collected |
| `{"type":"key","code":"KeyA","down":true}` | key as `KeyboardEvent.code`. The server sends the scancode, the keyboard layout of Windows applies |
| `{"type":"text","text":"äb€"}` | types Unicode text regardless of the layout (KEYEVENTF_UNICODE), for on-screen keyboards without key codes. `\n` becomes Enter, `\t` Tab. At most 4096 bytes |
| `{"type":"cursorpos","down":true}` | report the pointer position continuously (pointer lock, touch) |
| `{"type":"reset"}` | release all pressed keys and buttons (loss of focus) |

The server also releases everything on disconnect. The browser cannot intercept Ctrl+Alt+Del and SendInput cannot trigger it, so the button sends Ctrl+Shift+Esc (Task Manager). In full screen, Chromium also captures Win, Esc and Ctrl+W with Keyboard Lock. Alt+Tab stays with the local system.

## Backpressure

- At most 4 frames per client are pending (~65 ms). When the buffer is full, everything is dropped, only keyframes go out after a loss, and the server requests one IDR. Latency therefore has an upper limit.
- Why not just 1 frame: every loss forces an IDR, which costs ~350 ms of still picture. With 1 frame, even short TCP hiccups froze the picture (measured in 0.2.0).
- An arriving keyframe discards the backlog before it.
- The browser only requests an IDR after a decoder error or with more than 30 frames in the decoder queue.
- FFmpeg/NVENC has no IDR command at run time. An IDR is made by restarting the encoder (about 350 ms until the first keyframe), at most every 750 ms.
- Without viewers the encoder stops after 10 s.

### Quality on a slow network

| Step | Bitrate | Colour | Resolution | Frame rate |
|---|---|---|---|---|
| 0 | 100 % | 4:4:4 if possible | full | full |
| 1 | 50 % | 4:2:0 | full | full |
| 2 | 25 % | 4:2:0 | full | full |
| 3 | 12 % | 4:2:0 | two thirds | at most 20 |

- The trigger is a client's full send buffer. A single congestion changes nothing, a second one within 20 s lowers by one step.
- It is raised after 15 s without congestion if the picture is still, otherwise after 30 s. If that leads straight back to congestion, the waiting time doubles (up to 10 min).
- All browsers on a screen share the step. Guests do not count.

## Encoder pipeline

```
ffmpeg -init_hw_device d3d11va=d3d:<NVIDIA adapter> -filter_hw_device d3d
       -filter_complex ddagrab=output_idx=0:framerate=60[v]   (frames stay on the GPU)
       -c:v h264_nvenc -preset p1 -tune ull -bf 0 -rc vbr ... -zerolatency 1 -delay 0
       -flush_packets 1 -f flv pipe:1
```

FLV is only the framing: every packet has a length field, so a frame is complete at once. With raw Annex B one would have to wait for the next start code, which costs one frame of latency.

`-filter_hw_device` is required because `ddagrab` otherwise ends up on adapter 0, which may not be the NVIDIA GPU.

## Sound

- The client orders the sound with `{"type":"audio","down":true}`, again after every new connection. Capture and encoder only run while somebody listens.
- Opus, 48 kHz, stereo, 10 ms, 128 kbit/s. After 0.5 s of silence the server sends nothing more.
- Sound goes before picture. On congestion at most 30 packets (300 ms) stay queued, the oldest sound is dropped.
- The default playback device is captured. If it changes, the capture follows within a second.
- The browser keeps about 40 ms in stock (more after dropouts, at most 200 ms) and evens out clock differences by changing the speed by at most 0.5 %.
- If several windows of a browser are open, only one plays (web lock `winstream-audio`).

## Microphone

`{"type":"mic","down":true}` takes the microphone over from whoever had it. After that the client sends binary messages: type `1`, then 20 ms of PCM (48 kHz, mono, signed 16 bit). The server plays them into the virtual sound card VB-CABLE.

## Clipboard

UTF-8, line endings as `\n`, at most 1 million characters. Content never appears in the log.

- Server → client: `{"type":"clip","text":"…","own":false}` on every change in Windows. `text` is empty if the content is not text, is too large, or was marked as confidential by a password manager (`ExcludeClipboardContentFromMonitorProcessing`). `own` means the content came from a browser.
- Client → server: `{"type":"clip","text":"…"}` sets the Windows clipboard. Messages are processed in order, so a following Ctrl+V pastes the new text.

The client writes text to the local clipboard only in the window with focus. Firefox allows this only shortly after a click or key press, otherwise it is done at the next one. On Ctrl+V the client holds back all input until the browser delivers the local text (at most 1.5 s, for images until the transfer ends). It is only sent if it was newly copied locally, so formatting and images in Windows are kept.

Images travel as PNG over HTTP, so they do not hold up the video (at most 32 MB and 32 megapixels). Text takes precedence if the clipboard has both.

- Windows → browser: `clip` has a number instead of text (`"image":123`). The window with focus fetches `GET /clip?seq=123`, 404 if something else was copied meanwhile.
- Browser → Windows: `POST /clip` with the PNG. After the answer (204) the client sends the held back Ctrl+V. Windows gets the image as `PNG` and as `CF_DIB` (transparency blended onto white).

### Files

- Browser → Windows: `POST /files` as `multipart/form-data` (at most 8 GB). The server stores them in `%TEMP%\winstream-files\<random>`, cleans the names and puts the files into the clipboard as `CF_HDROP`. Folders older than 24 hours are removed at the next upload.
- If the upload after Ctrl+V takes longer than 2 s, the client releases the input and leaves out the Ctrl+V. A note tells when the files are ready.
- Windows → browser: `clip` has `files` (count), `name` (first name) and `seq`. `GET /files?seq=…` delivers a single file directly, several files or folders as an uncompressed ZIP. If something cannot be read, the server aborts the download.
- A browser cannot put files into the local clipboard, hence the download.

## Switching between physical and virtual monitors

With `screens.mode: auto` the server asks every 5 s over DDC/CI whether a physical monitor is on. If that changes (second query after 1 s), it closes all connections with 4001, and the clients come back in the matching mode.

The monitors are switched with VCP code 0xD6 (1 = on, 5 = off). Standby (4) is not used: the tested monitor (Lenovo T24d-10) keeps reporting "on" then. After switching on it takes about 4 s until it answers again.

## Sign-in

If a password is set (`data/auth.json`), all paths except `/login`, `/login.js`, `/style.css`, `/healthz`, `/view`, the app manifest and the icons need the cookie `winstream`. `/` redirects to `/login`, everything else (also `/ws`) answers 401. `POST /login` expects the form field `password`. The cookie is always `Secure`, so HTTPS is mandatory (direct or through a proxy). Behind a proxy, `trusted_proxies` and the unchanged `Host` header matter too, see [caddy.md](caddy.md).

Guests open `/view?t=<token>`, which sets the cookie `winstream_view` and redirects to the page. This cookie only opens the page and a WebSocket for the screen of the link; the server ignores all input from it.

## Manage API

Needs the normal sign-in. Requests from foreign origins are rejected.

| Request | Body | Meaning |
|---|---|---|
| `GET /api/status` | | connections, links, recording, files |
| `POST /api/clients/{id}/disconnect` | | disconnect a browser |
| `POST /api/shares` | `{"screen":0,"minutes":60}` | create a view-only link |
| `DELETE /api/shares/{id}` | | revoke a link |
| `POST /api/recording` | `{"on":true,"screen":0,"sound":true}` | start or stop a recording; without `sound` the file has no audio track |
| `GET`, `DELETE /api/recordings/{name}` | | download or delete a recording |
| `POST /api/console` | | bring the session back from RDP to the console |
| `POST /api/leave` | | disconnect everybody and the session from the console (the monitors show the sign-in); the next `/ws` of a regular user brings it back |
| `POST /api/signout` | `{"all":false}` | remove the cookie and end its connections; with `all` a new secret makes all sign-ins and links invalid |
| `POST /api/restart` | `{"target":"winstream"}` or `"windows"` | restart |
