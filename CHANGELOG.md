# Changelog

Format nach [Keep a Changelog](https://keepachangelog.com/de/1.1.0/), Versionierung nach [SemVer](https://semver.org/lang/de/).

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

### Neu
- Der Browser zeigt den Mauszeiger selbst an, er folgt der Hand damit ohne Verzögerung. Form und Größe kommen von Windows. Bei gefangener Maus und Touch wird er an der gemeldeten Position gezeichnet. Einstellung „Mauszeiger“ holt ihn zurück ins Videobild

## [0.18.0] - 2026-12-10

### Behoben
- Ein Tab im Hintergrund galt als überlastet und senkte die Bildrate dauerhaft auf 30

### Neu
- Ist die Seite 10 s lang nicht sichtbar, pausiert das Bild (Ton läuft weiter). Schaut niemand sonst zu, hält auch der Encoder an. Beim Zurückkehren geht es mit voller Bildrate weiter
- `install.ps1` richtet nach Rückfrage auch den Treiber für virtuelle Monitore (`install-sudovda.ps1`) und die automatische Windows-Anmeldung (`set-autologon.ps1`) ein

## [0.17.0] - 2026-12-10

### Neu
- `/healthz` zeigt Angemeldeten alle Einzelheiten: Version, Laufzeit, Modus, Bildschirme (Größe, Bilder/s, Mbit/s, Farbe, Qualität) und verbundene Browser (Adresse, Dauer, Ton, gesendete und verworfene Bilder). Ohne Anmeldung bleibt es beim Zustand

## [0.16.0] - 2026-12-10

### Neu
- Aufpasser (`winstream.exe -watch`, so läuft jetzt der Autostart): startet den Server nach Absturz oder Hänger neu und beendet FFmpeg immer mit
- `/healthz` sagt, ob wirklich gestreamt werden kann (Sitzung an der Konsole, GPU, Bilder kommen an), und antwortet sonst mit 503
- `scripts/install.ps1`: Voraussetzungen prüfen, einrichten, aktualisieren (mit Rückkehr zur alten Version), entfernen
- Die Logdatei ist auf 10 MB begrenzt, die vorige bleibt als `winstream.log.1`

### Geändert
- Der Browser bemerkt eine stumme Verbindung (WLAN weg, Standby) nach rund 10 s und verbindet neu, sofort wenn das Netz zurück ist oder das Fenster wieder sichtbar wird
- winstream und FFmpeg laufen mit normaler Priorität statt „niedriger als normal“
- Hängt FFmpeg 10 s ohne Bild, wird es neu gestartet
- `build.ps1` bricht bei fehlgeschlagenen Tests ab

## [0.15.0] - 2026-12-10

### Neu
- Ton: winstream nimmt die Windows-Wiedergabe auf (WASAPI-Loopback) und überträgt sie als Opus. Button in der Leiste, beim ersten Mal aus, danach gemerkt
- Die Statistik zeigt Alter und Puffer des Tons; `uitest -audio` prüft die Wiedergabe

## [0.14.0] - 2026-12-10

### Neu
- Dynamische Bitrate und Auflösung: Kommt das Netz nicht mit, sinkt die Qualität in drei Stufen (50, 25, 12 %) und steigt danach von selbst wieder. Das Einstellungsfenster zeigt eine Absenkung an
- `server/cmd/nettest`: Empfang über eine künstlich gedrosselte Verbindung

### Behoben
- Farben im verkleinerten Bild (`capture.width`) waren leicht falsch

## [0.13.0] - 2026-12-10

### Neu
- Volle Farbauflösung (H.264 4:4:4): farbiger Text bleibt scharf. Kommt der Browser nicht mit, schaltet er von selbst auf 4:2:0 zurück
- Einstellungsfenster in der Leiste: Farbauflösung, Bitrate, Bildrate und Bildgröße (1:1 ohne Skalierung)
- `encoder.chroma` (auto | 420), `latbench -chroma`, Bedientest `server/cmd/uitest`

### Behoben
- `capture.width`/`height` funktionierte nicht (`scale_d3d11` braucht ein festes Ausgabeformat)

## [0.12.2] - 2026-12-10

### Geändert
- Die Statistik im Bild ist beim Start ausgeblendet (Button in der Leiste blendet sie ein)

## [0.12.1] - 2026-12-10

### Behoben
- Ins Fenster gezogene Dateien wurden beim Strg+V vom alten Inhalt der lokalen Zwischenablage überschrieben

## [0.12.0] - 2026-12-10

### Neu
- Dateien nach Windows: mit Strg+V einfügen oder ins Fenster ziehen (Fortschrittsanzeige, bis 8 GB)
- Dateien aus Windows: kopieren und über den Button in der Leiste herunterladen, mehrere Dateien und Ordner als ZIP

## [0.11.0] - 2026-12-10

### Neu
- Button zeigt in demselben Fenster den jeweils anderen physischen Monitor, auch im Vollbild

## [0.10.0] - 2026-12-10

### Neu
- Zwischenablage überträgt auch Bilder in beide Richtungen (z. B. Screenshots), als PNG bis 32 MB

## [0.9.1] - 2026-12-10

### Behoben
- Fenster holen (Button und beim Wechsel auf virtuelle Bildschirme) übersah maximierte Fenster, deren normale Lage schon auf dem Zielbildschirm lag

## [0.9.0] - 2026-12-10

### Neu
- Button in der Leiste schaltet die physischen Monitore per DDC/CI ein und ganz aus, der Modus wechselt danach sofort

## [0.8.0] - 2026-12-10

### Neu
- Gemeinsame Zwischenablage für Text: Kopieren in Windows landet im Browser-Rechner, Strg+V (Mac: Cmd+V) fügt dort Kopiertes in Windows ein, dazu ein Button in der Leiste
- Modus `auto` folgt den physischen Monitoren auch im laufenden Betrieb: eingeschaltet → sie werden in ihrer eigenen Auflösung gespiegelt, alle aus → virtuelle Monitore in Fenstergröße
- `smoketest -clip` prüft die Zwischenablage

### Geändert
- `screens.framerate` (60) gilt auch für physische Monitore (Messwerte und Korrektur in `docs/messung.md`)

## [0.7.0] - 2026-12-10

### Geändert
- Latenz bei virtuellen Monitoren von rund 90 auf 31 ms gesenkt (Chrome, 1080p): Monitor mit 120 statt 60 Hz (`screens.refresh`), Stream mit 60 Bildern/s (neu: `screens.framerate`)

### Neu
- `latbench` misst die Latenz auf dem Server ohne Browser

## [0.6.1] - 2026-12-10

### Neu
- Latenzmessung meldet zusätzlich Bildrate und Decoder-Zeit
- Erste Messergebnisse in `docs/messung.md`

## [0.6.0] - 2026-12-10

### Neu
- Betrieb hinter Caddy: `trusted_proxies` in `config.yaml` (echte Client-Adresse für Log und Wartezeit nach Fehlversuchen), Anleitung in `docs/caddy.md`

### Geändert
- Authentik ist nicht mehr Teil des Plans, winstream meldet Nutzer allein über sein Passwort an

## [0.5.2] - 2026-12-10

### Geändert
- Kommt der Decoder des Browsers nicht nach, senkt der Server die Bildrate dieses Bildschirms (30, dann 20 fps), statt nur den Encoder neu zu starten. Nach Neuladen oder Größenänderung gilt wieder die volle Rate.
- Der Browser meldet bei Überlast Diagnosewerte ins Server-Log

## [0.5.1] - 2026-12-10

### Behoben
- Absturz des Servers (Exit-Code 2) bei Monitorabfragen: Windows schrieb Ergebnisse an eine veraltete Stack-Adresse, wenn Go den Stack während des DXGI-Aufrufs verschob

## [0.5.0] - 2026-12-10

### Neu
- **Anmeldung mit Passwort** (`scripts/set-password.ps1`): PBKDF2-Hash in `data/auth.json`, signiertes Sitzungs-Cookie (7 Tage), Wartezeit nach 5 Fehlversuchen. Ohne gesetztes Passwort bleibt der Zugang offen, der Server warnt dann im Log.
- Schutz gegen fremde Webseiten: Origin-Prüfung beim WebSocket und bei der Anmeldung, Content-Security-Policy, kein Einbetten in Frames
- **Skalierung wählbar** (75–200 %, pro Bildschirm im Browser gemerkt). Über 100 % ändert sich nur die Windows-Skalierung, das Bild bleibt in voller Auflösung.
- `smoketest` bricht ab, wenn der Bildschirm gerade benutzt wird

## [0.4.1] - 2026-12-10

### Neu
- Latenzmessung mit Zeitstempel im Bild (Button „Latenz messen“), noch nicht validiert

### Behoben
- Virtuelle Monitore bekamen manchmal eine frühere Auflösung (gemessen: 2560×1288 gewünscht, 1704×924 erhalten). Die Auflösung wird jetzt geprüft und korrigiert, und Anordnungen mit virtuellen Monitoren werden nicht mehr in Windows gespeichert.
- Ein zu langsamer Browser löste alle 1–2 s einen Encoder-Neustart aus. Der Abstand wächst jetzt bis 12 s.
- Encoder werden vor jeder Änderung der Bildschirmanordnung angehalten und laufen beim Neustart nicht mehr doppelt. Anlass war ein Bluescreen (0x119, GPU-Engine ließ sich nicht zurücksetzen) während einer solchen Neustart-Serie; ein Zusammenhang ist wahrscheinlich, aber nicht bewiesen.

## [0.4.0] – 2026-12-09

### Neu
- **Scharfe Darstellung auf Retina-Displays und Handys:** Der virtuelle Monitor rendert in Display-Pixeln (CSS-Größe × `devicePixelRatio`, höchstens `screens.max_pixels` = 2560×1440). winstream setzt die passende Windows-Skalierung pro Monitor (undokumentierte DPI-API der Anzeigeeinstellungen). Gemessen: Macbook 1704×924 @2 → 2600×1414 bei 150 %, Handy 390×700 @3 → 1168×2100 bei 175 %. Windows lässt höchstens so viel Skalierung zu, dass die kürzere Seite logisch etwa 600 Pixel behält.
- **Touch-Bedienung:** Tippen = Klick, langes Drücken (0,5 s) = Rechtsklick, Ziehen = Maus ziehen, zwei Finger = Scrollen (natürliche Richtung). Ein Doppeltipp an fast derselben Stelle nutzt dieselbe Position, damit Windows den Doppelklick erkennt. Browser-Zoom und -Scrollen sind auf der Seite abgeschaltet.
- **Bildschirmtastatur:** Button (nur auf Touch-Geräten) öffnet die Tastatur des Handys. Der Text geht als Unicode an Windows (`text`-Nachricht, KEYEVENTF_UNICODE), Rücktaste und Enter als Tasten. Solange die Tastatur offen ist, wird die Auflösung nicht nachgeführt.
- Statistik zeigt die Windows-Skalierung
- Smoke-Test: `-dpr`

## [0.3.1] – 2026-12-09

### Behoben
- Bei schmalen, hohen Fenstern entstand ein fast quadratischer virtueller Monitor mit Rändern: Die Mindestbreite wurde stur auf 800 gesetzt (gemessen 800×920). Zu kleine und zu große Fenster werden jetzt proportional skaliert, das Seitenverhältnis bleibt erhalten. Die Mindestgröße liegt jetzt bei 640×480 (z. B. 400×1100 → 640×1760).

### Geprüft
- Das Zurückbauen nach dem Trennen funktioniert: Der virtuelle Monitor wird nach 15 s entfernt, Lenovo 1 ist wieder Hauptbildschirm, die Anordnung exakt wie vorher

## [0.3.0] – 2026-12-09

### Neu
- **Dynamische Auflösung (aus Etappe 5 vorgezogen):** Sind die physischen Monitore aus (DDC/CI, VCP 0xD6), legt winstream beim Verbinden einen virtuellen Monitor (SudoVDA) in Größe des Browserfensters an und macht ihn zum Hauptbildschirm. Fenster werden dorthin geholt. Ändert sich die Fenstergröße und bleibt sie 1 s stabil, wird der Monitor in der neuen Größe ersetzt (auch Hochformat). Gemessen: 60–220 ms bis zum neuen Monitor, längstes Standbild 0,75 s. 15 s nach dem Trennen wird der Monitor entfernt und der vorherige Hauptbildschirm wiederhergestellt.
- Sind die physischen Monitore an, werden diese gestreamt (Bildschirm 1 = Hauptbildschirm, 2 = nächster).
- **Mehrere Bildschirme:** `?screen=N` wählt den Bildschirm, jeder hat einen eigenen Encoder. Der neue Button „Weiteren Bildschirm in neuem Fenster öffnen“ öffnet Bildschirm 2 als eigenes Fenster (virtuell: zweiter virtueller Monitor in dessen Fenstergröße). Eingabe und „Fenster herholen“ gelten jeweils für den Bildschirm des Fensters.
- Konfiguration `screens` (mode auto|physical|virtual, max, refresh, idle)
- Protokoll: `size` (Client → Server), `screen` und `error` (Server → Client), siehe docs/protokoll.md
- Smoke-Test: `-screen`, `-w`, `-h`, `-resize WxH`; der Eingabetest übernimmt die Position des Bildschirms vom Server

### Geändert
- `capture.output` wird nicht mehr verwendet; der aufgenommene Monitor wird über seinen Namen bestimmt
- Breite virtueller Monitore wird auf Vielfache von 8 abgerundet (Begründung war falsch, in 0.4.1 entfernt)

## [0.2.9] – 2026-12-09

### Neu
- Virtueller Anzeigetreiber SudoVDA 1.10.9 installiert. Paket `vdisplay` (IOCTL-Steuerung: Monitor anlegen/entfernen, Render-GPU, Watchdog) und Testprogramm `vdtest`. Ergebnis: Ein virtueller Monitor mit 1366×900 erscheint nach 270 ms als Output der P620 und wird mit ddagrab + NVENC aufgenommen.

### Geändert
- Neustart nach Encoder-Fehlern zuerst nach 100 ms, bei wiederholten Fehlern bis 2 s. Eine Änderung der Bildschirmanordnung kostet damit etwa 0,7 s statt 2,4 s Standbild.
- Panics werden bei `-log` in die Logdatei geschrieben; Exit-Code 3, wenn die Logdatei nicht geöffnet werden kann

## [0.2.8] – 2026-12-09

### Neu
- Button „Fenster herholen“: holt alle normalen Fenster, die nicht auf dem gestreamten Monitor liegen, mittig dorthin. Maximierte Fenster bleiben maximiert, Taskleiste und Desktop werden nicht angefasst.

## [0.2.7] – 2026-12-09

### Neu
- Autostart (aus Etappe 7 vorgezogen): `scripts/install-autostart.ps1` legt die Aufgabe „winstream“ an. Sie startet bei Anmeldung mit höchsten Rechten im Benutzerkontext, startet bis zu 5-mal neu, eine Instanz.
- `-log <Datei>`: Logs in eine Datei, auch die Meldungen von net/http
- winstream.exe ist ohne Konsolenfenster gebaut (`-H windowsgui`), FFmpeg startet ebenfalls ohne Fenster (`CREATE_NO_WINDOW`)

### Hinweise
- Nach einem Neustart zeigt Windows den Anmeldebildschirm nur auf dem Hauptbildschirm (jetzt Lenovo 1). Die Proxmox-Konsole bleibt dann schwarz. Notzugang ist RDP; für den Stream nach einem Neustart ist Autologon nötig.

## [0.2.6] – 2026-12-09

### Behoben
- Stream fiel aus, nachdem ein anderer Monitor Hauptbildschirm wurde: Windows zählt die DXGI-Adapter ab dem Adapter des Hauptbildschirms, und der beim Start ermittelte Index passte nicht mehr. Die NVIDIA-GPU wird jetzt bei jedem Encoder-Start und jeder Positionsabfrage neu über DXGI gesucht (Hersteller-ID 0x10DE). Die Suche per FFmpeg-Probe entfällt.

### Neu
- `scripts/set-primary.ps1`: macht einen Monitor zum Hauptbildschirm und behält die Anordnung bei. Läuft über SetDisplayConfig, weil ChangeDisplaySettingsEx in der VM (Proxmox-Adapter + P620) mit DISP_CHANGE_FAILED scheitert. Ohne `-Apply` zeigt es nur eine Vorschau.

## [0.2.5] – 2026-12-09

### Geändert
- Mac-Clients: Cmd wirkt als Strg (Cmd+C/V/Z… wie gewohnt). Tasten, die zusammen mit Cmd gedrückt werden, werden sofort wieder losgelassen, weil macOS ihr keyup nicht meldet.

### Neu
- Button „Windows-Taste“ im Menü

## [0.2.4] – 2026-12-09

### Neu
- Der Server liefert die Seite mit `Cache-Control: no-cache` aus, und die Seite lädt sich nach einem Server-Update von selbst neu (Versionsabgleich per `hello`-Nachricht). Zum Aktualisieren muss man nicht mehr hart neu laden, was mit weitergeleiteten Tasten ohnehin nicht ging.

## [0.2.3] – 2026-12-09

### Geändert
- Wieder konstanter Takt, jetzt 120 Hz mit Verdoppeln (`dup_frames: true`). Mit 0.2.2 wirkte das Bild am Macbook (Firefox, 5-GHz-WLAN) verzögerter. Vermutete Ursachen: Bei ruhigem Bild kamen nur 1–2 Pakete pro Sekunde, das WLAN des Clients geht dann in den Stromsparmodus, und ein Decoder, der ein Bild zurückhält, zeigt es erst beim nächsten an.
  Messung am Server (Maus bewegt, 30 s): 0 Abstände > 25 ms, 2,7 Mbit/s; ruhiges Bild ~100 fps bei 6 Mbit/s. 90 Hz war schlechter (14 Abstände > 25 ms).

### Neu
- Diagnose in der Statistik: größte Empfangslücke und Lücken > 40 ms pro Sekunde (Netz) sowie Zeit vom Empfang bis zur Ausgabe (Decoder)

## [0.2.2] – 2026-12-09

### Behoben
- Ruckeln („Mikro-Freezes“): Bei 60 Hz und verdoppelten Bildern schwebte der Abfragetakt von ddagrab gegen den Monitortakt (59,95 Hz). Etwa 9 Frames pro Sekunde kamen eine Bildperiode zu spät (gemessen am Server: 65 Abstände > 25 ms in 15 s). Jetzt fragt ddagrab mit 120 Hz ab und gibt nur echte Änderungen aus (`dup_frames: false`): 0–8 Abstände > 25 ms in 40 s.

### Geändert
- Rate Control VBR statt CBR: Bei ruhigem Bild ~1–2 Mbit/s statt konstant 20 Mbit/s. CBR hatte jedes Frame auf ~40 KB gebracht. Nenn-Bitrate 40M (bezogen auf 120 fps, real max. ~20–25 Mbit/s).
- Mausbewegungen ergeben eigene Frames, auch zwischen den Monitor-Updates: bis ~70 fps bei Bewegung, bei ruhigem Bild nur ein bis zwei Frames pro Sekunde (die fps-Anzeige sinkt dann, das ist gewollt)
- Der Smoke-Test bewegt die Maus standardmäßig (`-wiggle`) und misst Frame-Abstände und Frame-Größen

## [0.2.1] – 2026-12-09

### Behoben
- Das Bild hakte alle 10 bis 50 s: Der Browser forderte schon bei kurzen Frame-Bündeln (Netz-Jitter) einen IDR an, und jeder IDR bedeutet ~350 ms Standbild durch den Encoder-Neustart. Jetzt erst bei über 30 Frames Rückstau.
- Der Server puffert bis zu 4 Frames pro Client, bevor er verwirft (vorher 1). Kurze TCP-Hänger lösen keinen IDR mehr aus, die Latenz bleibt nach oben begrenzt.
- Mit gefangener Maus war der Zeiger viel zu schnell (rohe Sensorwerte plus Windows-Beschleunigung). Jetzt gilt die lokale Mausgeschwindigkeit, umgerechnet 1:1 in Bildpixel, und der Zeiger bleibt auf dem gestreamten Monitor.
- Die DXGI-Abfrage der Monitorposition (Spitzen > 10 ms) läuft nicht mehr im Eingabeweg

### Neu
- Ausklappbares Seitenmenü im Vollbild (Lasche am linken Rand)
- Das Log nennt den Grund jeder IDR-Anforderung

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
