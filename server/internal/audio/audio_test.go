package audio

import (
	"bytes"
	"context"
	"math"
	"os/exec"
	"slices"
	"testing"
	"time"
)

func TestOggReader(t *testing.T) {
	page := func(lace []byte, body []byte) []byte {
		h := make([]byte, 27)
		copy(h, "OggS")
		h[26] = byte(len(lace))
		return append(append(h, lace...), body...)
	}
	long := bytes.Repeat([]byte{7}, 300)
	s := page([]byte{3, 2}, []byte("abcde"))
	s = append(s, page([]byte{255}, long[:255])...) // packet across two pages
	s = append(s, page([]byte{45, 1}, append(slices.Clone(long[255:]), 'z'))...)
	r := newOggReader(bytes.NewReader(s))
	for _, want := range []string{"abc", "de", string(long), "z"} {
		if p, err := r.next(); err != nil || string(p) != want {
			t.Fatalf("%d bytes, %v; want %d", len(p), err, len(want))
		}
	}
	if _, err := r.next(); err == nil {
		t.Fatal("end expected")
	}
}

func TestSilenceGate(t *testing.T) {
	var g silenceGate
	zero, loud := make([]byte, Rate/100*frameBytes), bytes.Repeat([]byte{1}, 1920)
	n := 0
	for range 100 {
		if !g.skip(zero) {
			n++
		}
	}
	if n != 50 || g.skip(loud) || g.skip(zero) {
		t.Fatalf("%d packets of silence let through", n)
	}
}

// How long does the encoder hold back a packet?
func TestEncoderDelay(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is missing")
	}
	got := make(chan time.Time, 1000)
	e, err := startEncoder(context.Background(), ff, func([]byte) { got <- time.Now() })
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	buf := make([]byte, Rate/100*frameBytes)
	for i := range len(buf) / 4 {
		v := int16(8000 * math.Sin(float64(i)*2*math.Pi/48))
		buf[i*4], buf[i*4+1] = byte(v), byte(v>>8)
		buf[i*4+2], buf[i*4+3] = buf[i*4], buf[i*4+1]
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var sent []time.Time
	for range 200 {
		<-tick.C
		sent = append(sent, time.Now())
		_, _ = e.in.Write(buf)
	}
	time.Sleep(200 * time.Millisecond)
	n := len(got)
	var lag []float64
	for i := range n {
		at := <-got
		if i > 80 {
			lag = append(lag, float64(at.Sub(sent[i]).Microseconds())/1000)
		}
	}
	if len(lag) == 0 {
		t.Fatalf("only %d packets", n)
	}
	slices.Sort(lag)
	t.Logf("%d of 200 packets, delay p50 %.1f ms, max %.1f ms", n, lag[len(lag)/2], lag[len(lag)-1])
	if n < 190 || lag[len(lag)/2] > 30 {
		t.Error("encoder holds back too much")
	}
}
