package stream

import "time"

// netStep ist eine Qualitätsstufe für langsame Verbindungen.
type netStep struct {
	Percent int  // Anteil der Bitrate
	Sub     bool // Farbe nur in halber Auflösung (4:2:0)
	Small   bool // Bild auf zwei Drittel verkleinern
	FPS     int  // > 0: höchste Bildrate
}

// Volle Farbe fällt zuerst weg: Bei Videos hält NVENC die Bitrate damit nicht ein (46 statt 20 Mbit/s, docs/messung.md).
var netSteps = []netStep{{Percent: 100}, {Percent: 50, Sub: true}, {Percent: 25, Sub: true}, {Percent: 12, Sub: true, Small: true, FPS: 20}}

const (
	netRepeat   = 20 * time.Second // zwei Staus in dieser Zeit: Das Netz schafft die Datenmenge nicht
	netWait     = 15 * time.Second // so lange ohne Stau bis zum Versuch, die Qualität anzuheben
	netWaitMax  = 10 * time.Minute
	netSettled  = 5 * time.Minute // so lange gehalten: Die Wartezeit beginnt wieder von vorn
	netQuietMax = 125_000         // Bytes pro Sekunde: Das Bild steht praktisch still
)

// netControl wählt die Stufe. Jeder Wechsel kostet einen Encoder-Neustart (~350 ms Standbild). Gesenkt wird deshalb nur,
// wenn der Stau ohnehin einen Neustart erzwingt, angehoben möglichst bei stehendem Bild, wo der Neustart nicht auffällt.
type netControl struct {
	step   int
	last   time.Time     // letzter Stau
	raised time.Time     // letzte Anhebung
	wait   time.Duration // verdoppelt sich, wenn eine Anhebung gleich wieder zum Stau führt
	start  time.Time     // Beginn des laufenden Messfensters (1 s)
	bytes  int
	quiet  bool
}

// congested meldet einen Stau (Sendepuffer voll). Rückgabe true: Die Stufe wurde gesenkt.
func (n *netControl) congested(now time.Time) bool {
	repeated := now.Sub(n.last) < netRepeat
	tooEarly := now.Sub(n.raised) < netWait
	n.last = now
	if n.step == len(netSteps)-1 || (!repeated && !tooEarly) {
		return false
	}
	switch {
	case tooEarly:
		n.wait = min(max(n.wait, netWait)*2, netWaitMax)
		n.raised = time.Time{}
	case now.Sub(n.raised) > netSettled:
		n.wait = netWait
	}
	n.step++
	return true
}

// sent zählt die Datenmenge. Rückgabe true: Die Stufe wurde angehoben.
func (n *netControl) sent(now time.Time, size int) bool {
	n.bytes += size
	if now.Sub(n.start) < time.Second {
		return false
	}
	n.quiet = n.bytes < netQuietMax
	n.start, n.bytes = now, 0
	calm := min(now.Sub(n.last), now.Sub(n.raised))
	if n.step == 0 || calm < n.wait || (!n.quiet && calm < 2*n.wait) {
		return false
	}
	n.step--
	n.raised = now
	return true
}
