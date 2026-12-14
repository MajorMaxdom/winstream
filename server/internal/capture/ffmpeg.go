// Package capture starts FFmpeg (ddagrab + h264_nvenc) and delivers H.264 packets.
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

// Args builds the FFmpeg command line.
func Args(c config.Config, adapter int) []string {
	cap, enc := c.Capture, c.Encoder
	graph := fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=%d:dup_frames=%d",
		cap.Output, cap.Framerate, b2i(cap.DrawMouse), b2i(cap.DupFrames))
	if r := cap.Region; r.W > 0 && r.H > 0 {
		graph += fmt.Sprintf(":video_size=%dx%d:offset_x=%d:offset_y=%d", r.W&^1, r.H&^1, r.X, r.Y) // NVENC wants even sizes
	}
	if cap.Width > 0 || cap.Small {
		w, h := "iw", "ih"
		if cap.Width > 0 {
			w, h = strconv.Itoa(cap.Width), strconv.Itoa(cap.Height)
		}
		if cap.Small {
			w, h = "trunc("+w+"/3)*2", "trunc("+h+"/3)*2"
		}
		// The video processor delivers BT.709 with full range, but FFmpeg does not write that down: colours would be wrong.
		graph += fmt.Sprintf(",scale_d3d11=width=%s:height=%s:format=nv12,setparams=colorspace=bt709:range=pc", w, h)
	}
	profile := []string{"-profile:v", "high"}
	if enc.Chroma == "444" && cap.Width == 0 && !cap.Small {
		// Full colour resolution: coloured text stays sharp (docs/measurements.md).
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

// Tweak changes the command line before the start (only for measurements with latbench).
var Tweak = func(args []string) []string { return args }

// stallTimeout: FFmpeg may deliver nothing for this long. With dup_frames something arrives all the time, even for a still picture.
const stallTimeout = 10 * time.Second

// Opener starts FFmpeg somewhere else (secure desktop) and returns its output; closing it ends FFmpeg.
type Opener func(ctx context.Context, exe string, args []string) (io.ReadCloser, error)

// Run starts an FFmpeg process and calls onPacket for every packet,
// until ctx ends or FFmpeg ends.
func Run(ctx context.Context, c config.Config, adapter int, log *slog.Logger, onPacket func(Packet)) error {
	return RunVia(ctx, c, adapter, log, onPacket, nil)
}

// RunVia is Run, but with open != nil FFmpeg is started through open.
func RunVia(ctx context.Context, c config.Config, adapter int, log *slog.Logger, onPacket func(Packet), open Opener) error {
	if open != nil {
		return runOpened(ctx, c, adapter, log, onPacket, open)
	}
	cmd := exec.CommandContext(ctx, c.FFmpeg, Tweak(Args(c, adapter))...)
	cmd.WaitDelay = 2 * time.Second
	// No console window for FFmpeg (winstream itself runs without a console).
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
		return fmt.Errorf("start ffmpeg: %w", err)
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
			log.Error("FFmpeg is stuck, ending it", "silent", stallTimeout)
			_ = cmd.Process.Kill()
		})
		defer t.Stop()
		stall = func() { t.Reset(stallTimeout) }
	}
	readErr := readPackets(stdout, log, start, stall, onPacket)
	_ = cmd.Process.Kill()
	wg.Wait()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
		readErr = nil
	}
	return fmt.Errorf("ffmpeg ended (%v, %v): %s", waitErr, readErr, lastErr)
}

func readPackets(rd io.Reader, log *slog.Logger, start time.Time, stall func(), onPacket func(Packet)) error {
	r, err := newFLVReader(rd)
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
			log.Info("first keyframe", "ms", time.Since(start).Milliseconds())
		}
		onPacket(p)
	}
}

// runOpened reads FFmpeg's output from open. Errors of FFmpeg are in the log of the secure desktop helper.
func runOpened(ctx context.Context, c config.Config, adapter int, log *slog.Logger, onPacket func(Packet), open Opener) error {
	start := time.Now()
	rc, err := open(ctx, c.FFmpeg, Tweak(Args(c, adapter)))
	if err != nil {
		return err
	}
	var once sync.Once
	end := func() { once.Do(func() { rc.Close() }) }
	defer end()
	defer context.AfterFunc(ctx, end)()
	stall := func() {}
	if c.Capture.DupFrames {
		t := time.AfterFunc(stallTimeout, func() {
			log.Error("FFmpeg is stuck, ending it", "silent", stallTimeout)
			end()
		})
		defer t.Stop()
		stall = func() { t.Reset(stallTimeout) }
	}
	err = readPackets(rc, log, start, stall, onPacket)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("ffmpeg on the secure desktop ended: %v", err)
}
