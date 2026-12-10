# Protokoll (WebSocket `/ws`)

Ein WebSocket, ohne Kompression. Binärnachrichten sind Video, Textnachrichten sind JSON-Steuernachrichten.

## Server → Client

### `config` (Text)

Wird beim Verbinden und bei jedem neuen Encoder-Lauf gesendet.

```json
{"type":"config","codec":"avc1.640032","description":"<base64 avcC>","gen":3}
```

- `codec`: WebCodecs-Codec-String, aus dem avcC-Record abgeleitet
- `description`: AVCDecoderConfigurationRecord (SPS/PPS). Der Decoder läuft damit im AVC-Format, nicht in Annex B.
- Ändert sich `codec` oder `description`, konfiguriert der Client den Decoder neu und wartet auf einen Keyframe.

### Video (binär)

| Offset | Größe | Inhalt |
|---|---|---|
| 0 | 1 | Typ, `1` = Video |
| 1 | 1 | Flags, Bit 0 = Keyframe (IDR) |
| 2 | 8 | Serverzeit beim Empfang vom Encoder, µs seit Unix-Epoche (BE) |
| 10 | 4 | Sequenznummer (BE) |
| 14 | … | Access Unit im AVCC-Format (4-Byte-Längenpräfixe) |

### `hello` (Text)

```json
{"type":"hello","version":"0.2.5"}
```

Erste Nachricht jeder Verbindung. Weicht die Version bei einer neuen Verbindung von der zuvor gesehenen ab, lädt die Seite sich neu.

### `screen` (Text, seit 0.3.0)

Nach der Anmeldung und nach jeder Größenänderung: `{"type":"screen","index":0,"count":2,"mode":"virtual","name":"\\\\.\\DISPLAY6","w":1704,"h":924}`. `count` = verfügbare Bildschirme im aktuellen Modus, `w`/`h` = tatsächliche Auflösung.

### `error` (Text, seit 0.3.0)

`{"type":"error","text":"…"}`, z. B. wenn der gewählte Bildschirm nicht existiert.

### `pong` (Text)

```json
{"type":"pong","t":<Client-µs aus ping>,"server":<Server-µs>}
```

Daraus berechnet der Client RTT und Uhrenversatz und schätzt die Latenz vom Server-Empfang bis zur Anzeige.

## Client → Server (Text)

### Bildschirm wählen und Größe melden (seit 0.3.0)

Die WebSocket-URL wählt den Bildschirm: `/ws?screen=N` (0 = Hauptbildschirm). Direkt nach dem Öffnen schickt der Client `{"type":"size","w":1710,"h":924,"dpr":2,"zoom":100}` (Bildfläche in CSS-Pixeln, `devicePixelRatio` und gewählte Skalierung in Prozent); erst damit meldet der Server den Bildschirm an und beginnt zu streamen. Ändert sich die Fenstergröße und bleibt sie 1 s stabil, schickt der Client erneut `size`. Im virtuellen Modus ersetzt der Server dann den Monitor durch einen in der neuen Größe (gerade Kantenlängen, 640×480 bis 3840×2160, Seitenverhältnis bleibt erhalten; etwa 0,2 s plus Encoder-Neustart). Melden mehrere Clients denselben Bildschirm, gilt die zuletzt gemeldete Größe.

Mit `screens.hidpi` rendert der virtuelle Monitor in Display-Pixeln (CSS × dpr, begrenzt auf `screens.max_pixels`), und Windows bekommt die passende Skalierung (Stufen 100–500 %). Windows begrenzt die Skalierung so, dass die kürzere Seite logisch mindestens etwa 600 Pixel hat; `screen.scale` meldet die eingestellte Stufe.

`{"type":"gather"}` holt alle Fenster auf den Bildschirm dieses Clients.

### Text (seit 0.4.0)

`{"type":"text","text":"äb€"}` tippt Unicode-Text unabhängig vom Tastaturlayout (KEYEVENTF_UNICODE), für Bildschirmtastaturen von Handys, die keine Tastencodes liefern. `\n` wird zu Enter, `\t` zu Tab. Höchstens 4096 Bytes pro Nachricht.

- `{"type":"idr","code":"<Grund>"}`: Keyframe anfordern, nach einem Decoderfehler oder bei dauerhaftem Rückstau
- Mauszeiger (seit 0.19.0): `cursor:true` in `size` und `settings` heißt, der Client zeichnet ihn selbst; tun das alle, fehlt er im Video. Der Server schickt `{"type":"cursor","png":"<Base64>","w":48,"h":48,"x":0,"y":0}` bei jeder neuen Form (`x`/`y` = Spitze, `png:null` = unsichtbar) und nach `{"type":"cursorpos","down":true}` laufend `{"type":"cpos","x":0.5,"y":0.5}`
- `{"type":"visible","down":false}`: Seite nicht sichtbar, keine Bilder mehr schicken (Ton läuft weiter); `true` nimmt den Strom mit einem Keyframe wieder auf (seit 0.18.0)
- `{"type":"ping","t":<µs>}`: Zeitabgleich

### Eingabe (seit 0.2.0)

| Nachricht | Bedeutung |
|---|---|
| `{"type":"mabs","x":0.5,"y":0.5}` | Maus absolut, 0..1 im gestreamten Bild. Der Server rechnet das in Desktop-Pixel des Monitors um (DXGI-Koordinaten). |
| `{"type":"mrel","dx":3,"dy":-1}` | Maus relativ (Pointer Lock), in Bildpixeln. Der Server setzt die Position absolut (aktuelle Position + Delta, ohne Windows-Beschleunigung) und begrenzt sie auf den Monitor. |
| `{"type":"mbtn","b":0,"down":true}` | Maustaste: 0 links, 1 Mitte, 2 rechts, 3 zurück, 4 vor |
| `{"type":"wheel","dx":0,"dy":120}` | Mausrad in WHEEL_DELTA-Einheiten (120 = eine Raste, positiv = hoch/rechts), Bruchteile werden gesammelt |
| `{"type":"key","code":"KeyA","down":true}` | Taste als `KeyboardEvent.code`. Der Server sendet den Scancode, das Tastaturlayout von Windows (de-DE) gilt. |
| `{"type":"reset"}` | Alle gedrückten Tasten und Maustasten loslassen (bei Fokusverlust) |

Beim Trennen lässt der Server ebenfalls alles los. Strg+Alt+Entf kann der Browser nicht abfangen und SendInput nicht auslösen. Der Ersatz-Button sendet deshalb Strg+Umschalt+Esc (Task-Manager). Im Vollbild sperrt Chromium per Keyboard Lock auch Win, Esc und Strg+W für Windows. Alt+Tab bleibt beim lokalen System.

## Backpressure

- Pro Client sind höchstens 4 Frames ausstehend (~65 ms). Läuft der Puffer voll, wird alles verworfen, nach einem Verlust gehen nur noch Keyframes raus, und der Server fordert einmalig einen IDR an. Die Latenz bleibt nach oben begrenzt.
- Warum nicht nur 1 Frame: Jeder Verlust erzwingt einen IDR, und der kostet ~350 ms Standbild. Mit 1 Frame lösten schon kurze TCP-Hänger Standbilder aus (gemessen in 0.2.0).
- Ein eintreffender Keyframe verwirft den Rückstand vor ihm.
- Der Browser fordert per `idr` erst ab 30 Frames in der Decoder-Warteschlange einen IDR an, oder nach einem Decoderfehler.
- FFmpeg/NVENC kennt keinen IDR-Befehl zur Laufzeit. Ein IDR wird deshalb durch einen Encoder-Neustart erzeugt (gemessen ca. 350 ms bis zum ersten Keyframe), höchstens alle 750 ms.
- Ohne Clients stoppt der Encoder nach 10 s.

## Encoder-Pipeline

```
ffmpeg -init_hw_device d3d11va=d3d:<NVIDIA-Adapter> -filter_hw_device d3d
       -filter_complex ddagrab=output_idx=0:framerate=60[v]   (Frames bleiben auf der GPU)
       -c:v h264_nvenc -preset p1 -tune ull -bf 0 -rc cbr ... -zerolatency 1 -delay 0
       -flush_packets 1 -f flv pipe:1
```

FLV dient nur als Rahmung: Jedes Paket hat ein Längenfeld, ein Frame ist also sofort vollständig. Mit rohem Annex B würde man auf den nächsten Startcode warten, das kostet einen Frame Latenz.

`-filter_hw_device` ist nötig, weil `ddagrab` sonst auf Adapter 0 landet. In dieser VM ist das der „Microsoft Basic Render Driver“, und damit scheitert die Aufnahme.

## Anmeldung

Ist ein Passwort gesetzt (`data/auth.json`), brauchen alle Pfade außer `/login`, `/login.js`, `/style.css` und `/healthz` das Cookie `winstream`. `/` leitet sonst zu `/login`, alles andere (auch `/ws`) antwortet mit 401. `POST /login` erwartet das Formularfeld `password`. Das Cookie ist immer `Secure`, HTTPS ist also Pflicht (direkt oder über Caddy). Hinter Caddy gelten zusätzlich `trusted_proxies` und der unveränderte `Host`-Header, siehe [caddy.md](caddy.md).

## Weitere Nachrichten

- `hello` (Server): `version` und `users` = Clients, die diesen Bildschirm bereits benutzen
- `measure` (Client): `{"type":"measure","down":true}` blendet den Zeitstempel ein, `false` entfernt ihn
- `report` (Client): `text` mit dem Messergebnis, landet als `msg=Messung` im Log
- URL-Parameter der Seite: `measure=1` startet die Messung, `size=1920x1080` erzwingt eine Größe

## Zwischenablage (seit 0.8.0)

Text (höchstens 1 Million Zeichen) und seit 0.10.0 Bilder. Für Text gilt: UTF-8, Zeilenenden als `\n`. Inhalte stehen nie im Log.

- Server → Client: `{"type":"clip","text":"…","own":false}` bei jeder Änderung in Windows. `text` ist leer, wenn der Inhalt kein Text ist, zu groß ist oder von einem Passwortmanager als vertraulich markiert wurde (`ExcludeClipboardContentFromMonitorProcessing`). `own` heißt: Der Inhalt kam von einem Browser.
- Client → Server: `{"type":"clip","text":"…"}` setzt die Windows-Zwischenablage. Der Server verarbeitet Nachrichten der Reihe nach, ein folgendes Strg+V fügt also den neuen Text ein.

Der Client schreibt Windows-Text nur im Fenster mit Fokus in die lokale Zwischenablage. Firefox erlaubt das nur kurz nach einem Klick oder Tastendruck, sonst wird es beim nächsten nachgeholt. Bei Strg+V hält der Client alle Eingaben zurück, bis der Browser den lokalen Text liefert (höchstens 1,5 s, bei Bildern bis zum Ende der Übertragung). Gesendet wird er nur, wenn er lokal neu kopiert wurde, damit Formatierungen und Bilder in Windows erhalten bleiben.

Bilder laufen als PNG per HTTP, damit sie den Videostrom nicht aufhalten (höchstens 32 MB und 32 Megapixel). Enthält die Zwischenablage auch Text, hat der Text Vorrang.

- Windows → Browser: `clip` enthält statt Text eine Nummer (`"image":123`). Das Fenster mit Fokus holt das Bild mit `GET /clip?seq=123`. Antwort 404, wenn inzwischen etwas anderes kopiert wurde.
- Browser → Windows: `POST /clip` mit dem PNG. Nach der Antwort (204) schickt der Client das zurückgehaltene Strg+V. Windows bekommt das Bild als `PNG` und als `CF_DIB` (Transparenz auf Weiß gerechnet).

### Dateien (seit 0.12.0)

- Browser → Windows: `POST /files` als `multipart/form-data` (höchstens 8 GB). Der Server speichert nach `%TEMP%\winstream-files\<zufällig>`, bereinigt die Namen und legt die Dateien als `CF_HDROP` in die Zwischenablage. Ordner, die älter als 24 Stunden sind, räumt er beim nächsten Upload weg.
- Dauert der Upload nach Strg+V länger als 2 s, gibt der Client die Eingabe wieder frei und lässt das Strg+V weg. Ein Hinweis meldet, wann die Dateien bereit sind.
- Windows → Browser: `clip` enthält `files` (Anzahl), `name` (erster Name) und `seq`. `GET /files?seq=…` liefert eine einzelne Datei direkt, mehrere Dateien oder Ordner als ZIP ohne Komprimierung. Lässt sich etwas nicht lesen, bricht der Server den Download ab.
- Die lokale Zwischenablage kann ein Browser nicht mit Dateien füllen, deshalb der Download.

### Einstellungen (seit 0.13.0)

- `size` enthält zusätzlich `full` (Browser kann und will 4:4:4), `mbit` und `fps` (Höchstwerte, 0 = Standard des Servers). Änderungen danach: `{"type":"settings","full":true,"mbit":20,"fps":0,"code":"geändert"}`.
- Alle Browser an einem Bildschirm teilen sich einen Encoder, deshalb gilt jeweils der sparsamste Wunsch. Ändert sich das Ergebnis, startet der Encoder neu (~350 ms Standbild).
- Bei „Automatisch“ pausiert der Browser 4:4:4 einen Tag lang, wenn sein Decoder nicht nachkommt.

### Qualität bei langsamem Netz (seit 0.14.0)

| Stufe | Bitrate | Farbe | Auflösung | Bildrate |
|---|---|---|---|---|
| 0 | 100 % | 4:4:4, wenn möglich | voll | voll |
| 1 | 50 % | 4:2:0 | voll | voll |
| 2 | 25 % | 4:2:0 | voll | voll |
| 3 | 12 % | 4:2:0 | zwei Drittel | höchstens 20 |

- Auslöser ist der volle Sendepuffer eines Clients. Ein einzelner Stau ändert nichts, ein zweiter innerhalb von 20 s senkt um eine Stufe.
- Angehoben wird nach 15 s ohne Stau bei stehendem Bild, sonst nach 30 s. Führt das gleich wieder zum Stau, verdoppelt sich die Wartezeit (bis 10 min).
- Der Server meldet die Stufe mit `{"type":"net","percent":50}`. Alle Browser an einem Bildschirm teilen sich die Stufe.

### Ton (seit 0.15.0)

- Der Client bestellt den Ton mit `{"type":"audio","down":true}` und nach jeder neuen Verbindung erneut. Aufnahme und Encoder laufen nur, solange jemand zuhört.
- Binärnachricht mit Typ `2`, sonst gleicher Kopf wie beim Video: Zeit, Sequenznummer, dann ein Opus-Paket (48 kHz, Stereo, 10 ms, 128 kbit/s).
- Nach 0,5 s Stille sendet der Server nichts mehr. Ton geht vor Bild; bei Stau bleiben höchstens 30 Pakete (300 ms) liegen, der älteste Ton fällt weg.
- Aufgenommen wird das Standard-Wiedergabegerät. Wechselt es, folgt die Aufnahme innerhalb einer Sekunde. Ohne Gerät wartet der Server.
- Der Browser hält etwa 40 ms Vorrat (nach Aussetzern mehr, höchstens 200 ms) und gleicht Taktunterschiede mit höchstens 0,5 % Geschwindigkeitsänderung aus.
- Sind mehrere Fenster eines Browsers offen, spielt nur eines (Web Lock `winstream-audio`).

## Moduswechsel (seit 0.8.0)

Mit `screens.mode: auto` fragt der Server alle 5 s per DDC/CI, ob ein physischer Monitor eingeschaltet ist. Ändert sich das (zweite Abfrage nach 1 s), trennt er alle Clients. Sie verbinden sich von selbst neu und bekommen den passenden Modus. Im physischen Modus bestimmt der Monitor die Auflösung, `size` ändert nichts.

Beim Moduswechsel schließt der Server die Verbindung mit dem Code 4001 (seit 0.11.0). Ein Fenster, das per Button auf den anderen Monitor umgeschaltet war, kehrt dann zu dem Bildschirm aus seiner Adresse zurück. Das Umschalten selbst ist eine neue Verbindung mit anderem `screen`.

Seit 0.9.0 schaltet `{"type":"monitors","down":true}` alle physischen Monitore ein, `false` ganz aus (DDC/CI, VCP 0xD6, Wert 1 bzw. 5). `screen.power` sagt, ob das möglich ist. Standby (Wert 4) wird nicht benutzt: Der Lenovo T24d-10 meldet dabei weiter „an“. Nach dem Einschalten dauert es etwa 4 s, bis er wieder antwortet. Reagieren die Monitore nicht, schickt der Server den unveränderten Zustand als `screen`.
