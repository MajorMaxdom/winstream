# Changelog

Format nach [Keep a Changelog](https://keepachangelog.com/de/1.1.0/), Versionierung nach [SemVer](https://semver.org/lang/de/).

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
