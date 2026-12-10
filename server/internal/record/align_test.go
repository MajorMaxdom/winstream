package record

import (
	"bytes"
	"testing"
	"time"

	"winstream/server/internal/audio"
)

const ms = time.Millisecond

func TestAligner(t *testing.T) {
	var a aligner
	var out []byte
	// 1 s pause, 300 ms of sound arriving in uneven pieces, pause
	for now := 20 * ms; now <= 2*time.Second; now += 20 * ms {
		var pcm []byte
		if now > time.Second && now <= 1300*ms && now%(60*ms) == 0 {
			pcm = bytes.Repeat([]byte{1}, audio.Bytes(60*ms))
		}
		out = append(out, a.next(now, pcm)...)
	}
	first, last := bytes.IndexByte(out, 1), bytes.LastIndexByte(out, 1)+1
	if start := audio.Duration(first); start < 940*ms || start > 1020*ms {
		t.Errorf("sound starts at %v", start)
	}
	if bytes.IndexByte(out[first:last], 0) >= 0 {
		t.Error("silence inside the sound")
	}
	if l := audio.Duration(len(out)); l < 1900*ms || l > 2*time.Second {
		t.Errorf("length %v", l)
	}
}

// A sound card that runs 1 % too fast or too slow must not move the sound away from the picture.
func TestAlignerDrift(t *testing.T) {
	for _, piece := range []time.Duration{19800 * time.Microsecond, 20200 * time.Microsecond} {
		var a aligner
		for now := 20 * ms; now <= time.Minute; now += 20 * ms {
			a.next(now, make([]byte, audio.Bytes(piece)))
			if d := (now - a.written).Abs(); d > maxDrift+20*ms {
				t.Fatalf("piece %v: %v off after %v", piece, d, now)
			}
		}
	}
}
