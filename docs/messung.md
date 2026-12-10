# Messung Etappe 3

**Abnahmekriterium:** 1080p60 bei weniger als 60 ms Glass-to-Glass im LAN, CPU-Last der VM unter 30 %.
**Stand: erfüllt mit 0.7.0** (Chrome, 1920×1080, rund 59 fps): p50 31 ms, p95 37 bis 38 ms bis zum Canvas, dazu höchstens rund 17 ms für den Monitor des Clients (geschätzt, nicht gemessen). Der Bildinhalt war dabei überwiegend ein ruhiger Desktop.

## Verfahren

Button „Latenz messen“ oder `?measure=1`. Der Server zeigt oben links einen Strichcode mit seiner Uhrzeit (Binärzahl, Millisekunden), der Browser liest ihn aus jedem dekodierten Bild und vergleicht ihn mit der per Ping abgeglichenen Serverzeit. Alle 5 s geht eine Auswertung als `msg=Messung` ins Log.

Enthalten sind Windows-Komposition, Aufnahme, NVENC, Netz, Decoder und Zeichnen auf das Canvas. **Nicht enthalten** ist die Ausgabe auf den Monitor des Clients. Sie kommt mit etwa einer Bildwiederholung (bei 60 Hz bis rund 17 ms) dazu und lässt sich im Browser nicht messen.

## 10.12.2026, Ubuntu/Firefox 158, 2560×1288, 30 fps

Version 0.6.0, virtueller Monitor, Button „Latenz messen“, über 3 Minuten, 5363 Bilder in 36 Blöcken zu 5 s.

| Wert | Ergebnis |
|---|---|
| Median der Blöcke (p50) | 66 ms |
| p95 der Blöcke (Median) | 87 ms |
| Minimum / Maximum | 21 / 576 ms |
| Netz (RTT, Median) | 2 ms |
| CPU der VM | 0 bis 11 % (10 Stichproben direkt danach, Stream lief) |
| GPU / Encoder | 13 % / 18 % |

Das Maximum stammt aus dem Anfang der Messung: Dort kam der Decoder nicht nach, und der Server senkte die Bildrate auf 30 fps. Das Netz spielt mit 2 ms kaum eine Rolle.

## 10.12.2026, Ursache und Lösung

1080p auf demselben Ubuntu-Client, typische 5-s-Blöcke nach dem Start:

| Version, Einstellung | Browser | fps | p50 | p95 | Decoder p50 |
|---|---|---|---|---|---|
| 0.6.1, Monitor 60 Hz, Stream 120 | Firefox 158 | ~91 | 83 bis 108 ms | 113 bis 154 ms | 25 bis 35 ms |
| 0.6.1, Monitor 60 Hz, Stream 120 | Chrome 158 | ~91 | 80 bis 104 ms | 111 bis 155 ms | 17 bis 38 ms |
| 0.6.1, Monitor 120 Hz, Stream 120 | Chrome 158 | 78 bis 100 | 30 bis 156 ms, dann Überlastung | 47 bis 325 ms | 10 bis 131 ms |
| **0.7.0, Monitor 120 Hz, Stream 60** | Chrome 158 | ~59 | **29 bis 31 ms** | **35 bis 38 ms** | 9 ms |

Nur der Server, ohne Browser (`bin\latbench.exe`, lief neben dem Nutzerstream):

| Monitor | Aufnahme | neue Bilder/s | p50 | p95 |
|---|---|---|---|---|
| 60 Hz | 120, verdoppeln | 35 | 67 ms | 98 ms |
| 60 Hz | 60, verdoppeln | 35 | 40 ms | 68 ms |
| 60 Hz | 1000, nur Änderungen | 37 | 35 ms | 38 ms |
| 120 Hz | 120, verdoppeln | 79 | 19 ms | 23 ms |
| 120 Hz | **60, verdoppeln** | 59 | 16 ms | 20 ms |
| 120 Hz | 1000, nur Änderungen | 120 | 12 ms | 14 ms |

- **Hauptursache:** Bei 60 Hz setzte Windows auf dem virtuellen Monitor nur 35 bis 45 Bilder/s zusammen (`DwmFlush` im Abstand von etwa 16 oder 31 ms), bei 120 Hz stabil 120. Warum, ist nicht geklärt. Die Abstände passen zum 15,6-ms-Timer von Windows.
- **Zweite Ursache:** Mehr als etwa 90 Bilder/s schafft der Decoder des Clients nicht (Chrome meldet dort keinen Hardware-Decoder), dann staut es sich. Deshalb 60 fps im Stream.
- „1000, nur Änderungen“ wäre noch etwa 4 ms schneller, aber ohne gleichmäßigen Paketstrom (siehe CHANGELOG 0.2.2 und 0.2.3) und mit falsch verteilter Bitrate. Nicht übernommen.
- CPU der VM: im Mittel 5,5 % (höchstens 13 %) bei 120 Hz.

**Offen:** Firefox mit 0.7.0, zwei 2K-Bildschirme gleichzeitig, Video in Bewegung und die Lenovo-Monitore im Browser (Serverwerte unten).

## 10.12.2026, physischer Lenovo (1920×1200, 60 Hz), nur Server

| Stream | p50 | p95 |
|---|---|---|
| 120 fps | 36 ms | 96 ms |
| 90 fps | 23 ms | 62 ms |
| 75 fps | 23 ms | 38 ms |
| **60 fps** | **14 ms** | **27 ms** |

Seit 0.8.0 gilt `screens.framerate: 60` deshalb auch hier. Bei 60 fps kamen 56 statt 59 neue Bilder/s an: Aufnahme- und Monitortakt schweben leicht gegeneinander.

**Korrektur (10.12.2026, später):** Die Werte oben entstanden, während ein virtueller 120-Hz-Monitor Hauptbildschirm war. Im echten Lenovo-Betrieb (nur physische Monitore, 60 Hz) ist es langsamer:

| Messung | Ergebnis |
|---|---|
| `DwmFlush` ohne jede Aufnahme | 50 bis 53/s, Abstände etwa 16 oder 32 ms |
| `DwmFlush` mit einer Aufnahme (60 fps) | 44 bis 47/s |
| Lenovo 1, Aufnahme 60 fps | 40 neue Bilder/s, p50 37 ms, p95 70 ms |
| Lenovo 1, Aufnahme 1000, nur Änderungen | 46 neue Bilder/s, p50 23 ms, p95 39 ms |

Windows lässt also schon ohne winstream Bilder aus. Ursache ungeklärt. Verdacht: die Proxmox-Anzeige (Microsoft Basic Display Adapter, meldet 1 Hz), die mit zum Desktop gehört. Ebenfalls noch offen: winstream und FFmpeg laufen über die Aufgabenplanung mit Priorität „niedriger als normal“.

Steht das Bild still, kommen die verdoppelten Bilder stoßweise an (Lücken bis 170 ms). Das ist harmlos, bei bewegtem Bild liegt der Abstand bei p50 19 ms, p99 41 ms.

**Ursache gefunden (10.12.2026):** Die Proxmox-Anzeige (Microsoft Basic Display Adapter) bremst Windows, sobald sie zum Desktop gehört. Server allein, Aufnahme 60 fps, `DwmFlush` mit laufendem Nutzerstream:

| | mit Proxmox-Anzeige | vom Desktop getrennt |
|---|---|---|
| `DwmFlush` | 44/s, p95 32 ms | 60/s, p95 18 ms |
| neue Bilder/s (Lenovo 1 / 2) | 35 bis 40 / 38 bis 39 | 59 / 58 |
| p50 / p95 | 37 bis 48 / 67 bis 72 ms | 27 / 35 bis 36 ms |

- Die Anzeige ist seitdem in Windows vom Desktop getrennt (gespeichert, Anzeigeeinstellungen → „Desktop auf diese Anzeige erweitern“ macht es rückgängig).
- Das Gerät im Geräte-Manager zu deaktivieren hilft nicht: Windows legt dann eine Ersatzanzeige an, die genauso bremst.
- Windows speichert die Anordnung pro Kombination von Monitoren. Ob die Anzeige mit virtuellen Monitoren wieder auftaucht, ist noch zu prüfen. Endgültig: in Proxmox `vga: none`.
- Wahrscheinlich war sie auch der Grund für die ~35 Bilder/s der virtuellen Monitore bei 60 Hz. Ohne sie könnten dort 60 Hz reichen (nicht geprüft).

**Nach dem Entfernen der Proxmox-Anzeige (`vga: none`, 10.12.2026, 11:00):** Windows sieht nur noch die P620 und SudoVDA. Server allein, Aufnahme 60 fps:

| Monitor | neue Bilder/s | p50 | p95 |
|---|---|---|---|
| Lenovo 1 / 2 (60 Hz) | 60 / 57 | 27 / 26 ms | 34 / 35 ms |
| virtuell, 60 Hz | 57 | 27 ms | 35 ms |
| virtuell, 120 Hz | 58 | 16 ms | 20 ms |

Die Proxmox-Anzeige war also auch der Grund für die ~35 Bilder/s bei 60 Hz. `screens.refresh: 120` bleibt trotzdem, wegen der 11 ms. Der virtuelle Testmonitor stand neben den Lenovos, war also nicht Hauptbildschirm. Die Last wurde nicht verglichen.

## Schärfe: volle Farbauflösung (0.13.0, 10.12.2026)

Testbild 1920×1200 mit farbigem Text, kodiert mit den Einstellungen des Streams (p1, ull, VBR). Vergleich mit dem Original in RGB, 60. Bild, höher ist besser:

| | steht | scrollt |
|---|---|---|
| 4:2:0, 20 Mbit/s (bisher) | 24,8 dB | 24,8 dB |
| 4:2:0, 40 Mbit/s | 24,8 dB | 24,9 dB |
| 4:2:0, 20 Mbit/s, Preset p4 | 24,8 dB | 24,8 dB |
| 4:4:4, 20 Mbit/s | 37,3 dB | 35,5 dB |
| 4:4:4, 40 Mbit/s | 44,4 dB | 42,3 dB |

- Die halbe Farbauflösung war die Grenze, nicht Bitrate oder Preset. Das Testbild ist sehr farbig; bei grauem Text ist der Gewinn kleiner.
- Server allein (latbench, 60 fps): p50 26 bis 27 ms bei beiden, 11,7 statt 6,9 Mbit/s.
- Edge auf der VM dekodiert 4:4:4 nur per Software: 5 bis 6 statt 2 bis 3 ms pro Bild. Der Ubuntu-Client ist noch nicht gemessen.
- Zweite Ursache für weiche Schrift: 1920×1200 in einem größeren Fenster wird skaliert. Abhilfe: Bildgröße „1:1“ oder virtuelle Monitore (immer 1:1).

## Langsames Netz (0.14.0, 10.12.2026)

`nettest -plan "0:5,15:20,4:20,0:80"`, videoähnlicher Inhalt über den ganzen Bildschirm, 1920×1200:

| Leitung | Stufe | fps | Daten | Alter der Bilder (p50) |
|---|---|---|---|---|
| frei | 100 % | ~60 | 18 bis 20 Mbit/s | 0 ms |
| 15 Mbit/s | 50 % (nach 2 s) | 48 bis 64 | 8 bis 10 Mbit/s | 4 bis 59 ms |
| 4 Mbit/s | 12 % (nach etwa 1 s) | 19 bis 22 | 2,5 Mbit/s | 6 bis 24 ms, nach dem Einschwingen meist 10 bis 15 ms |

- NVENC hält die Bitrate bei 4:4:4 nicht immer ein: videoähnliches Testbild 46 statt 20 Mbit/s, mit 4:2:0 21 Mbit/s. Deshalb fällt bei einem Stau zuerst die volle Farbe weg.
- Reines Rauschen lässt sich auch auf der kleinsten Stufe nicht unter ~23 Mbit/s (60 fps) bringen. Dann hilft auch die Regelung nicht, das Bild bleibt stehen.
- Nicht geprüft: die kleinste Stufe im Browser (dort wird das Bild wieder auf volle Größe gezogen).

## Ton (0.15.0, 10.12.2026)

- FFmpeg hält Ton aus dem `s16le`-Leser 141 ms zurück (40-ms-Blöcke und Zwischenpuffer). Als WAV-Strom mit `-max_size` für 10 ms: 20 ms. Deshalb geht die Aufnahme als endloser WAV-Strom an FFmpeg.
- Edge auf der VM, Testton: 0 Aussetzer in je 12 s, Puffer 42 bis 49 ms bei 40 ms Ziel. Auf dem Ubuntu-Client und mit echtem Film (Lippensynchronität) noch nicht geprüft.
- Alter des hörbaren Tons 77 bis 87 ms, Bild 3 bis 4 ms (beides ab Ankunft vom Encoder auf dem Server): Der Ton liegt rund 80 ms hinter dem Bild. Später Ton fällt erfahrungsgemäß erst ab etwa 100 ms auf.
- Beide Lenovos über winstream ausgeschaltet (antworten nicht mehr auf DDC/CI): Windows behält ihre Audioausgänge aktiv, ein leiser Testton kommt in der Aufnahme an (3,98 s von 4 s). Ein virtuelles Audiogerät ist dafür nicht nötig. Das gilt auch nach einem Neustart der VM. Nicht geprüft: Monitore stromlos oder abgesteckt.

### Testplan: Ton und Monitore nach Neustart

Monitore und Proxmox-Host hängen an derselben Steckdose: Stromlos sind die Monitore nur zusammen mit dem Host.

1. **VM-Neustart bei ausgeschalteten Monitoren** (erledigt am 10.12.2026). Geprüft wurde: winstream startet von selbst, Modus `virtual`, beide Audioausgänge `State=1`, Testton kommt an (`WINSTREAM_AUDIO=1 go test -run TestLiveCapture ./internal/audio`).
   Ergebnis: bestanden. 10 s nach dem Windows-Start (18:46:59) lauscht winstream, 18 s danach ist das erste Bild kodiert. Monitore als aus erkannt, Modus `virtual`, der Browser hat sich selbst wieder verbunden und den Ton eingeschaltet. Beide Audioausgänge `State=1`, Testton 3,98 s von 4 s, keine Systemfehler.
2. **Monitore stromlos oder abgesteckt** (geplant für den 11.12.2026, Nutzer vor Ort). Prüfen: Verschwinden die Audioausgänge, und kommt der Ton nach dem Wiedereinstecken ohne Neustart von winstream zurück?
3. **Host und Monitore gemeinsam stromlos** (Nutzer entscheidet, ob und wann). Prüfen: In welchem Zustand kommen die Monitore zurück, erkennt winstream ihn richtig, ist der Ton da?

## Ausfälle (0.16.0, 10.12.2026)

Zweite Instanz auf `127.0.0.1:9443`, Ausfälle künstlich ausgelöst:

| Ausfall | Ergebnis |
|---|---|
| Server abgestürzt (Prozess beendet) | antwortet nach 1,1 s wieder |
| Server hängt (Prozess angehalten) | antwortet nach 37 s wieder (drei Prüfungen) |
| FFmpeg hängt (Prozess angehalten) | neues Bild nach 10,5 s |
| Aufpasser beendet | Server und FFmpeg enden mit, nichts bleibt übrig |
| Verbindung verstummt, ohne zu schließen (`uitest -freeze`) | Browser bemerkt es nach 11,9 s, Bild 1,4 s später |

Nicht geprüft: `install.ps1` auf einem leeren Rechner (Installation von FFmpeg und Go), Rückkehr zur alten Version, `-Uninstall`, Zustand `session` mit echter RDP-Verbindung.
