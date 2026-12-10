# winstream

Selbst gehostetes, latenzarmes Remote-Desktop für Windows Server 2025: Der Desktop wird per NVENC kodiert und über einen WebSocket in den Browser gestreamt (WebCodecs). Eine Client-Installation ist nicht nötig.

## Stand: 0.18.0, Etappe 7 gebaut, letzte Prüfungen in [TODO.md](TODO.md)

- Etappen 1 und 2 laufen: Bild, Eingabe, virtuelle Monitore in Fenstergröße, zweiter Bildschirm, Touch
- Etappe 3 erfüllt: 1080p60 mit 31 ms (p50) und 38 ms (p95) bis zum Canvas, CPU unter 15 %, siehe [docs/messung.md](docs/messung.md)
- Etappe 4 abgeschlossen: Passwort, Origin-Prüfung, Zugriff nur aus dem LAN (Firewall). Betrieb hinter Caddy ist möglich, wird aber nicht genutzt ([docs/caddy.md](docs/caddy.md))
- Etappe 5: Zwischenablage (Text, Bilder, Dateien), mehrere Monitore, volle Farbauflösung, Einstellungsfenster, dynamische Bitrate und Auflösung
- Etappe 6: Ton läuft, auch bei ausgeschalteten Monitoren und nach einem VM-Neustart. Offen: Lippensynchronität prüfen; Ton bei stromlosen Monitoren (siehe Testplan in [docs/messung.md](docs/messung.md))
- Etappe 7: Autostart mit Aufpasser, Healthcheck, Wiederverbinden, Installationsskript
- **Passwort setzen:** `.\scripts\set-password.ps1` (ohne Passwort ist der Desktop für alle im LAN offen)

## Voraussetzungen

- NVIDIA-GPU mit NVENC, Treiber installiert
- **FFmpeg 8.0.x** (`winget install Gyan.FFmpeg -v 8.0.1`, danach `winget pin add Gyan.FFmpeg`). 8.1 und neuer funktionieren mit Pascal-Treibern (R580) nicht mehr.
- **SudoVDA** für virtuelle Monitore, nötig, wenn die Monitore aus sind (`install.ps1` bietet es an, einzeln: `scripts\install-sudovda.ps1`)
- Automatische Windows-Anmeldung, damit winstream nach einem Neustart von selbst läuft (`install.ps1` bietet es an, einzeln: `scripts\set-autologon.ps1`)
- Go 1.27 zum Bauen (`winget install GoLang.Go`)
- Die Sitzung muss an der **Konsole** hängen, nicht an RDP (siehe unten)

## Installieren und aktualisieren

In einer PowerShell als Administrator:

```powershell
.\scripts\install.ps1 -Check       # nur prüfen, nichts ändern
.\scripts\install.ps1              # einrichten oder neue Version einspielen
.\scripts\install.ps1 -Uninstall   # Autostart und Firewall-Regel entfernen
```

Beim Aktualisieren läuft die alte Version weiter, bis die neue gebaut und getestet ist. Startet die neue nicht, kommt die alte zurück.

## Betrieb

- Aufgabe `winstream` in der Aufgabenplanung: `Stop-ScheduledTask winstream`, `Start-ScheduledTask winstream`
- Log: `data\winstream.log`
- `https://<IP>:8443/healthz` (ohne Anmeldung) antwortet mit 200 und `{"status":"ok"}`, sonst mit 503 und dem Grund: `session` (RDP verbunden, gesperrt oder UAC-Dialog), `gpu`, `stream` (keine Bilder)
- Wer angemeldet ist, sieht dort auch Version, Laufzeit, Bildschirme, Bildrate, Bitrate und verbundene Browser
- Der Aufpasser prüft alle 10 s und startet nach drei Fehlschlägen neu. Bei `session` und `gpu` nicht, dort hilft kein Neustart

### Eigenes Zertifikat

In `config.yaml` eintragen, dann `Stop-ScheduledTask winstream; Start-ScheduledTask winstream`:

```yaml
tls:
  mode: "file"
  cert: "data/server.crt"   # PEM, mit Zwischenzertifikaten
  key: "data/server.key"    # PEM, ohne Passwort
```

Das Zertifikat wird beim Start gelesen. Nach einer Erneuerung winstream neu starten.

## Von Hand bauen und starten

```powershell
.\scripts\build.ps1
Copy-Item config.example.yaml config.yaml   # anpassen
.\scripts\firewall.ps1                      # als Admin: TCP 8443 nur aus dem LAN
.\bin\winstream.exe -config config.yaml
```

Dann im Browser `https://<IP>:8443` öffnen. Beim selbstsignierten Zertifikat einmal die Warnung bestätigen, oder `data\cert.pem` als vertrauenswürdig importieren.

Hilfreiche Schalter: `-print-ffmpeg` gibt die FFmpeg-Kommandozeile aus, `-web web` liefert das Frontend ohne Neubau von der Platte aus.

## Test

```powershell
go test ./...
.\bin\smoketest.exe -url wss://localhost:8443/ws -d 30s   # prüft Aufbau < 2 s und >= 30 fps
.\bin\smoketest.exe -input                                # prüft Maus/Tastatur (bewegt den Zeiger kurz)
```

## RDP und Konsole

`ddagrab` kann nur die Konsolensitzung aufnehmen (Monitor an der GPU). Wer per RDP verbunden ist, schiebt die Sitzung damit auf den RDP-Adapter. Trennt man RDP danach normal, wird die Sitzung gesperrt, und gesperrte Sitzungen lassen sich nicht aufnehmen. Deshalb RDP mit `scripts\to-console.cmd` (als Admin) beenden. Die Sitzung wandert dann entsperrt zurück auf die Konsole.

## Aufbau

- `server/`: Go-Server (`cmd/winstream`, `cmd/smoketest`, `internal/…`)
- `web/`: Frontend (Vanilla JS, eingebettet)
- `docs/`: [Protokoll](docs/protokoll.md), [Betrieb hinter Caddy](docs/caddy.md)
- `scripts/`: Installation, Build, Autostart, Firewall, Passwort, Konsole
