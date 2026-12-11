# Measurements

**Criterion (stage 3):** 1080p60 with less than 60 ms glass to glass in the LAN, CPU load of the VM below 30 %.
**Met since 0.7.0** (Chrome, 1920×1080, about 59 fps): p50 31 ms, p95 37 to 38 ms up to the canvas, plus at most about 17 ms for the client's monitor (estimated, not measured). The content was mostly a still desktop.

## Method

Button "Measure latency" or `?measure=1`. The server shows a bar code with its time in the top left corner (binary number, milliseconds). The browser reads it from every decoded picture and compares it with the server time synchronized by ping. Every 5 s a summary goes to the log as `msg=measurement` (before 0.22.0: `msg=Messung`).

Included are Windows composition, capture, NVENC, network, decoder and drawing on the canvas. **Not included** is the output on the client's monitor. It adds about one refresh (up to about 17 ms at 60 Hz) and cannot be measured in the browser.

## 2026-12-10, Ubuntu/Firefox 158, 2560×1288, 30 fps

Version 0.6.0, virtual monitor, button "Measure latency", over 3 minutes, 5363 pictures in 36 blocks of 5 s.

| Value | Result |
|---|---|
| Median of the blocks (p50) | 66 ms |
| p95 of the blocks (median) | 87 ms |
| Minimum / maximum | 21 / 576 ms |
| Network (round trip, median) | 2 ms |
| CPU of the VM | 0 to 11 % (10 samples right afterwards, stream running) |
| GPU / encoder | 13 % / 18 % |

The maximum comes from the start of the measurement: the decoder did not keep up there, and the server lowered the frame rate to 30 fps. With 2 ms the network hardly matters.

## 2026-12-10, cause and solution

1080p on the same Ubuntu client, typical 5 s blocks after the start:

| Version, setting | Browser | fps | p50 | p95 | Decoder p50 |
|---|---|---|---|---|---|
| 0.6.1, monitor 60 Hz, stream 120 | Firefox 158 | ~91 | 83 to 108 ms | 113 to 154 ms | 25 to 35 ms |
| 0.6.1, monitor 60 Hz, stream 120 | Chrome 158 | ~91 | 80 to 104 ms | 111 to 155 ms | 17 to 38 ms |
| 0.6.1, monitor 120 Hz, stream 120 | Chrome 158 | 78 to 100 | 30 to 156 ms, then overload | 47 to 325 ms | 10 to 131 ms |
| **0.7.0, monitor 120 Hz, stream 60** | Chrome 158 | ~59 | **29 to 31 ms** | **35 to 38 ms** | 9 ms |

Server only, without a browser (`latbench`, next to the user's stream):

| Monitor | Capture | New pictures/s | p50 | p95 |
|---|---|---|---|---|
| 60 Hz | 120, repeat | 35 | 67 ms | 98 ms |
| 60 Hz | 60, repeat | 35 | 40 ms | 68 ms |
| 60 Hz | 1000, changes only | 37 | 35 ms | 38 ms |
| 120 Hz | 120, repeat | 79 | 19 ms | 23 ms |
| 120 Hz | **60, repeat** | 59 | 16 ms | 20 ms |
| 120 Hz | 1000, changes only | 120 | 12 ms | 14 ms |

- **Main cause:** at 60 Hz, Windows composed only 35 to 45 pictures/s on the virtual monitor (`DwmFlush` about every 16 or 31 ms), at 120 Hz a stable 120. The reason was found later, see below.
- **Second cause:** the client's decoder cannot do more than about 90 pictures/s (Chrome reports no hardware decoder there), then a backlog builds up. Hence 60 fps in the stream.
- "1000, changes only" would be about 4 ms faster, but without a steady stream of packets (see CHANGELOG 0.2.2 and 0.2.3) and with badly distributed bitrate. Not adopted.
- CPU of the VM: 5.5 % on average (13 % at most) at 120 Hz.

**Open:** Firefox with 0.7.0, two 2K screens at the same time, moving video, and the Lenovo monitors in the browser (server values below).

## 2026-12-10, physical Lenovo (1920×1200, 60 Hz), server only

| Stream | p50 | p95 |
|---|---|---|
| 120 fps | 36 ms | 96 ms |
| 90 fps | 23 ms | 62 ms |
| 75 fps | 23 ms | 38 ms |
| **60 fps** | **14 ms** | **27 ms** |

That is why `screens.framerate: 60` applies here too since 0.8.0. At 60 fps, 56 instead of 59 new pictures/s arrived: the clocks of capture and monitor drift slightly against each other.

**Correction (2026-12-10, later):** the values above were taken while a virtual 120 Hz monitor was the primary screen. In real use of the Lenovos (physical monitors only, 60 Hz) it is slower:

| Measurement | Result |
|---|---|
| `DwmFlush` without any capture | 50 to 53/s, gaps of about 16 or 32 ms |
| `DwmFlush` with one capture (60 fps) | 44 to 47/s |
| Lenovo 1, capture 60 fps | 40 new pictures/s, p50 37 ms, p95 70 ms |
| Lenovo 1, capture 1000, changes only | 46 new pictures/s, p50 23 ms, p95 39 ms |

So Windows skips pictures even without winstream.

When the picture is still, the repeated pictures arrive in bursts (gaps up to 170 ms). That is harmless; with a moving picture the gap is p50 19 ms, p99 41 ms.

**Cause found (2026-12-10):** the Proxmox display (Microsoft Basic Display Adapter) slows Windows down as soon as it is part of the desktop. Server only, capture 60 fps, `DwmFlush` with the user's stream running:

| | with Proxmox display | removed from the desktop |
|---|---|---|
| `DwmFlush` | 44/s, p95 32 ms | 60/s, p95 18 ms |
| New pictures/s (Lenovo 1 / 2) | 35 to 40 / 38 to 39 | 59 / 58 |
| p50 / p95 | 37 to 48 / 67 to 72 ms | 27 / 35 to 36 ms |

- Disconnecting the display from the desktop in the Windows display settings helps.
- Disabling the device in the Device Manager does not help: Windows then creates a replacement display that slows things down in the same way.
- Windows stores the arrangement per combination of monitors. The permanent solution is `vga: none` in Proxmox.

**After removing the Proxmox display (`vga: none`, 2026-12-10, 11:00):** Windows only sees the P620 and SudoVDA. Server only, capture 60 fps:

| Monitor | New pictures/s | p50 | p95 |
|---|---|---|---|
| Lenovo 1 / 2 (60 Hz) | 60 / 57 | 27 / 26 ms | 34 / 35 ms |
| virtual, 60 Hz | 57 | 27 ms | 35 ms |
| virtual, 120 Hz | 58 | 16 ms | 20 ms |

So the Proxmox display was also the reason for the ~35 pictures/s at 60 Hz. `screens.refresh: 120` stays anyway, because of the 11 ms. The virtual test monitor stood next to the Lenovos, so it was not the primary screen. The load was not compared.

## Sharpness: full colour resolution (0.13.0, 2026-12-10)

Test picture 1920×1200 with coloured text, encoded with the settings of the stream (p1, ull, VBR). Compared with the original in RGB, 60th picture, higher is better:

| | still | scrolling |
|---|---|---|
| 4:2:0, 20 Mbit/s (before) | 24.8 dB | 24.8 dB |
| 4:2:0, 40 Mbit/s | 24.8 dB | 24.9 dB |
| 4:2:0, 20 Mbit/s, preset p4 | 24.8 dB | 24.8 dB |
| 4:4:4, 20 Mbit/s | 37.3 dB | 35.5 dB |
| 4:4:4, 40 Mbit/s | 44.4 dB | 42.3 dB |

- The limit was the halved colour resolution, not bitrate or preset. The test picture is very colourful; with grey text the gain is smaller.
- Server only (latbench, 60 fps): p50 26 to 27 ms for both, 11.7 instead of 6.9 Mbit/s.
- Edge on the VM decodes 4:4:4 in software only: 5 to 6 instead of 2 to 3 ms per picture. Not yet measured on the Ubuntu client.
- A second cause of soft text: 1920×1200 in a larger window is scaled. Remedy: picture size "1:1" or virtual monitors (always 1:1).

## Slow network (0.14.0, 2026-12-10)

`nettest -plan "0:5,15:20,4:20,0:80"`, video-like content over the whole screen, 1920×1200:

| Line | Step | fps | Data | Age of the pictures (p50) |
|---|---|---|---|---|
| free | 100 % | ~60 | 18 to 20 Mbit/s | 0 ms |
| 15 Mbit/s | 50 % (after 2 s) | 48 to 64 | 8 to 10 Mbit/s | 4 to 59 ms |
| 4 Mbit/s | 12 % (after about 1 s) | 19 to 22 | 2.5 Mbit/s | 6 to 24 ms, mostly 10 to 15 ms once settled |

- With 4:4:4, NVENC does not always keep the bitrate: 46 instead of 20 Mbit/s for a video-like test picture, 21 Mbit/s with 4:2:0. That is why full colour is dropped first on congestion.
- Pure noise cannot be pushed below ~23 Mbit/s (60 fps) even on the lowest step. Then the adjustment does not help either and the picture freezes.
- Not tested: the lowest step in the browser (the picture is stretched back to full size there).

## Sound (0.15.0, 2026-12-10)

- FFmpeg holds back sound from the `s16le` reader for 141 ms (40 ms blocks and buffers). As a WAV stream with `-max_size` for 10 ms: 20 ms. That is why the sound goes to FFmpeg as an endless WAV stream.
- Edge on the VM, test tone: 0 dropouts in 12 s each, buffer 42 to 49 ms with a target of 40 ms. Video with speech in the user's browser: lips and sound fit, no crackling (2026-12-11).
- Age of the audible sound 77 to 87 ms, picture 3 to 4 ms (both from arrival from the encoder on the server): the sound is about 80 ms behind the picture. Late sound is usually only noticed from about 100 ms.
- Both Lenovos switched off through winstream (no longer answering DDC/CI): Windows keeps their audio outputs active, a quiet test tone arrives in the capture (3.98 s of 4 s). A virtual audio device is not needed for this. The same is true after a restart of the VM. Monitors without power: see the test plan below.

### Test plan: sound and monitors after a restart

Monitors and Proxmox host share one power socket: in a power cut the monitors only lose power together with the host.

1. **Restart of the VM with the monitors switched off** (done on 2026-12-10). Checked: winstream starts by itself, mode `virtual`, both audio outputs `State=1`, test tone arrives (`WINSTREAM_AUDIO=1 go test -run TestLiveCapture ./server/internal/audio`).
   Result: passed. winstream listens 10 s after the start of Windows, the first picture is encoded after 18 s. Monitors recognized as off, mode `virtual`, the browser reconnected by itself and switched the sound on. Both audio outputs `State=1`, test tone 3.98 s of 4 s, no system errors.
2. **Monitors without power** (done on 2026-12-11, host stayed on, power plugs pulled for about 4 minutes, power buttons pressed as well).
   Result: passed. Windows does not notice it: both monitors stay connected, both audio outputs `State=1`, test tone 3.97 s of 4 s. winstream stays on the virtual monitor without an interruption. Probably the 5 V from the video cable keep the EDID chip and the hot-plug signal alive (not measured). With power back, winstream noticed it by itself and switched to the physical monitors, first picture 1.1 s later, sound on again without a restart, test tone 3.98 s of 4 s. Not tested: video cable unplugged.
3. **Restart of Windows with the button in the manage panel** (done on 2026-12-11, monitors on).
   Result: passed. Windows starts again 18 s after the button, winstream listens 11 s later, first picture 31 s after the button. The browser reconnected by itself, sound included.
4. **Host and monitors without power at the same time** (open whether and when). Check: in which state do the monitors come back, does winstream recognize it correctly, is there sound?

## Recording (0.20.0 to 0.22.0, 2026-12-10)

- Sound and picture in the file: 2 to 43 ms apart (flash and beep at the same moment).
- Stopping takes 0.2 to 0.9 s until the file is complete.
- Without sound (0.22.0) the file has one stream only, a test recording was 8.27 s long.

## Failures (0.16.0, 2026-12-10)

Second instance on `127.0.0.1:9443`, failures caused on purpose:

| Failure | Result |
|---|---|
| Server crashed (process ended) | answers again after 1.1 s |
| Server hangs (process suspended) | answers again after 37 s (three checks) |
| FFmpeg hangs (process suspended) | new picture after 10.5 s |
| Supervisor ended | server and FFmpeg end too, nothing is left behind |
| Connection goes silent without closing (`uitest -freeze`) | browser notices after 11.9 s, picture 1.4 s later |

Not tested: `install.ps1` on an empty computer (installing FFmpeg and Go), going back to the old version, `-Uninstall`, state `session` with a real RDP connection.
