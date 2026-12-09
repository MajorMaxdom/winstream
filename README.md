# winstream

Selbst gehostetes, latenzarmes Remote-Desktop für Windows Server 2025: Der Desktop wird per NVENC kodiert und über einen WebSocket in den Browser gestreamt (WebCodecs). Eine Client-Installation ist nicht nötig.

## Stand: 0.1.0, Etappe 1 (Bild im Browser)

- Smoke-Test lokal: Aufbau 362 ms, 55,9 fps im Mittel (min. 49/s, der Monitor läuft mit 59 Hz), 18,6 Mbit/s, keine verworfenen Frames
- Offen: Abnahme im Browser von einem zweiten Rechner aus
- Noch keine Eingabe (Etappe 2)

## Voraussetzungen

- NVIDIA-GPU mit NVENC, Treiber installiert
- **FFmpeg 8.0.x** (`winget install Gyan.FFmpeg -v 8.0.1`, danach `winget pin add Gyan.FFmpeg`). 8.1 und neuer funktionieren mit Pascal-Treibern (R580) nicht mehr.
- Go 1.27 zum Bauen (`winget install GoLang.Go`)
- Die Sitzung muss an der **Konsole** hängen, nicht an RDP (siehe unten)

## Bauen und starten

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
```

## RDP und Konsole

`ddagrab` kann nur die Konsolensitzung aufnehmen (Monitor an der GPU). Wer per RDP verbunden ist, schiebt die Sitzung damit auf den RDP-Adapter. Trennt man RDP danach normal, wird die Sitzung gesperrt, und gesperrte Sitzungen lassen sich nicht aufnehmen. Deshalb RDP mit `scripts\to-console.cmd` (als Admin) beenden. Die Sitzung wandert dann entsperrt zurück auf die Konsole.

## Aufbau

- `server/`: Go-Server (`cmd/winstream`, `cmd/smoketest`, `internal/…`)
- `web/`: Frontend (Vanilla JS, eingebettet)
- `docs/`: [Protokoll](docs/protokoll.md)
- `scripts/`: Build, Firewall, Konsole
