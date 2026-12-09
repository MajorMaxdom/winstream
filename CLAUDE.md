# CLAUDE.md: Browser-basiertes Windows-Remote-Desktop (Arbeitstitel: "winstream")

## Ziel

Ein selbst gehostetes, latenzarmes Remote-Desktop-System für **Windows Server 2025 (Desktop Experience)**, das den Desktop per **GPU-Encoding (NVENC)** in einen **modernen Browser** streamt, sinngemäß "Selkies für Windows".

Der Zugriff erfolgt ausschließlich per Browser-Aufruf (Chrome/Edge/Firefox), ohne Client-Installation.

## Umgebung (gegeben)

- Host: Proxmox, Windows-Server-2025-VM (Standard, GUI), 8 vCPU (Typ host), 16 GB RAM
- GPU: Nvidia Quadro P620 (Pascal, 2 GB), per PCIe-Passthrough, NVENC H.264 und HEVC, **kein AV1**
- Monitore hängen physisch an der P620, es muss also kein virtueller Display-Treiber verwendet werden
- Windows-Autologon ist eingerichtet, es läuft immer eine interaktive Desktop-Sitzung
- Reverse Proxy im LAN: **Caddy**, Authentifizierung: **Authentik** (Forward Auth)
- Keine Gamepads nötig

## Nicht-Ziele

- Kein eigener Codec, kein eigenes Videoprotokoll
- Kein Multi-User-Betrieb (eine Sitzung, ein Desktop)
- Kein Gamepad-Support
- Kein Zugriff direkt aus dem Internet (nur LAN, später über Caddy und Authentik)

## Architektur (Vorgabe, Abweichungen nur mit Begründung)

```
Windows-VM                                         Browser
┌──────────────────────────────┐                  ┌─────────────────────┐
│ capture+encode (ffmpeg ddagrab│  H.264 (Annex B) │ WebSocket (binär)   │
│   + h264_nvenc, später eigen) ├────────────────► │ WebCodecs VideoDecoder
│ server (Go): Sessions, WS,    │                  │ Canvas              │
│   Input (SendInput), Audio    │ ◄──────────────── │ Maus/Tastatur/Clip  │
└──────────────────────────────┘   Eingabe (JSON)  └─────────────────────┘
        ▲ 1 TCP-Port, nur LAN
        │
     Caddy (TLS) + Authentik Forward Auth
```

- **Sprache Server:** Go (eine statische Binary, einfacher Windows-Betrieb). Wechsel zu Rust oder C# nur mit klarer technischer Begründung.
- **Transport:** WebSocket über **einen TCP-Port**. Kein WebRTC im ersten Schritt, damit Caddy und Authentik problemlos davor passen und keine UDP-Portbereiche nötig sind.
- **Capture und Encoding (MVP):** FFmpeg-Subprozess mit `ddagrab` (Desktop Duplication, ab FFmpeg 6.0) und `h264_nvenc`. Ersatz durch ein eigenes Capture-Modul (Desktop Duplication / Windows Graphics Capture + NVENC) erst, wenn Messungen es rechtfertigen.
- **Browser:** WebCodecs (`VideoDecoder`) rendert auf ein Canvas. **WebCodecs und Zwischenablage-API brauchen einen sicheren Kontext (HTTPS oder localhost).** Plain-HTTP über die LAN-IP funktioniert nicht. TLS wird also auch im LAN von Caddy (interne CA) oder vom Server selbst bereitgestellt.
- **Eingabe:** Browser-Events (Maus, Tastatur, Mausrad, Pointer Lock) per WebSocket, serverseitig `SendInput`. Auf Tastaturlayout und Scancodes achten (de-DE).
- **Audio (spätere Etappe):** WASAPI-Loopback, Opus, im Browser `AudioDecoder`.
- **Sitzung:** Capture und Input brauchen eine interaktive Sitzung. Der Dienst läuft deshalb **nicht als Windows-Dienst in Session 0**, sondern per Aufgabenplanung bei Anmeldung im Benutzerkontext. UAC- und Sperrbildschirm (Secure Desktop) sind nicht capture-bar. Das ist eine bekannte Einschränkung und kein Bug.

## Encoder-Vorgaben (Latenz vor Qualität)

- NVENC, Preset niedrige Latenz (p1 bis p4), Tune `ll` oder `ull`, **keine B-Frames**, kein Lookahead
- Rate Control CBR oder VBR mit konfigurierbarer Bitrate, Standard 15 bis 25 Mbit/s bei 1080p60
- Lange GOP, **IDR auf Anforderung** (beim Verbinden, bei Paketverlust, auf Client-Wunsch)
- **Backpressure:** Bei langsamem Client Frames verwerfen, nie puffern. Die Latenz darf nicht wachsen.
- Die P620 hat nur 2 GB VRAM: bei 2 Monitoren Auflösung und FPS notfalls dynamisch senken

## Etappen (jede mit Abnahmekriterium, erst danach weiter)

1. **Bild im Browser.** Ein Monitor, Stream per WebSocket, WebCodecs-Wiedergabe über HTTPS. *Abnahme:* Desktop sichtbar, mindestens 30 fps stabil, Verbindungsaufbau unter 2 s.
2. **Eingabe.** Maus, Tastatur, Mausrad, Pointer Lock, korrektes Layout. *Abnahme:* normales Arbeiten im Desktop, Sonderzeichen und Strg+Alt+Entf-Ersatz funktionieren.
3. **Messung und Tuning.** Ende-zu-Ende-Latenz (Zeitstempel im Bild), fps, Bitrate, CPU/GPU-Last (`nvidia-smi`). Ergebnis als `docs/messung.md`. *Abnahme:* 1080p60 bei weniger als 60 ms Glass-to-Glass im LAN, CPU-Last der VM unter 30 %.
4. **Absicherung.** Token bzw. Passwort als zweite Schicht, Origin-Prüfung am WebSocket, Betrieb hinter Caddy und Authentik, nur LAN-Bindung, Logs ohne Geheimnisse.
5. **Komfort.** Zwischenablage (Text, später Bilder), mehrere Monitore (ein Browserfenster pro Monitor), dynamische Bitrate und Auflösung.
6. **Audio.** WASAPI, Opus, Lippensynchronität.
7. **Betrieb.** Autostart per Aufgabenplanung, Reconnect, Healthcheck, Installationsskript.

Nach jeder Etappe: Tests, Commit, kurzer Stand im README. Nicht mehrere Etappen auf einmal bauen.

## Konventionen

- **Versionierung:** Semantic Versioning (MAJOR.MINOR.PATCH), Start bei `0.1.0`, `CHANGELOG.md` pflegen
- **Frontend:** nur Dark-Mode, **kein Tailwind und keine CSS-Frameworks**, CSS Custom Properties, Akzentfarbe sanftes Violett `#7c6af7`, Border-Radius maximal 4 px, Schriften Inter und JetBrains Mono, Icons von Lucide, keine Schatten und kein Glassmorphism. Vanilla JS oder TypeScript ohne schweres Framework.
- **Konfiguration:** eine Datei (z. B. `config.yaml`), Geheimnisse nie im Repo
- **Struktur:** `server/` (Go), `web/` (Frontend), `docs/`, `scripts/` (Installation, Aufgabenplanung)
- Kleine, nachvollziehbare Commits mit klaren Meldungen

## Arbeitsweise

- Vor Änderungen am System (Treiber, Firewall, Energieoptionen, Aufgabenplanung) kurz sagen, was passiert. Zerstörerische Aktionen nur nach Rückfrage.
- Firewall-Regeln minimal halten (nur der eine TCP-Port, nur LAN).
- Unsichere Annahmen **prüfen** (z. B. FFmpeg-Build mit NVENC vorhanden? `ffmpeg -hide_banner -encoders | findstr nvenc`, `nvidia-smi`) und nicht raten.
- Wenn eine Vorgabe aus diesem Dokument technisch nicht trägt, Problem und Alternativen kurz beschreiben statt stillschweigend abzuweichen.
- Messwerte statt Vermutungen: Entscheidungen zu Encoder, Capture und Transport mit Zahlen belegen.

## Offene Fragen (später klären, nicht blockierend)

- Eigenes Capture-Modul nötig oder reicht FFmpeg dauerhaft?
- WebRTC als optionaler zweiter Transport für schlechte Netze?
- Dateiübertragung (Upload/Download)?
- Betrieb hinter Caddy: WebSocket-Timeouts und Buffering prüfen