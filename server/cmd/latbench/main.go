// latbench measures the latency on the server without a browser: show the measuring clock, capture and encode,
// remember when every packet arrives, decode later at leisure and compare the timestamp in the picture.
// Result: composition + capture + NVENC + pipe. Works next to a running stream, but then puts load on the same GPU.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"winstream/server/internal/capture"
	"winstream/server/internal/config"
	"winstream/server/internal/display"
	"winstream/server/internal/winmgmt"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "configuration")
	fps := flag.Int("fps", 0, "frame rate of the capture (0 = configuration)")
	dup := flag.Bool("dup", true, "repeat pictures")
	out := flag.Int("output", 0, "monitor at the adapter")
	chroma := flag.String("chroma", "420", "colour resolution: 420 or 444")
	sub := flag.String("sub", "", "replace FFmpeg arguments, arguments separated by |: old=>new;old=>new")
	dur := flag.Duration("t", 6*time.Second, "duration (the first second does not count)")
	flag.Parse()
	if err := run(*cfgPath, *sub, *chroma, *fps, *dup, *out, *dur); err != nil {
		fmt.Fprintln(os.Stderr, "FAILED:", err)
		os.Exit(1)
	}
}

type pkt struct {
	at   time.Time
	size int
}

func run(cfgPath, sub, chroma string, fps int, dup bool, out int, dur time.Duration) error {
	display.SetDPIAware()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if fps > 0 {
		cfg.Capture.Framerate = fps
	}
	cfg.Encoder.Chroma = chroma
	cfg.Capture.DupFrames, cfg.Capture.Output = dup, out
	adapter, err := display.ResolveAdapter(cfg.Capture.Adapter)
	if err != nil {
		return err
	}
	capture.Tweak = func(args []string) []string {
		a := strings.Join(args, "|")
		for _, s := range strings.Split(sub, ";") {
			if o, n, ok := strings.Cut(s, "=>"); ok {
				if !strings.Contains(a, o) {
					panic("not found: " + o)
				}
				a = strings.Replace(a, o, n, 1)
			}
		}
		return strings.Split(a, "|")
	}
	clock := winmgmt.StartClock(func() (display.Rect, error) { return display.OutputRect(adapter, out) })
	defer clock.Stop()

	var stream bytes.Buffer
	var pkts []pkt
	ctx, cancel := context.WithTimeout(context.Background(), dur)
	defer cancel()
	err = capture.Run(ctx, cfg, adapter, slog.New(slog.DiscardHandler), func(p capture.Packet) {
		now := time.Now()
		if p.SeqHeader {
			stream.Write(paramSets(p.Data))
			return
		}
		pkts = append(pkts, pkt{now, len(p.Data)})
		for d := p.Data; len(d) > 4; { // AVCC -> Annex B
			n := int(binary.BigEndian.Uint32(d))
			if n > len(d)-4 {
				break
			}
			stream.Write([]byte{0, 0, 0, 1})
			stream.Write(d[4 : 4+n])
			d = d[4+n:]
		}
	})
	if ctx.Err() == nil {
		return err
	}

	w, h := winmgmt.ClockCells*winmgmt.ClockCell, winmgmt.ClockHeight
	dec := exec.Command(cfg.FFmpeg, "-loglevel", "error", "-flags", "low_delay", "-f", "h264", "-i", "pipe:0",
		"-vf", fmt.Sprintf("crop=%d:%d:0:0", w, h), "-fps_mode", "passthrough", "-pix_fmt", "gray", "-f", "rawvideo", "pipe:1")
	dec.Stdin = &stream
	// stderr stays off: the muxer reports harmless timestamp warnings for every picture.
	raw, err := dec.Output()
	if err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	frames := len(raw) / (w * h)
	if frames != len(pkts) {
		return fmt.Errorf("%d packets, but %d pictures: cannot match them reliably", len(pkts), frames)
	}

	var all, fresh, gaps []float64
	var last uint32
	missing, bytesSum := 0, 0
	for i, p := range pkts {
		if p.at.Sub(pkts[0].at) < time.Second {
			continue
		}
		bytesSum += p.size
		gaps = append(gaps, float64(p.at.Sub(pkts[i-1].at).Microseconds())/1000)
		row := raw[i*w*h+h/2*w:]
		lum := func(c int) byte { return row[c*winmgmt.ClockCell+winmgmt.ClockCell/2] }
		if lum(0) < 160 || lum(1) > 96 {
			missing++
			continue
		}
		var v uint32
		for c := 2; c < winmgmt.ClockCells; c++ {
			v <<= 1
			if lum(c) > 128 {
				v |= 1
			}
		}
		lat := float64(int32(uint32(p.at.UnixMilli()) - v))
		all = append(all, lat)
		if v != last {
			fresh = append(fresh, lat) // first picture with this timestamp, without repetitions
		}
		last = v
	}
	if len(gaps) == 0 {
		return io.ErrUnexpectedEOF
	}
	secs := pkts[len(pkts)-1].at.Sub(pkts[0].at).Seconds() - 1
	fmt.Printf("fps=%d dup=%v: delivered %.1f fps, new pictures %.1f/s, %.1f Mbit/s, without clock %d\n", cfg.Capture.Framerate, dup,
		float64(len(gaps))/secs, float64(len(fresh))/secs, float64(bytesSum)*8/1e6/secs, missing)
	show("  all pictures ms", all)
	show("  new pictures ms", fresh)
	show("  packet gap ms", gaps)
	return nil
}

func show(name string, v []float64) {
	if len(v) == 0 {
		return
	}
	slices.Sort(v)
	p := func(q float64) float64 { return v[min(len(v)-1, int(float64(len(v))*q))] }
	fmt.Printf("%-18s min %5.1f  p50 %5.1f  p95 %5.1f  max %5.1f\n", name, v[0], p(.5), p(.95), v[len(v)-1])
}

// paramSets reads SPS and PPS from the avcC record and returns them as Annex B.
func paramSets(a []byte) []byte {
	var out []byte
	i := 5
	for _, mask := range []byte{0x1f, 0xff} {
		if i >= len(a) {
			break
		}
		n := int(a[i] & mask)
		i++
		for ; n > 0 && i+2 <= len(a); n-- {
			l := int(binary.BigEndian.Uint16(a[i:]))
			if i+2+l > len(a) {
				return out
			}
			out = append(append(out, 0, 0, 0, 1), a[i+2:i+2+l]...)
			i += 2 + l
		}
	}
	return out
}
