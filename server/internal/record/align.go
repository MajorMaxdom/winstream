package record

import (
	"time"

	"winstream/server/internal/audio"
)

const (
	idleAfter = 60 * time.Millisecond  // no data for this long: nothing is playing
	maxDrift  = 200 * time.Millisecond // sound card and system clock run slightly differently
)

// aligner places the captured sound on the time line of the recording. Windows delivers nothing while nothing plays, so
// pauses are filled with silence. Silence never goes into the middle of a running sound, unless the clocks have drifted.
type aligner struct {
	written time.Duration
	heard   time.Duration // when data last arrived
}

// next returns what to write at time now (since the start), given the sound captured since the last call.
func (a *aligner) next(now time.Duration, pcm []byte) []byte {
	behind := now - a.written - audio.Duration(len(pcm))
	idle := now-a.heard > idleAfter
	silence := func(d time.Duration) []byte { return make([]byte, audio.Bytes(max(d, 0))) }
	out := pcm
	switch {
	case len(pcm) == 0 && idle: // stay a little behind, so that a sound that is just starting still fits in
		out = silence(behind - idleAfter)
	case len(pcm) > 0 && (idle || behind > maxDrift):
		out = append(silence(behind), pcm...)
	case behind < -maxDrift:
		out = pcm[min(len(pcm), audio.Bytes(-behind)):]
	}
	if len(pcm) > 0 {
		a.heard = now
	}
	a.written += audio.Duration(len(out))
	return out
}
