# Messung Etappe 3

**Abnahmekriterium:** 1080p60 bei weniger als 60 ms Glass-to-Glass im LAN, CPU-Last der VM unter 30 %.
**Stand: noch nicht erfüllt.** Die erste Messung lief mit 2560×1288 und 30 fps, eine Messung mit 1080p60 steht aus.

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
