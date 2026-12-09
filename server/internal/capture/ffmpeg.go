// Package capture startet FFmpeg (ddagrab + h264_nvenc) und liefert H.264-Pakete.
package capture

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"winstream/server/internal/config"
)

var nvidiaDevice = regexp.MustCompile(`Using device 10de:[0-9a-f]{4} \(([^)]*)\)`)

// FindNvidiaAdapter sucht den DXGI-Adapterindex der ersten NVIDIA-GPU.
// Nötig, weil Index 0 in der VM der "Microsoft Basic Render Driver" ist, mit dem ddagrab scheitert.
func FindNvidiaAdapter(ffmpeg string) (int, string, error) {
	for i := 0; i < 8; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, _ := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "verbose",
			"-init_hw_device", "d3d11va=d:"+strconv.Itoa(i),
			"-f", "lavfi", "-i", "nullsrc=s=16x16", "-frames:v", "1", "-f", "null", "-").CombinedOutput()
		cancel()
		s := string(out)
		if m := nvidiaDevice.FindStringSubmatch(s); m != nil {
			return i, m[1], nil
		}
		if !strings.Contains(s, "Using device") {
			break // keine weiteren Adapter
		}
	}
	return 0, "", errors.New("keine NVIDIA-GPU über D3D11 gefunden")
}

// Args baut die FFmpeg-Kommandozeile.
func Args(c config.Config, adapter int) []string {
	cap, enc := c.Capture, c.Encoder
	graph := fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=%d:dup_frames=%d",
		cap.Output, cap.Framerate, b2i(cap.DrawMouse), b2i(cap.DupFrames))
	if cap.Width > 0 {
		graph += fmt.Sprintf(",scale_d3d11=width=%d:height=%d", cap.Width, cap.Height)
	}
	graph += "[v]"
	args := []string{
		"-hide_banner", "-nostdin", "-nostats", "-loglevel", "error",
		"-init_hw_device", "d3d11va=d3d:" + strconv.Itoa(adapter), "-filter_hw_device", "d3d",
		"-filter_complex", graph, "-map", "[v]",
		"-c:v", "h264_nvenc", "-preset", enc.Preset, "-tune", enc.Tune, "-profile:v", "high",
		"-rc", enc.RC, "-b:v", enc.Bitrate, "-maxrate", enc.Bitrate,
		"-bf", "0", "-rc-lookahead", "0", "-zerolatency", "1", "-delay", "0",
		"-g", strconv.Itoa(enc.GOP), "-forced-idr", "1",
	}
	if enc.Bufsize != "" {
		args = append(args, "-bufsize", enc.Bufsize)
	}
	return append(args, "-fps_mode", "passthrough",
		"-flush_packets", "1", "-f", "flv", "-flvflags", "no_duration_filesize", "pipe:1")
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Run startet einen FFmpeg-Prozess und ruft onPacket für jedes Paket auf,
// bis ctx beendet wird oder FFmpeg sich beendet.
func Run(ctx context.Context, c config.Config, adapter int, log *slog.Logger, onPacket func(Packet)) error {
	cmd := exec.CommandContext(ctx, c.FFmpeg, Args(c, adapter)...)
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ffmpeg starten: %w", err)
	}
	var wg sync.WaitGroup
	var lastErr string
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			lastErr = sc.Text()
			log.Warn("ffmpeg", "msg", lastErr)
		}
	}()

	readErr := func() error {
		r, err := newFLVReader(stdout)
		if err != nil {
			return err
		}
		first := true
		for {
			p, err := r.Next()
			if err != nil {
				return err
			}
			if first && p.Key {
				first = false
				log.Info("erster Keyframe", "ms", time.Since(start).Milliseconds())
			}
			onPacket(p)
		}
	}()
	_ = cmd.Process.Kill()
	wg.Wait()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
		readErr = nil
	}
	return fmt.Errorf("ffmpeg beendet (%v, %v): %s", waitErr, readErr, lastErr)
}
