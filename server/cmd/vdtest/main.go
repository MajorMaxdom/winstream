// vdtest checks SudoVDA together with winstream: create a virtual monitor (P620 as render GPU), find it with DXGI,
// capture it with ddagrab + h264_nvenc and remove it again.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"winstream/server/internal/display"
	"winstream/server/internal/vdisplay"
)

func main() {
	w := flag.Uint("w", 1366, "width")
	h := flag.Uint("h", 900, "height")
	hz := flag.Uint("hz", 60, "refresh rate")
	ffmpeg := flag.String("ffmpeg", "ffmpeg", "FFmpeg")
	serial := flag.String("serial", "WS0001", "serial number of the virtual monitor (Windows remembers settings per monitor)")
	noCapture := flag.Bool("nocapture", false, "only check monitor and resolution, no capture")
	keep := flag.Duration("keep", 0, "keep the monitor for this long (to look at it)")
	flag.Parse()
	if err := run(uint32(*w), uint32(*h), uint32(*hz), *ffmpeg, *keep, *serial, *noCapture); err != nil {
		fmt.Fprintln(os.Stderr, "FAILED:", err)
		os.Exit(1)
	}
}

func run(w, h, hz uint32, ffmpeg string, keep time.Duration, serial string, noCapture bool) error {
	display.SetDPIAware()
	dev, err := vdisplay.Open()
	if err != nil {
		return err
	}
	defer dev.Close()
	v, err := dev.Version()
	if err != nil {
		return fmt.Errorf("protocol version: %w", err)
	}
	to, cd, _ := dev.Watchdog()
	fmt.Printf("SudoVDA protocol %d.%d.%d, Watchdog %d s (left %d s)\n", v.Major, v.Minor, v.Incremental, to, cd)

	nv, name, err := display.FindAdapter(display.VendorNVIDIA)
	if err != nil {
		return err
	}
	lo, hi, err := display.AdapterLUID(nv)
	if err != nil {
		return err
	}
	if err := dev.SetRenderAdapter(lo, hi); err != nil {
		return fmt.Errorf("set render GPU: %w", err)
	}
	fmt.Printf("Render-GPU: %s (Adapter %d, LUID %08x:%08x)\n", name, nv, hi, lo)

	// Serve the watchdog as long as the monitor exists.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = dev.Ping()
			}
		}
	}()

	start := time.Now()
	mon, err := dev.Add(w, h, hz, "winstream", serial)
	if err != nil {
		return err
	}
	defer func() {
		if err := dev.Remove(mon); err != nil {
			fmt.Println("removing failed:", err)
		} else {
			fmt.Println("monitor removed")
		}
	}()
	fmt.Printf("monitor created: target %d, Adapter-LUID %08x:%08x\n", mon.TargetID, mon.LUIDHigh, mon.LUIDLow)

	// Wait until the monitor appears in DXGI (on which adapter?).
	var found *display.Output
	foundAdapter := -1
	for time.Since(start) < 10*time.Second && found == nil {
		time.Sleep(250 * time.Millisecond)
		for a := 0; a < 8; a++ {
			outs, err := display.Outputs(a)
			if err != nil {
				break
			}
			for i := range outs {
				if outs[i].Rect.W() == int32(w) && outs[i].Rect.H() == int32(h) {
					found, foundAdapter = &outs[i], a
				}
			}
		}
	}
	if found == nil {
		return fmt.Errorf("virtual monitor %dx%d not visible in DXGI after 10 s", w, h)
	}
	fmt.Printf("in DXGI after %d ms: adapter %d, output %d, %s at %d,%d (%dx%d)\n",
		time.Since(start).Milliseconds(), foundAdapter, found.Index, found.Name,
		found.Rect.Left, found.Rect.Top, found.Rect.W(), found.Rect.H())
	if foundAdapter != nv {
		fmt.Println("WARNING: the monitor is not on the NVIDIA GPU")
	}

	if noCapture {
		time.Sleep(keep)
		return nil
	}

	// Capture test: 240 frames at 120 Hz.
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-stats",
		"-init_hw_device", "d3d11va=d3d:" + strconv.Itoa(foundAdapter), "-filter_hw_device", "d3d",
		"-filter_complex", fmt.Sprintf("ddagrab=output_idx=%d:framerate=120[v]", found.Index), "-map", "[v]",
		"-frames:v", "240", "-c:v", "h264_nvenc", "-preset", "p1", "-tune", "ull", "-bf", "0", "-f", "null", "-"}
	t0 := time.Now()
	out, err := exec.Command(ffmpeg, args...).CombinedOutput()
	last := strings.TrimSpace(string(out))
	if i := strings.LastIndex(last, "frame="); i >= 0 {
		last = last[i:]
	}
	if err != nil {
		return fmt.Errorf("capture failed: %v\n%s", err, out)
	}
	fmt.Printf("capture OK in %d ms: %s\n", time.Since(t0).Milliseconds(), strings.ReplaceAll(last, "\r", " "))

	if keep > 0 {
		fmt.Printf("keeping the monitor for %s...\n", keep)
		time.Sleep(keep)
	}
	return nil
}
