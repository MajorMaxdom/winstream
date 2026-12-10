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
	"strconv"
	"sync"
	"syscall"
	"time"

	"winstream/server/internal/config"
)

// Args baut die FFmpeg-Kommandozeile.
func Args(c config.Config, adapter int) []string {
	cap, enc := c.Capture, c.Encoder
	graph := fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=%d:dup_frames=%d",
		cap.Output, cap.Framerate, b2i(cap.DrawMouse), b2i(cap.DupFrames))
	if cap.Width > 0 || cap.Small {
		w, h := "iw", "ih"
		if cap.Width > 0 {
			w, h = strconv.Itoa(cap.Width), strconv.Itoa(cap.Height)
		}
		if cap.Small {
			w, h = "trunc("+w+"/3)*2", "trunc("+h+"/3)*2"
		}
		// Der Videoprozessor liefert BT.709 mit vollem Wertebereich, FFmpeg trägt das nicht ein: Die Farben wären falsch.
		graph += fmt.Sprintf(",scale_d3d11=width=%s:height=%s:format=nv12,setparams=colorspace=bt709:range=pc", w, h)
	}
	profile := []string{"-profile:v", "high"}
	if enc.Chroma == "444" && cap.Width == 0 && !cap.Small {
		// Volle Farbauflösung: farbiger Text bleibt scharf (docs/messung.md).
		profile = []string{"-profile:v", "high444p", "-rgb_mode", "yuv444"}
	}
	graph += "[v]"
	args := []string{
		"-hide_banner", "-nostdin", "-nostats", "-loglevel", "error",
		"-init_hw_device", "d3d11va=d3d:" + strconv.Itoa(adapter), "-filter_hw_device", "d3d",
		"-filter_complex", graph, "-map", "[v]",
		"-c:v", "h264_nvenc", "-preset", enc.Preset, "-tune", enc.Tune,
		"-rc", enc.RC, "-b:v", enc.Bitrate, "-maxrate", enc.Bitrate,
		"-bf", "0", "-rc-lookahead", "0", "-zerolatency", "1", "-delay", "0",
		"-g", strconv.Itoa(enc.GOP), "-forced-idr", "1",
	}
	args = append(args, profile...)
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

// Tweak verändert die Kommandozeile vor dem Start (nur für Messungen mit latbench).
var Tweak = func(args []string) []string { return args }

// stallTimeout: So lange darf FFmpeg nichts liefern. Mit dup_frames kommt sonst auch bei ruhigem Bild ständig etwas.
const stallTimeout = 10 * time.Second

// Run startet einen FFmpeg-Prozess und ruft onPacket für jedes Paket auf,
// bis ctx beendet wird oder FFmpeg sich beendet.
func Run(ctx context.Context, c config.Config, adapter int, log *slog.Logger, onPacket func(Packet)) error {
	cmd := exec.CommandContext(ctx, c.FFmpeg, Tweak(Args(c, adapter))...)
	cmd.WaitDelay = 2 * time.Second
	// Kein Konsolenfenster für FFmpeg (winstream selbst läuft ohne Konsole).
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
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

	stall := func() {}
	if c.Capture.DupFrames {
		t := time.AfterFunc(stallTimeout, func() {
			log.Error("FFmpeg hängt, wird beendet", "ohne Bild", stallTimeout)
			_ = cmd.Process.Kill()
		})
		defer t.Stop()
		stall = func() { t.Reset(stallTimeout) }
	}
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
			stall()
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
