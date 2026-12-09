# Changelog

Format nach [Keep a Changelog](https://keepachangelog.com/de/1.1.0/), Versionierung nach [SemVer](https://semver.org/lang/de/).

## [0.2.0] – 2026-12-09

Etappe 2: Eingabe.

### Neu
- Maus (absolut, pixelgenau auf den gestreamten Monitor), alle fünf Maustasten, Mausrad inkl. horizontal und hochauflösend
- Pointer Lock (relative Bewegung) per Button, Esc beendet ihn
- Tastatur per Scancode: Das de-DE-Layout von Windows gilt, Umlaute, AltGr, `<>|` und Tottasten funktionieren
- Strg+Alt+Entf-Ersatz-Button (Task-Manager), Keyboard Lock im Vollbild
- Hängende Tasten werden verhindert: Loslassen bei Fokusverlust und beim Trennen
- Monitore werden über DXGI ermittelt und beim Start geloggt, DPI-bewusst
- Smoke-Test `-input` prüft den Eingabeweg Ende zu Ende

### Geändert
- Der lokale Mauszeiger ist über dem Bild ausgeblendet, der Zeiger aus dem Videobild gilt
- Die Statistik lässt sich nur noch über den Button umschalten (F2 geht jetzt an Windows)

## [0.1.1] – 2026-12-09

### Behoben
- Das Bild passt sich jetzt seitenrichtig an die Fenstergröße an und wird nicht mehr abgeschnitten

## [0.1.0] – 2026-12-09

Etappe 1: Bild im Browser.

### Neu
- Go-Server mit eingebettetem Frontend, HTTPS (selbstsigniert, Datei oder aus für Caddy) und WebSocket `/ws`
- Aufnahme und Kodierung per FFmpeg (`ddagrab` + `h264_nvenc`, Frames bleiben auf der GPU); die NVIDIA-GPU wird automatisch erkannt
- Backpressure: höchstens ein ausstehender Frame pro Client, nach Verlust nur Keyframes, IDR per Encoder-Neustart
- Browser-Client: WebCodecs `VideoDecoder` → Canvas, Statistik-Overlay (fps, Bitrate, Latenz, RTT), Vollbild, automatischer Reconnect
- Headless-Smoke-Test `smoketest` für die Abnahmekriterien
- Skripte: `build.ps1`, `firewall.ps1`, `to-console.cmd`

### Hinweise
- FFmpeg 8.0.x nötig: 8.1 und neuer verlangen NVENC-API 13.1 (Treiber ≥ 610), den es für Pascal (P620) nicht mehr gibt
