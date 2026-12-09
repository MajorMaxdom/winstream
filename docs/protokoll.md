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

### `pong` (Text)

```json
{"type":"pong","t":<Client-µs aus ping>,"server":<Server-µs>}
```

Daraus berechnet der Client RTT und Uhrenversatz und schätzt die Latenz vom Server-Empfang bis zur Anzeige.

## Client → Server (Text)

- `{"type":"idr","code":"<Grund>"}`: Keyframe anfordern, nach einem Decoderfehler oder bei dauerhaftem Rückstau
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
