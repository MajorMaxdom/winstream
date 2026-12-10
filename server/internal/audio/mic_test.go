package audio

import (
	"testing"
	"time"
)

func TestMicBuffer(t *testing.T) {
	var q micBuffer
	piece := make([]byte, micBytes(20*time.Millisecond))
	q.add(piece)
	if q.take(100) != nil {
		t.Error("plays before enough has been collected")
	}
	q.add(piece)
	if len(q.take(len(piece))) != len(piece) || len(q.take(2*len(piece))) != len(piece) {
		t.Error("does not play what has been collected")
	}
	q.add(piece)
	if q.take(100) != nil {
		t.Error("does not wait after running dry")
	}
	for range 50 { // a second arrives at once after a network hiccup
		q.add(piece)
	}
	if len(q.b) > micBytes(micMax) {
		t.Errorf("%d bytes waiting", len(q.b))
	}
}
